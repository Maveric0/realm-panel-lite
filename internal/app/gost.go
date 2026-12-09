package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Gost drives the local gost v3 through its HTTP API (agent side). Each rule
// is two services (TCP and UDP) sharing one traffic limiter. Adding, removing
// or changing one rule never restarts gost or touches other rules.
type Gost struct {
	a      *Agent
	client *http.Client
	pass   string
	wake   chan struct{}

	// One API request at a time. gost's service list handler writes each
	// service's live status into the shared config and then serializes it,
	// without a lock: two requests at once (the per-second bandwidth reading,
	// the traffic sample, a rule change) corrupt its memory, and gost
	// crashes ("invalid pointer found on stack", "out of memory", SIGSEGV),
	// dropping every connection.
	api chan struct{}

	// The last service list, shared by the bandwidth reading and the
	// traffic sample (see services).
	svcMu   sync.Mutex
	svcAt   time.Time
	svcList []gostService

	mu       sync.RWMutex
	problems map[int64]string
	ports    map[int]bool // ports gost serves for rules
}

type gostService struct {
	Name      string         `json:"name"`
	Addr      string         `json:"addr"`
	Limiter   string         `json:"limiter,omitempty"`
	Handler   map[string]any `json:"handler"`
	Listener  map[string]any `json:"listener"`
	Forwarder *gostForwarder `json:"forwarder,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	Status    *struct {
		State string `json:"state"`
		Stats *struct {
			InputBytes   uint64 `json:"inputBytes"`
			OutputBytes  uint64 `json:"outputBytes"`
			CurrentConns uint64 `json:"currentConns"`
		} `json:"stats"`
	} `json:"status,omitempty"`
}

type gostForwarder struct {
	Nodes    []gostNode    `json:"nodes"`
	Selector *gostSelector `json:"selector,omitempty"`
}

// gostSelector picks a node per connection. A node that fails a dial is
// skipped for FailTimeout (nanoseconds, as gost reports it back).
type gostSelector struct {
	Strategy    string `json:"strategy"`
	MaxFails    int    `json:"maxFails"`
	FailTimeout int64  `json:"failTimeout"`
}

const nodeFailTimeout = 30 * time.Second

type gostNode struct {
	Name string `json:"name"`
	Addr string `json:"addr"`
}

type gostLimiter struct {
	Name   string   `json:"name"`
	Limits []string `json:"limits"`
}

func newGost(a *Agent) *Gost {
	return &Gost{a: a, client: &http.Client{Timeout: 10 * time.Second}, wake: make(chan struct{}, 1), api: make(chan struct{}, 1), problems: map[int64]string{}, ports: map[int]bool{}}
}

func (g *Gost) kick() {
	select {
	case g.wake <- struct{}{}:
	default:
	}
}

func (g *Gost) allProblems() map[int64]string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make(map[int64]string, len(g.problems))
	for k, v := range g.problems {
		out[k] = v
	}
	return out
}

func (g *Gost) servesPort(p int) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.ports[p]
}

func (g *Gost) password() string {
	if g.pass == "" {
		b, _ := os.ReadFile(g.a.cfg.Gost.PasswordFile)
		g.pass = strings.TrimSpace(string(b))
	}
	return g.pass
}

func (g *Gost) call(ctx context.Context, method, path string, body any, out any) error {
	if method == "GET" {
		return g.do(ctx, method, path, body, out)
	}
	// A change: the shared list is stale, before and after. (Not while
	// holding g.api: services holds svcMu while it waits for g.api.)
	g.dropList()
	err := g.do(ctx, method, path, body, out)
	g.dropList()
	return err
}

func (g *Gost) dropList() {
	g.svcMu.Lock()
	g.svcAt = time.Time{}
	g.svcMu.Unlock()
}

// do sends one request, waiting for any other to finish first.
func (g *Gost) do(ctx context.Context, method, path string, body any, out any) error {
	select {
	case g.api <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-g.api }()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+g.a.cfg.Gost.API+path, rd)
	if err != nil {
		return err
	}
	req.SetBasicAuth(g.a.cfg.Gost.User, g.password())
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode != 200 {
		return fmt.Errorf("gost %s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// gostListFresh: a service list this recent is used again instead of
// asking gost (the bandwidth reading asks every second, the traffic sample
// every few seconds).
const gostListFresh = 900 * time.Millisecond

// services: gost's services with their traffic counters. The list is
// shared: callers must not change it.
func (g *Gost) services(ctx context.Context) ([]gostService, error) {
	list, _, err := g.servicesAt(ctx, gostListFresh)
	return list, err
}

// servicesAt: the service list, asking gost only when the one we have is
// older than maxAge, and when it was read from gost. The whole list (every
// service's config and counters) is large, so reading it costs both gost
// and the agent CPU.
func (g *Gost) servicesAt(ctx context.Context, maxAge time.Duration) ([]gostService, time.Time, error) {
	g.svcMu.Lock()
	defer g.svcMu.Unlock()
	if !g.svcAt.IsZero() && time.Since(g.svcAt) < maxAge {
		return g.svcList, g.svcAt, nil
	}
	var resp struct {
		Data struct {
			List []gostService `json:"list"`
		} `json:"data"`
	}
	if err := g.call(ctx, "GET", "/config/services", nil, &resp); err != nil {
		return nil, time.Time{}, err
	}
	g.svcAt, g.svcList = time.Now(), resp.Data.List
	return g.svcList, g.svcAt, nil
}

func (g *Gost) limiters(ctx context.Context) ([]gostLimiter, error) {
	var resp struct {
		Data struct {
			List []gostLimiter `json:"list"`
		} `json:"data"`
	}
	err := g.call(ctx, "GET", "/config/limiters", nil, &resp)
	return resp.Data.List, err
}

func ruleSvcName(id int64, proto string) string { return "r" + strconv.FormatInt(id, 10) + "-" + proto }
func ruleLimName(id int64) string               { return "lim-r" + strconv.FormatInt(id, 10) }

// userLimName: one limiter for all rules of a user whose plan has a speed
// cap. Services that name the same limiter share its "$" (service) budget.
func userLimName(uid int64) string { return "lim-u" + strconv.FormatInt(uid, 10) }

func parseRuleSvc(name string) (int64, bool) {
	if !strings.HasPrefix(name, "r") {
		return 0, false
	}
	idp, proto, ok := strings.Cut(name[1:], "-")
	if !ok || (proto != "tcp" && proto != "udp") {
		return 0, false
	}
	id, err := strconv.ParseInt(idp, 10, 64)
	return id, err == nil
}

// limitFor: Mbps → bytes per second for both directions, shared by all
// connections of the rule on this server.
func limitFor(mbps int) []string {
	b := int64(mbps) * 125000
	return []string{fmt.Sprintf("$ %dB %dB", b, b)}
}

func (g *Gost) desired() (map[string]gostService, map[string]gostLimiter) {
	svcs := map[string]gostService{}
	lims := map[string]gostLimiter{}
	hp := strconv.Itoa(g.a.cfg.HealthPort)
	svcs["health"] = gostService{Name: "health", Addr: ":" + hp, Handler: map[string]any{"type": "tcp"}, Listener: map[string]any{"type": "tcp"},
		Forwarder: &gostForwarder{Nodes: []gostNode{{Name: "t", Addr: "127.0.0.1:9"}}}}
	var rules []agentRule
	if !g.a.idle() { // removed by the panel and past its deadline: no rules
		rules = g.a.rules()
	}
	for _, r := range rules {
		targets, ok := g.a.targets.target(r.ID)
		if !ok {
			continue
		}
		lim := ruleLimName(r.ID)
		lims[lim] = gostLimiter{Name: lim, Limits: limitFor(r.RateMbps)}
		if r.Cap > 0 {
			delete(lims, lim)
			lim = userLimName(r.UserID)
			lims[lim] = gostLimiter{Name: lim, Limits: limitFor(r.Cap)}
		}
		addr := ":" + strconv.Itoa(r.Port)
		fw := forwarderFor(targets, r.Balance)
		md := map[string]any{"enableStats": true}
		tcpH, udpH := map[string]any{"type": "tcp"}, map[string]any{"type": "udp"}
		// PROXY header to the target: on TCP for every mode, on UDP only for
		// "v2 (TCP+UDP)". The version goes as a string: gost reads metadata
		// numbers that arrive as JSON (float64) as 0.
		switch r.PP {
		case ppV1:
			tcpH["metadata"] = map[string]any{"proxyProtocol": "1"}
		case ppV2:
			tcpH["metadata"] = map[string]any{"proxyProtocol": "2"}
		case ppV2UDP:
			tcpH["metadata"] = map[string]any{"proxyProtocol": "2"}
			udpH["metadata"] = map[string]any{"proxyProtocol": "2"}
		}
		svcs[ruleSvcName(r.ID, "tcp")] = gostService{Name: ruleSvcName(r.ID, "tcp"), Addr: addr, Limiter: lim,
			Handler: tcpH, Listener: map[string]any{"type": "tcp"}, Forwarder: fw, Metadata: md}
		svcs[ruleSvcName(r.ID, "udp")] = gostService{Name: ruleSvcName(r.ID, "udp"), Addr: addr, Limiter: lim,
			Handler: udpH, Listener: map[string]any{"type": "udp", "metadata": udpListenerMD}, Forwarder: fw, Metadata: md}
	}
	return svcs, lims
}

// udpListenerMD: gost's UDP listener, sized for 2 Gbps through one rule.
// keepalive: without it gost closes a client's session after the first
// reply it sends back (meant for one-shot queries such as DNS); the next
// packet then leaves from a new port, which breaks QUIC (Hysteria2, HTTP/3)
// and anything else that expects one address per peer. With it a session
// stays until it has been idle for ttl (60 s; gost's default, 5 s, drops
// games and calls that go quiet for a moment). One goroutine reads the
// rule's socket and hands each packet to its session's queue, and drops it
// when that queue is full: 4096 packets of 1400 bytes is about 23 ms at
// 2 Gbps (gost's 128 is under 1 ms). backlog: sessions waiting to start,
// e.g. every client reconnecting at once after gost restarts. Values go as
// strings (see above).
var udpListenerMD = map[string]any{"keepalive": "true", "ttl": "60s", "readQueueSize": "4096", "backlog": "512"}

// forwarderFor: one node per target. With several, the selector applies the
// rule's strategy and skips a target that just refused a connection.
func forwarderFor(targets []string, balance string) *gostForwarder {
	fw := &gostForwarder{}
	if len(targets) == 1 {
		fw.Nodes = []gostNode{{Name: "t", Addr: targets[0]}}
		return fw
	}
	for i, t := range targets {
		fw.Nodes = append(fw.Nodes, gostNode{Name: "t" + strconv.Itoa(i), Addr: t})
	}
	if balance != balanceFIFO && balance != balanceHash {
		balance = balanceRandom
	}
	fw.Selector = &gostSelector{Strategy: balance, MaxFails: 1, FailTimeout: int64(nodeFailTimeout)}
	return fw
}

func (g *Gost) run(ctx context.Context) {
	tick := time.NewTicker(time.Minute) // also catches plan expiry
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-g.wake:
		}
		if (!g.a.haveRules() || !g.a.targets.ready.Load()) && !g.a.idle() {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if err := g.reconcile(rctx); err != nil {
			log.Printf("gost reconcile: %v", err)
		}
		cancel()
	}
}

func sameService(a, b gostService) bool {
	ja, _ := json.Marshal(gostService{Name: a.Name, Addr: a.Addr, Limiter: a.Limiter, Handler: a.Handler, Listener: a.Listener, Forwarder: a.Forwarder, Metadata: a.Metadata})
	jb, _ := json.Marshal(gostService{Name: b.Name, Addr: b.Addr, Limiter: b.Limiter, Handler: b.Handler, Listener: b.Listener, Forwarder: b.Forwarder, Metadata: b.Metadata})
	return bytes.Equal(ja, jb)
}

func (g *Gost) reconcile(ctx context.Context) error {
	want, wantLim := g.desired()
	have, err := g.services(ctx)
	if err != nil {
		return err
	}
	haveLim, err := g.limiters(ctx)
	if err != nil {
		return err
	}
	cur := map[string]gostService{}
	for _, s := range have {
		cur[s.Name] = s
	}
	curLim := map[string]gostLimiter{}
	for _, l := range haveLim {
		curLim[l.Name] = l
	}
	problems := map[int64]string{}
	var kill []string

	// 1. Remove services that should not run (deleted, paused, expired) and
	// cut their open connections: gost leaves them running otherwise.
	for name, s := range cur {
		if _, ok := want[name]; ok {
			continue
		}
		if _, isRule := parseRuleSvc(name); !isRule && name != "health" {
			continue // not ours
		}
		if err := g.call(ctx, "DELETE", "/config/services/"+name, nil, nil); err != nil {
			log.Printf("gost delete %s: %v", name, err)
			continue
		}
		kill = append(kill, s.Addr+"|"+name)
	}
	// 2. Limiters first, so new services can reference them. Changing a limit
	// applies to new connections; existing ones keep their old rate.
	for name, l := range wantLim {
		old, ok := curLim[name]
		switch {
		case !ok:
			err = g.call(ctx, "POST", "/config/limiters", l, nil)
		case strings.Join(old.Limits, ",") != strings.Join(l.Limits, ","):
			err = g.call(ctx, "PUT", "/config/limiters/"+name, l, nil)
		default:
			continue
		}
		if err != nil {
			log.Printf("gost limiter %s: %v", name, err)
		}
	}
	// 3. Create or replace services. A changed target replaces the service and
	// cuts its connections, so traffic really moves to the new target.
	for name, s := range want {
		old, ok := cur[name]
		if ok && sameService(old, s) {
			continue
		}
		if ok {
			if err := g.call(ctx, "DELETE", "/config/services/"+name, nil, nil); err != nil {
				log.Printf("gost delete %s: %v", name, err)
				continue
			}
			g.killConns(old.Addr, name)
		}
		if err := g.call(ctx, "POST", "/config/services", s, nil); err != nil {
			log.Printf("gost create %s: %v", name, err)
			if id, ok := parseRuleSvc(name); ok {
				problems[id] = "端口在这台服务器上无法监听（可能被占用）"
			}
		}
	}
	for _, k := range kill {
		addr, name, _ := strings.Cut(k, "|")
		g.killConns(addr, name)
	}
	// 4. Remove limiters no longer used.
	for name := range curLim {
		if _, ok := wantLim[name]; !ok && (strings.HasPrefix(name, "lim-r") || strings.HasPrefix(name, "lim-u")) {
			g.call(ctx, "DELETE", "/config/limiters/"+name, nil, nil)
		}
	}
	ports := map[int]bool{}
	for _, s := range want {
		if p, err := strconv.Atoi(strings.TrimPrefix(s.Addr, ":")); err == nil {
			ports[p] = true
		}
	}
	g.mu.Lock()
	g.problems = problems
	g.ports = ports
	g.mu.Unlock()
	return g.writeConfigFile(want, wantLim)
}

// writeConfigFile stores the full configuration, so a restarted gost comes
// back with every rule even before the panel is up.
func (g *Gost) writeConfigFile(svcs map[string]gostService, lims map[string]gostLimiter) error {
	type apiCfg struct {
		Addr string `json:"addr"`
		Auth struct {
			Username string `json:"username"`
			Password string `json:"password"`
		} `json:"auth"`
	}
	cfg := struct {
		Services []gostService  `json:"services"`
		Limiters []gostLimiter  `json:"limiters"`
		API      apiCfg         `json:"api"`
		Log      map[string]any `json:"log"`
	}{Log: map[string]any{"level": "warn"}}
	cfg.API.Addr = g.a.cfg.Gost.API
	cfg.API.Auth.Username = g.a.cfg.Gost.User
	cfg.API.Auth.Password = g.password()
	for _, s := range svcs {
		s.Status = nil
		cfg.Services = append(cfg.Services, s)
	}
	for _, l := range lims {
		cfg.Limiters = append(cfg.Limiters, l)
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	path := g.a.cfg.Gost.ConfigFile
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, raw) {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// killConns closes established TCP connections and UDP sockets on a rule's
// port (needs CAP_NET_ADMIN; Linux only).
func (g *Gost) killConns(addr, name string) {
	if g.a.cfg.NoKill {
		return
	}
	port := strings.TrimPrefix(addr, ":")
	if _, err := strconv.Atoi(port); err != nil {
		return
	}
	proto := "-t"
	if strings.HasSuffix(name, "-udp") {
		proto = "-u"
	}
	out, err := exec.Command("ss", "-K", proto, "-n", "state", "all", "sport", "=", ":"+port).CombinedOutput()
	if err != nil {
		log.Printf("closing connections on %s: %v %s", port, err, strings.TrimSpace(string(out)))
	}
}

// busyPorts: ports in [lo, hi] that something other than our gost rules
// listens on. The panel refuses new rules on them.
func (g *Gost) busyPorts(lo, hi int) []int {
	seen := map[int]bool{}
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6", "/proc/net/udp", "/proc/net/udp6"} {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Scan()
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 4 {
				continue
			}
			// TCP: state 0A = LISTEN. UDP: 07 = bound/unconnected.
			if (strings.Contains(f, "tcp") && fields[3] != "0A") || (strings.Contains(f, "udp") && fields[3] != "07") {
				continue
			}
			_, hexPort, _ := strings.Cut(fields[1], ":")
			p64, _ := strconv.ParseInt(hexPort, 16, 32)
			if p := int(p64); p >= lo && p <= hi && !g.servesPort(p) {
				seen[p] = true
			}
		}
		fh.Close()
	}
	out := make([]int, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}
