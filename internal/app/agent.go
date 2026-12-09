package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---------------- wire format between panel and agents ----------------

// agentRule is one rule an agent should forward. The panel has already applied
// plans, quotas and pauses: every rule in the set is meant to run.
type agentRule struct {
	ID       int64 `json:"id"`
	UserID   int64 `json:"user_id"`
	Port     int   `json:"port"`
	RateMbps int   `json:"rate_mbps"`
	// Cap: the user's plan caps all of the user's rules together on this
	// server at Cap Mbps (0 = no cap); the agent then uses one limiter for
	// them instead of each rule's RateMbps.
	Cap int `json:"cap,omitempty"`
	// Targets: where to forward, in order; Balance: how a new connection
	// picks one when there are several. PP: PROXY protocol mode (targets.go).
	Targets []Target `json:"targets"`
	Balance string   `json:"balance,omitempty"`
	PP      int      `json:"pp,omitempty"`
}

type agentRuleSet struct {
	Rev     string      `json:"rev"`
	Rules   []agentRule `json:"rules"`
	Blocked []string    `json:"blocked"` // the panel's and every server's addresses: never a target
	// LatTargets: "host:port" the agent measures its latency to for the
	// probe page (probe_agent.go); none while the probe page is off.
	LatTargets []string `json:"lat_targets,omitempty"`
}

type trafficDelta struct {
	RuleID int64  `json:"rule_id"`
	UserID int64  `json:"user_id"`
	Month  string `json:"month"`
	In     uint64 `json:"in"`
	Out    uint64 `json:"out"`
}

type histPoint struct {
	At int64 `json:"at"` // start of the 5-minute window, unix seconds
	Rx int64 `json:"rx"` // average bits per second
	Tx int64 `json:"tx"`
}

// agentReport goes to the panel every 10 seconds.
type agentReport struct {
	ServerID     string              `json:"server_id"`
	Name         string              `json:"name"`
	IPv4         string              `json:"ipv4"`
	IPv6         string              `json:"ipv6"`
	CapacityMbps int                 `json:"capacity_mbps"`
	EphemeralPct float64             `json:"ephemeral_pct"`
	RxBps        uint64              `json:"rx_bps"`
	TxBps        uint64              `json:"tx_bps"`
	Rules        map[int64][2]uint64 `json:"rules"`    // rule → in/out bits per second
	Problems     map[int64]string    `json:"problems"` // rule → what keeps it from working; key serverProblem: the server as a whole
	BusyPorts    []int               `json:"busy_ports"`
	Applied      string              `json:"applied"`         // rev of the rules gost runs
	Region       string              `json:"region"`          // region code from the agent's config, e.g. hk; "" if not set
	GFW          *gfwStatus          `json:"gfw,omitempty"`   // is the IPv4 blocked from mainland China
	GFW6         *gfwStatus          `json:"gfw6,omitempty"`  // is the IPv6 blocked from mainland China
	Load         *sysLoad            `json:"load,omitempty"`  // CPU and memory; nil where /proc cannot be read (not Linux)
	Probe        *probeStats         `json:"probe,omitempty"` // disk, load average, sockets, latency
	// Traffic is sent in numbered batches. A batch is resent unchanged until
	// the panel confirms it, and the panel ignores a batch it already has.
	Batch   string         `json:"batch"`
	Traffic []trafficDelta `json:"traffic"`
	History []histPoint    `json:"history"`
}

// ---------------- the agent ----------------

// Agent runs on a forwarding server: rules come from the panel, gost does the
// forwarding, traffic goes back to the panel. The last rule set is kept on
// disk, so forwarding carries on when the panel is unreachable.
type Agent struct {
	cfg       *Config
	serverID  string
	region    string // where this server is: the region code from the config, or ""
	ips       pubIPs
	gost      *Gost
	targets   *TargetResolver
	gfw       *gfwChecker
	gfw6      *gfwChecker
	panelTr   *panelTransport // every connection to the panel (panelconn.go)
	client    *http.Client    // reports
	reportNow chan struct{}   // report at once (the public address changed)
	poll      *http.Client    // long poll for rules

	mu  sync.RWMutex
	set *agentRuleSet

	removedAt   atomic.Int64 // forwarding stops then (unix time); 0 unless the panel removed this server (remove.go)
	removeMu    sync.Mutex   // the removal marker on disk, and removeTimer
	removeTimer *time.Timer  // empties gost at the deadline

	smp sampler

	lat       latProber // latency to mainland China, for the probe page (probe_agent.go)
	gostVerMu sync.Mutex
	gostVer   string
	gostVerAt time.Time
}

func NewAgent(cfg *Config) (*Agent, error) {
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return nil, err
	}
	id := cfg.ServerID
	if id == "" {
		id = machineID()
	}
	a := &Agent{cfg: cfg, serverID: id, gfw: newGFWChecker(), gfw6: newGFW6Checker(),
		panelTr: newPanelTransport(), reportNow: make(chan struct{}, 1)}
	a.client = &http.Client{Transport: a.panelTr, Timeout: 20 * time.Second}
	a.poll = &http.Client{Transport: a.panelTr, Timeout: 75 * time.Second}
	a.region = cfg.Region
	if a.region != "" {
		log.Printf("region: %s", a.region)
	} else {
		log.Printf("region: not set; the panel uses the region an admin chose, else its default")
	}
	a.gost = newGost(a)
	a.targets = newTargetResolver(a)
	a.smp.init()
	return a, nil
}

func (a *Agent) ruleSet() *agentRuleSet {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.set
}

func (a *Agent) haveRules() bool { return a.ruleSet() != nil }

func (a *Agent) rules() []agentRule {
	if s := a.ruleSet(); s != nil {
		return s.Rules
	}
	return nil
}

func (a *Agent) ruleOwner(id int64) int64 {
	for _, r := range a.rules() {
		if r.ID == id {
			return r.UserID
		}
	}
	return 0
}

func (a *Agent) forbidden(ip netip.Addr) string {
	return forbiddenIP(ip, a.cfg.TestAllowLoopback, a.isOurIP)
}

func (a *Agent) isOurIP(ip string) bool {
	if v4, v6 := a.ips.get(); ip == v4 || ip == v6 {
		return true
	}
	if s := a.ruleSet(); s != nil {
		for _, b := range s.Blocked {
			if b == ip {
				return true
			}
		}
	}
	return false
}

func (a *Agent) cachePath() string { return filepath.Join(a.cfg.StateDir, "rules.json") }

func (a *Agent) setRules(s *agentRuleSet, save bool) {
	a.mu.Lock()
	a.set = s
	a.mu.Unlock()
	if save {
		if raw, err := json.Marshal(s); err == nil {
			tmp := a.cachePath() + ".tmp"
			if os.WriteFile(tmp, raw, 0o600) == nil {
				os.Rename(tmp, a.cachePath())
			}
		}
	}
	a.targets.kick()
	a.gost.kick()
}

// Run starts forwarding from the cached rules first, then follows the panel.
func (a *Agent) Run(ctx context.Context) error {
	if raw, err := os.ReadFile(a.cachePath()); err == nil {
		s := &agentRuleSet{}
		if json.Unmarshal(raw, s) == nil {
			a.setRules(s, false)
			log.Printf("restored %d cached rules", len(s.Rules))
		}
	}
	a.resumeRemoved()
	// A new public address goes to the panel at once, so the entry names
	// follow within seconds.
	// Connections from the old address may be dead without being closed:
	// open new ones.
	// (Not when the addresses are first found, at start.)
	var was4, was6 string
	go a.ips.watch(ctx, a.cfg, func() {
		v4, v6 := a.ips.get()
		if (was4 != "" && v4 != was4) || (was6 != "" && v6 != was6) {
			a.panelTr.reset("this server's address changed", true)
		}
		was4, was6 = v4, v6
		a.targets.kick()
		select {
		case a.reportNow <- struct{}{}:
		default:
		}
	})
	// A blocked address goes to the panel at once too; the panel takes it
	// off the entry names.
	if !a.cfg.NoGFWCheck {
		for _, c := range []struct {
			g  *gfwChecker
			ip func() string
		}{
			{a.gfw, func() string { v4, _ := a.ips.get(); return v4 }},
			{a.gfw6, func() string { _, v6 := a.ips.get(); return v6 }},
		} {
			go c.g.run(ctx, c.ip, func() {
				if st := c.g.status(); st != nil {
					log.Printf("gfw: %s blocked=%v (mainland %d/%d answered)", st.IP, st.Blocked, st.CN, st.CNTotal)
				}
				select {
				case a.reportNow <- struct{}{}:
				default:
				}
			})
		}
	}
	go a.gost.run(ctx)
	go a.targets.run(ctx)
	go a.liveLoop(ctx)
	go a.syncLoop(ctx)
	go a.testLoop(ctx)
	go a.lat.run(ctx, func() []string {
		if s := a.ruleSet(); s != nil && !a.isRemoved() {
			return s.LatTargets
		}
		return nil
	})
	log.Printf("agent %s started, panel %s", a.cfg.ServerName, a.cfg.PanelURL)
	a.reportLoop(ctx)
	return nil
}

func (a *Agent) request(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.cfg.PanelURL+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.AgentToken)
	req.Header.Set("X-Agent-ID", a.serverID)
	if a.region != "" {
		req.Header.Set("X-Agent-Region", a.region)
	}
	req.Header.Set("X-Requested-With", "realm-panel")
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

// syncLoop long-polls the panel: the request returns as soon as the rules
// change, or after about 50 seconds with nothing new. While the panel has
// this server removed it waits (testLoop asks whether it is allowed again).
func (a *Agent) syncLoop(ctx context.Context) {
	// The first request asks for everything, even when the cached rules are
	// current, so the agent starts from the panel's answer.
	rev := ""
	backoff := 5 * time.Second
	failing := false
	for ctx.Err() == nil {
		if a.isRemoved() {
			rev, failing = "", false
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		s, err := a.fetchRules(ctx, rev)
		if err != nil {
			if a.isRemoved() {
				continue
			}
			if !failing {
				log.Printf("rules from panel: %v (keeping the current rules)", err)
				failing = true
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		if failing {
			log.Printf("rules from panel: connected again")
			failing = false
		}
		backoff = 5 * time.Second
		if s != nil {
			log.Printf("rules from panel: %d rules (rev %s)", len(s.Rules), s.Rev)
			a.setRules(s, true)
			rev = s.Rev
		}
	}
}

func (a *Agent) fetchRules(ctx context.Context, rev string) (*agentRuleSet, error) {
	req, err := a.request(ctx, "GET", "/api/agent/rules?rev="+url.QueryEscape(rev), nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.poll.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusGone:
		a.removedByPanel(resp.Body)
		return nil, errors.New("removed by the panel")
	case http.StatusNoContent:
		return nil, nil
	case http.StatusOK:
		s := &agentRuleSet{}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(s); err != nil {
			return nil, err
		}
		if s.Rev == "" {
			return nil, errors.New("panel sent a rule set without a revision")
		}
		return s, nil
	default:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return nil, fmt.Errorf("panel answered %d %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
}

// v4Blocked: the report says its IPv4 is blocked from mainland China.
func (r *agentReport) v4Blocked() bool {
	return r.GFW != nil && r.GFW.Blocked && r.IPv4 != "" && r.GFW.IP == r.IPv4
}

// v6Blocked: the report says its IPv6 is blocked from mainland China.
func (r *agentReport) v6Blocked() bool {
	return r.GFW6 != nil && r.GFW6.Blocked && r.IPv6 != "" && r.GFW6.IP == r.IPv6
}

// ---------------- sampling and reports ----------------

type trafficKey struct {
	rule  int64
	month string
}

// sampler measures every 5 seconds: NIC bandwidth and each rule's bytes from
// gost's counters.
type sampler struct {
	mu      sync.Mutex
	prevNIC [2]uint64
	prevAt  time.Time
	prevSvc map[string][2]uint64
	cpu     cpuMeter
	live    agentReport

	pending  map[trafficKey][2]uint64
	owners   map[int64]int64 // rule → user, kept in case the rule disappears before the report
	inflight []trafficDelta  // the batch being sent
	batch    string
	history  []histPoint
	winRx    uint64
	winTx    uint64
	winStart time.Time

	busy   []int
	busyAt time.Time
}

func (s *sampler) init() {
	s.prevSvc = map[string][2]uint64{}
	s.pending = map[trafficKey][2]uint64{}
	s.owners = map[int64]int64{}
	s.winStart = time.Now().Truncate(5 * time.Minute)
}

func (a *Agent) reportLoop(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	n := 0
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			a.report(fctx)
			cancel()
			return
		case <-a.reportNow:
			a.report(ctx)
			continue
		case <-tick.C:
		}
		a.sample(ctx)
		if n++; n%2 == 0 {
			a.report(ctx)
		}
	}
}

func (a *Agent) sample(ctx context.Context) {
	now := time.Now()
	iface := defaultIface()
	rx, tx := readCounter(iface, "rx_bytes"), readCounter(iface, "tx_bytes")
	gctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	svcs, gerr := a.gost.services(gctx)
	cancel()

	m := &a.smp
	m.mu.Lock()
	defer m.mu.Unlock()
	secs := now.Sub(m.prevAt).Seconds()
	first := m.prevAt.IsZero()
	lo, hi := a.ephemeralRange()
	st := agentReport{Rules: map[int64][2]uint64{}, EphemeralPct: ephemeralUse(lo, hi), Load: m.cpu.read()}
	if !first && secs > 0 && iface != "" {
		dr, dt := delta(rx, m.prevNIC[0]), delta(tx, m.prevNIC[1])
		st.RxBps, st.TxBps = uint64(float64(dr)*8/secs), uint64(float64(dt)*8/secs)
		m.winRx += dr
		m.winTx += dt
	}
	m.prevNIC = [2]uint64{rx, tx}
	if gerr == nil {
		month := monthKey(now)
		seen := map[string]bool{}
		for _, s := range svcs {
			id, ok := parseRuleSvc(s.Name)
			if !ok || s.Status == nil || s.Status.Stats == nil {
				continue
			}
			seen[s.Name] = true
			cur := [2]uint64{s.Status.Stats.InputBytes, s.Status.Stats.OutputBytes}
			prev, had := m.prevSvc[s.Name]
			m.prevSvc[s.Name] = cur
			if !had {
				// First sight of this service: everything it counted so far is new,
				// unless we just started (then it may have been counted before).
				if first {
					continue
				}
				prev = [2]uint64{}
			}
			din, dout := delta(cur[0], prev[0]), delta(cur[1], prev[1])
			if din > 0 || dout > 0 {
				k := trafficKey{id, month}
				p := m.pending[k]
				m.pending[k] = [2]uint64{p[0] + din, p[1] + dout}
				if uid := a.ruleOwner(id); uid != 0 {
					m.owners[id] = uid
				}
			}
			if !first && secs > 0 {
				r := st.Rules[id]
				st.Rules[id] = [2]uint64{r[0] + uint64(float64(din)*8/secs), r[1] + uint64(float64(dout)*8/secs)}
			}
		}
		for k := range m.prevSvc {
			if !seen[k] {
				delete(m.prevSvc, k)
			}
		}
	}
	if w := now.Truncate(5 * time.Minute); w.After(m.winStart) {
		if d := w.Sub(m.winStart).Seconds(); d > 0 {
			m.history = append(m.history, histPoint{At: m.winStart.Unix(), Rx: int64(float64(m.winRx) * 8 / d), Tx: int64(float64(m.winTx) * 8 / d)})
			if len(m.history) > 288 { // one day while the panel is away
				m.history = m.history[len(m.history)-288:]
			}
		}
		m.winRx, m.winTx, m.winStart = 0, 0, w
	}
	if time.Since(m.busyAt) > time.Minute {
		m.busy = a.gost.busyPorts(a.cfg.PortMin, a.cfg.PortMax)
		m.busyAt = now
	}
	m.prevAt = now
	m.live = st
}

// report sends the live numbers, problems and the traffic batch.
func (a *Agent) report(ctx context.Context) {
	if a.isRemoved() {
		return
	}
	m := &a.smp
	m.mu.Lock()
	if m.inflight == nil && len(m.pending) > 0 {
		for k, v := range m.pending {
			m.inflight = append(m.inflight, trafficDelta{RuleID: k.rule, UserID: m.owners[k.rule], Month: k.month, In: v[0], Out: v[1]})
		}
		m.pending = map[trafficKey][2]uint64{}
		m.batch = a.serverID[:min(8, len(a.serverID))] + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	rep := m.live
	rep.Traffic = m.inflight
	rep.Batch = m.batch
	rep.History = append([]histPoint(nil), m.history...)
	rep.BusyPorts = m.busy
	m.mu.Unlock()

	rep.ServerID, rep.Name, rep.CapacityMbps = a.serverID, a.cfg.ServerName, a.cfg.CapacityMbps
	rep.IPv4, rep.IPv6 = a.ips.get()
	rep.Problems = map[int64]string{}
	for id, p := range a.targets.problems() {
		rep.Problems[id] = p
	}
	for id, p := range a.gost.allProblems() {
		if rep.Problems[id] == "" {
			rep.Problems[id] = p
		}
	}
	lo, hi := a.ephemeralRange()
	if p := portRangeProblem(lo, hi, a.cfg.PortMin, a.cfg.PortMax); p != "" {
		rep.Problems[serverProblem] = p
	}
	if s := a.ruleSet(); s != nil {
		rep.Applied = s.Rev
	}
	rep.Region = a.region
	rep.GFW = a.gfw.status()
	rep.GFW6 = a.gfw6.status()
	rep.Probe = a.probeStats()

	req, err := a.request(ctx, "POST", "/api/agent/report", rep)
	if err != nil {
		return
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return
	}
	if resp.StatusCode == http.StatusGone {
		a.removedByPanel(resp.Body)
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode != 200 {
		log.Printf("report to panel: %d", resp.StatusCode)
		return
	}
	m.mu.Lock()
	if m.batch == rep.Batch {
		m.inflight, m.batch = nil, ""
		for id := range m.owners {
			if !a.ruleKnown(id) {
				delete(m.owners, id)
			}
		}
	}
	// Drop the history points the panel now has.
	if n := len(rep.History); n > 0 && len(m.history) >= n && m.history[n-1] == rep.History[n-1] {
		m.history = m.history[n:]
	}
	m.mu.Unlock()
}

func (a *Agent) ruleKnown(id int64) bool {
	for _, r := range a.rules() {
		if r.ID == id {
			return true
		}
	}
	return false
}

func defaultIface() string {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	best, bestMetric := "", int64(1<<62)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 7 || fs[1] != "00000000" {
			continue
		}
		metric, _ := strconv.ParseInt(fs[6], 10, 64)
		if metric < bestMetric {
			best, bestMetric = fs[0], metric
		}
	}
	return best
}

func readCounter(iface, name string) uint64 {
	b, err := os.ReadFile("/sys/class/net/" + iface + "/statistics/" + name)
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return v
}

func delta(cur, prev uint64) uint64 {
	if cur < prev { // counter reset (gost restart)
		return cur
	}
	return cur - prev
}

// serverProblem: the Problems key for the server as a whole (rule ids
// start at 1).
const serverProblem int64 = 0

// ruleProblems: how many rules have a problem on this server.
func (r *agentReport) ruleProblems() int {
	n := len(r.Problems)
	if _, ok := r.Problems[serverProblem]; ok {
		n--
	}
	return n
}

// localPortRangeFile: where the kernel keeps the range it picks outgoing
// ports from. A variable for tests.
var localPortRangeFile = "/proc/sys/net/ipv4/ip_local_port_range"

// ephemeralRange: the ports outgoing connections use: ephemeral_min/max
// from the config, else the kernel's setting, else the Linux default.
// Read again every time, so a changed sysctl shows up without a restart.
func (a *Agent) ephemeralRange() (lo, hi int) {
	if a.cfg.EphemeralMin > 0 && a.cfg.EphemeralMax > 0 {
		return a.cfg.EphemeralMin, a.cfg.EphemeralMax
	}
	if lo, hi, ok := readLocalPortRange(localPortRangeFile); ok {
		return lo, hi
	}
	return 32768, 60999
}

// readLocalPortRange parses ip_local_port_range ("32768\t60999").
func readLocalPortRange(path string) (lo, hi int, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false
	}
	f := strings.Fields(string(b))
	if len(f) != 2 {
		return 0, 0, false
	}
	lo, err1 := strconv.Atoi(f[0])
	hi, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || lo < 1 || hi < lo || hi > 65535 {
		return 0, 0, false
	}
	return lo, hi, true
}

// portRangeProblem: outgoing connections may take ports meant for rules
// when the two ranges overlap; a rule then cannot listen on its port.
func portRangeProblem(lo, hi, portMin, portMax int) string {
	if lo > portMax || hi < portMin {
		return ""
	}
	return fmt.Sprintf("系统出站端口范围 %d-%d 和转发端口范围 %d-%d 重叠，规则端口可能被出站连接占用；请把 net.ipv4.ip_local_port_range 调到 %d 以上（install-agent.sh 会自动设置）", lo, hi, portMin, portMax, portMax)
}

// ephemeralUse: share of the outgoing port range in use. When it gets high,
// new outgoing connections (especially UDP sessions) start failing.
func ephemeralUse(lo, hi int) float64 {
	used := map[int]bool{}
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6", "/proc/net/udp", "/proc/net/udp6"} {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Scan()
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) < 2 {
				continue
			}
			_, hp, _ := strings.Cut(fs[1], ":")
			p, _ := strconv.ParseInt(hp, 16, 32)
			if int(p) >= lo && int(p) <= hi {
				used[int(p)] = true
			}
		}
		fh.Close()
	}
	if hi < lo {
		return 0
	}
	return float64(len(used)) * 100 / float64(hi-lo+1)
}

// ---------------- target resolution ----------------

// TargetResolver resolves rule targets on the agent, not in gost, and refuses
// any address inside our own network. Re-resolved every minute so DDNS
// targets follow, and so a name that later points at 127.0.0.1 is caught.
type TargetResolver struct {
	a    *Agent
	mu   sync.RWMutex
	addr map[int64][]resolvedTarget // rule id → its usable targets, in order
	errs map[int64]string
	wake chan struct{}
	// ready turns true after the first full pass; until then gost is left
	// alone, so a restart never drops rules whose names are not resolved yet.
	ready atomic.Bool
}

func newTargetResolver(a *Agent) *TargetResolver {
	return &TargetResolver{a: a, addr: map[int64][]resolvedTarget{}, errs: map[int64]string{}, wake: make(chan struct{}, 1)}
}

func (t *TargetResolver) kick() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *TargetResolver) problems() map[int64]string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make(map[int64]string, len(t.errs))
	for k, v := range t.errs {
		out[k] = v
	}
	return out
}

// target: the "ip:port" of each usable target of rule id, in order.
func (t *TargetResolver) target(id int64) ([]string, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	v := t.addr[id]
	out := make([]string, len(v))
	for i, r := range v {
		out[i] = r.Addr
	}
	return out, len(out) > 0
}

func (t *TargetResolver) run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if t.a.haveRules() {
			t.resolveAll(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-t.wake:
		}
	}
}

func (t *TargetResolver) resolveAll(ctx context.Context) {
	rules := t.a.rules()
	t.mu.RLock()
	prev := t.addr
	t.mu.RUnlock()
	type job struct {
		rule int64
		idx  int
		t    Target
	}
	type result struct {
		addr string
		err  string
	}
	var jobs []job
	for _, r := range rules {
		for i, tg := range r.targetList() {
			jobs = append(jobs, job{r.ID, i, tg})
		}
	}
	results := make([]result, len(jobs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for n, j := range jobs {
		if ip, err := netip.ParseAddr(j.t.Host); err == nil {
			if why := t.a.forbidden(ip); why != "" {
				results[n].err = why
			} else {
				results[n].addr = net.JoinHostPort(ip.Unmap().String(), strconv.Itoa(j.t.Port))
			}
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(n int, j job) {
			defer func() { <-sem; wg.Done() }()
			rctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			ips, err := net.DefaultResolver.LookupNetIP(rctx, "ip", j.t.Host)
			if err != nil || len(ips) == 0 {
				results[n].err = "域名解析失败"
				return
			}
			sort.SliceStable(ips, func(i, k int) bool { return ips[i].Unmap().Is4() && !ips[k].Unmap().Is4() })
			for _, ip := range ips {
				if t.a.forbidden(ip) == "" {
					results[n].addr = net.JoinHostPort(ip.Unmap().String(), strconv.Itoa(j.t.Port))
					return
				}
			}
			results[n].err = "域名解析到了不允许的地址"
		}(n, j)
	}
	wg.Wait()

	// Per rule, the resolved targets in the user's order. A name that fails
	// to resolve keeps its last good address (a resolver hiccup must not
	// drop it); one that never resolved is left out, and the rule runs on
	// the others.
	addr := map[int64][]resolvedTarget{}
	errs := map[int64]string{}
	type failure struct{ target, why string }
	bad := map[int64][]failure{}
	total := map[int64]int{}
	for n, j := range jobs {
		total[j.rule]++
		res := results[n]
		if res.addr == "" && res.err == "域名解析失败" {
			for _, old := range prev[j.rule] {
				if old.Target == j.t {
					res.addr = old.Addr
				}
			}
		}
		if res.addr != "" {
			addr[j.rule] = append(addr[j.rule], resolvedTarget{Target: j.t, Addr: res.addr})
		} else {
			bad[j.rule] = append(bad[j.rule], failure{j.t.String(), strings.TrimPrefix(res.err, "目标")})
		}
	}
	for id, fs := range bad {
		if total[id] == 1 {
			errs[id] = "目标" + fs[0].why
			continue
		}
		list := make([]string, len(fs))
		for i, f := range fs {
			list[i] = f.target + " " + f.why
		}
		if len(addr[id]) == 0 {
			errs[id] = "所有目标都不可用：" + strings.Join(list, "；")
		} else {
			errs[id] = "部分目标不可用，其余正常转发：" + strings.Join(list, "；")
		}
	}
	t.mu.Lock()
	changed := len(addr) != len(t.addr)
	for k, v := range addr {
		if !sameResolved(t.addr[k], v) {
			changed = true
		}
	}
	t.addr, t.errs = addr, errs
	t.mu.Unlock()
	if !t.ready.Load() {
		t.ready.Store(true)
		changed = true
	}
	if changed {
		t.a.gost.kick()
	}
}

// resolvedTarget: a target and the "ip:port" it resolved to.
type resolvedTarget struct {
	Target Target
	Addr   string
}

func sameResolved(a, b []resolvedTarget) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
