package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"log"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Hub is the panel's side of the agents: it hands out the rules every agent
// should forward (long poll), takes their reports (live bandwidth, traffic,
// problems, busy ports) and keeps the list of servers.
type Hub struct {
	a    *App
	wake chan struct{}

	holdMu sync.Mutex
	held   string // the held moves last time (holdmove.go), to notice changes

	mu         sync.RWMutex
	sets       map[string]*regionSet // by place (group and region, see place)
	regionsKey string                // admin-set server regions and groups the sets were built with
	changed    chan struct{}         // closed when any place's rule set changes

	liveMu    sync.RWMutex
	live      map[string]*agentLive
	batches   map[string]string    // server → last traffic batch written
	beats     map[string]time.Time // server → last write to the servers table
	movedFrom map[string]time.Time // addresses servers moved away from → when
	removed   removedSet           // servers an admin removed (remove.go)
	cpu       cpuHist              // CPU and steal over the last 15 minutes (cpuhist.go)

	srvMu  sync.RWMutex
	srv    []ServerRow // every server the panel knows, online or not (removed ones aside)
	srvAt  time.Time
	srvErr bool

	started time.Time
}

// regionSet: what the agents of one place (group and region) get.
type regionSet struct {
	set *agentRuleSet
	raw []byte
}

type agentLive struct {
	rep agentReport
	at  time.Time
	bw  *liveBW // the last one-second reading (livebw.go)
}

// An agent that has not reported for this long is offline.
const agentOnline = 40 * time.Second

// dnsOffline: a server not heard from this long (three reports missed) is
// taken off the entry names at once. Shorter than agentOnline.
const dnsOffline = 30 * time.Second

// strayHold: while a server has been offline for less than this, addresses
// no server reports are not removed at once (see allOnline).
const strayHold = 2 * time.Minute

func newHub(a *App) *Hub {
	return &Hub{a: a, wake: make(chan struct{}, 1), changed: make(chan struct{}),
		live: map[string]*agentLive{}, batches: map[string]string{}, beats: map[string]time.Time{}, movedFrom: map[string]time.Time{}, started: time.Now()}
}

func (h *Hub) kick() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// run rebuilds the rule set when something changed, and every 30 seconds for
// plans that ran out in the meantime.
func (h *Hub) run(ctx context.Context) {
	go h.watchOffline(ctx)
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		h.refreshServers(ctx)
		h.a.resolveConflicts(ctx)
		h.a.holdMoved(ctx)
		h.a.finishServerMoves(ctx)
		h.rebuild()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-h.wake:
		}
	}
}

func (h *Hub) rebuild() {
	s := h.a.store.Get()
	if s == nil {
		return
	}
	now := time.Now()
	eff := h.a.EffectiveRules(s, now)
	sort.Slice(eff, func(i, j int) bool { return eff[i].ID < eff[j].ID })
	blocked := h.ourIPs()
	// What each place runs: the rules of its group, then rules that moved
	// away from it and are in their grace time, where their port is free.
	byPlace := map[string][]agentRule{}
	ports := map[string]map[int]bool{}
	caps := map[int64]int{}
	capOf := func(uid int64) int {
		c, ok := caps[uid]
		if !ok {
			if u := s.Users[uid]; u != nil {
				c = s.RateCap(u, now, h.a.cfg.IsAdmin(u.Email))
			}
			caps[uid] = c
		}
		return c
	}
	put := func(pl string, r *Rule) {
		if ports[pl] == nil {
			ports[pl] = map[int]bool{}
		}
		if ports[pl][r.Port] {
			return
		}
		ports[pl][r.Port] = true
		ar := agentRule{ID: r.ID, UserID: r.UserID, Port: r.Port, RateMbps: r.RateMbps, Targets: r.targetList(), Balance: r.Balance, PP: r.ProxyProtocol}
		if c := capOf(r.UserID); c > 0 {
			ar.Cap = c
		}
		byPlace[pl] = append(byPlace[pl], ar)
	}
	for _, r := range eff {
		if r.PortConflict {
			continue
		}
		for _, c := range h.a.ruleRegions(r) {
			put(place(s.groupID(r.Group), c), r)
		}
	}
	for _, r := range eff {
		if r.PrevGroup <= 0 || r.PrevUntil == nil || !r.PrevUntil.After(now) {
			continue
		}
		regions := r.PrevRegions
		if len(regions) == 0 {
			regions = h.a.ruleRegions(r)
		}
		for _, c := range regions {
			put(place(s.groupID(r.PrevGroup), c), r)
		}
	}
	sets := map[string]*regionSet{}
	lat := probeLatList(s) // nil while the probe page is off: no latency targets in the sets
	for _, g := range s.groupIDs() {
		for _, reg := range regionList {
			pl := place(g, reg.Code)
			rules := byPlace[pl]
			if rules == nil {
				rules = []agentRule{}
			}
			sort.Slice(rules, func(i, j int) bool { return rules[i].ID < rules[j].ID })
			body, _ := json.Marshal(struct {
				R  []agentRule `json:"r"`
				B  []string    `json:"b"`
				LT []string    `json:"lt,omitempty"`
			}{rules, blocked, lat})
			sum := sha256.Sum256(body)
			set := &agentRuleSet{Rev: hex.EncodeToString(sum[:8]), Rules: rules, Blocked: blocked, LatTargets: lat}
			raw, err := json.Marshal(set)
			if err != nil {
				return
			}
			sets[pl] = &regionSet{set, raw}
		}
	}
	keys := make([]string, 0, len(s.ServerRegions)+len(s.ServerGroups))
	for id, r := range s.ServerRegions {
		keys = append(keys, id+"="+r)
	}
	for id, g := range s.ServerGroups {
		keys = append(keys, id+"@"+strconv.Itoa(s.groupID(g)))
	}
	sort.Strings(keys)
	regionsKey := strings.Join(keys, ",")

	h.mu.Lock()
	defer h.mu.Unlock()
	same := h.sets != nil && regionsKey == h.regionsKey && len(sets) == len(h.sets)
	for code, x := range sets {
		if old := h.sets[code]; old == nil || old.set.Rev != x.set.Rev {
			same = false
		}
	}
	if same {
		return
	}
	h.sets, h.regionsKey = sets, regionsKey
	close(h.changed) // waiting agents look again (their place may have changed)
	h.changed = make(chan struct{})
}

// regionOf: the region a server forwards for: what an admin set, else the
// region in the agent's config (reported, or its last report when ""), else
// the default region.
func (h *Hub) regionOf(id, reported string) string {
	if s := h.a.store.Get(); s != nil {
		if r := s.ServerRegions[id]; validRegion(r) {
			return r
		}
	}
	if r := knownRegion(h.configRegionOf(id, reported)); r != "" {
		return r
	}
	return h.a.cfg.DefaultRegion
}

// configRegionOf: the region in a server's agent config: reported, or when ""
// the one in its last report (kept while it is offline, until a panel
// restart).
func (h *Hub) configRegionOf(id, reported string) string {
	if reported != "" {
		return reported
	}
	h.liveMu.RLock()
	defer h.liveMu.RUnlock()
	if l := h.live[id]; l != nil {
		return l.rep.Region
	}
	return ""
}

// ourIPs: the panel's addresses and every server's, sorted.
func (h *Hub) ourIPs() []string {
	seen := map[string]bool{}
	add := func(ip string) {
		if ip != "" {
			seen[ip] = true
		}
	}
	v4, v6 := h.a.ips.get()
	add(v4)
	add(v6)
	h.srvMu.RLock()
	for _, s := range h.srv {
		add(s.IPv4)
		add(s.IPv6)
	}
	h.srvMu.RUnlock()
	h.liveMu.RLock()
	for _, l := range h.live {
		add(l.rep.IPv4)
		add(l.rep.IPv6)
	}
	h.liveMu.RUnlock()
	out := make([]string, 0, len(seen))
	for ip := range seen {
		out = append(out, ip)
	}
	sort.Strings(out)
	return out
}

func (h *Hub) knownIP(ip string) bool {
	for _, x := range h.ourIPs() {
		if x == ip {
			return true
		}
	}
	return false
}

func (h *Hub) refreshServers(ctx context.Context) {
	h.srvMu.RLock()
	fresh := time.Since(h.srvAt) < time.Minute
	h.srvMu.RUnlock()
	if fresh {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	h.loadRemoved(cctx)
	// Offline servers stay until an admin removes them.
	rows, err := h.a.db.QueryContext(cctx, `SELECT id, name, ipv4, ipv6, last_seen FROM servers ORDER BY name`)
	if err != nil {
		h.srvMu.Lock()
		h.srvErr = true
		h.srvMu.Unlock()
		return
	}
	defer rows.Close()
	var out []ServerRow
	for rows.Next() {
		var s ServerRow
		// A report in flight when its server was removed may have written
		// the row again: a removed server is not listed.
		if rows.Scan(&s.ID, &s.Name, &s.IPv4, &s.IPv6, &s.LastSeen) == nil && !h.isRemoved(s.ID) {
			out = append(out, s)
		}
	}
	h.srvMu.Lock()
	h.srv, h.srvAt, h.srvErr = out, time.Now(), false
	h.srvMu.Unlock()
}

// forget drops what the panel holds in memory about server id (an admin
// removed it) and has the server list read again.
func (h *Hub) forget(id string) {
	h.liveMu.Lock()
	delete(h.live, id)
	delete(h.beats, id)
	delete(h.batches, id)
	h.liveMu.Unlock()
	h.cpu.forget(id)
	h.srvMu.Lock()
	h.srvAt = time.Time{}
	h.srvMu.Unlock()
}

func (h *Hub) servers() []ServerRow {
	h.srvMu.RLock()
	defer h.srvMu.RUnlock()
	return h.srv
}

// addrOf: a server's last known addresses (from its reports, else the list).
func (h *Hub) addrOf(id string) (string, string) {
	h.liveMu.RLock()
	l := h.live[id]
	h.liveMu.RUnlock()
	if l != nil {
		return l.rep.IPv4, l.rep.IPv6
	}
	for _, s := range h.servers() {
		if s.ID == id {
			return s.IPv4, s.IPv6
		}
	}
	return "", ""
}

func (h *Hub) nameOf(id string) string {
	if id == "" {
		return ""
	}
	h.liveMu.RLock()
	l := h.live[id]
	h.liveMu.RUnlock()
	if l != nil {
		return l.rep.Name
	}
	for _, s := range h.servers() {
		if s.ID == id {
			return s.Name
		}
	}
	if x, ok := h.removed.get(id); ok {
		return x.name
	}
	return id
}

// moved: a server now reports address now instead of prev. The old address
// goes on the moved-from list, which the DNS manager takes off the entry
// names at once instead of waiting for its health checks; the new one comes
// off the list (a server can get an address back).
func (h *Hub) moved(prev, now string) {
	h.liveMu.Lock()
	defer h.liveMu.Unlock()
	for ip, at := range h.movedFrom {
		if time.Since(at) > movedFromFor {
			delete(h.movedFrom, ip)
		}
	}
	if now != "" {
		delete(h.movedFrom, now)
	}
	if prev != "" && prev != now {
		h.movedFrom[prev] = time.Now()
		log.Printf("server address changed: %s → %s", prev, now)
	}
}

// movedFromFor: how long an address a server moved away from is remembered;
// the regular health checks remove a record well within that.
const movedFromFor = time.Hour

// movedFromIPs: addresses servers moved away from that no online server has.
func (h *Hub) movedFromIPs() map[string]bool {
	h.liveMu.RLock()
	defer h.liveMu.RUnlock()
	out := map[string]bool{}
	for ip, at := range h.movedFrom {
		if time.Since(at) <= movedFromFor {
			out[ip] = true
		}
	}
	for _, l := range h.live {
		if time.Since(l.at) < agentOnline {
			delete(out, l.rep.IPv4)
			delete(out, l.rep.IPv6)
		}
	}
	return out
}

// allOnline: every server the panel knows is accounted for. Then an address
// none of them reports belongs to no server: the DNS manager removes it at
// once. False right after a panel restart, before the servers are loaded, or
// when they could not be read, and while a server has been offline for less
// than strayHold (others are left to the DNS health checks meanwhile).
// Servers offline for longer do not count: their own addresses are off the
// names already (dnsOffline), and they stay listed until an admin removes
// them, so they would hold the cleanup back for good.
func (h *Hub) allOnline() bool {
	if time.Since(h.started) < time.Minute {
		return false
	}
	h.srvMu.RLock()
	rows, bad := h.srv, h.srvErr
	h.srvMu.RUnlock()
	if bad || len(rows) == 0 {
		return false
	}
	h.liveMu.RLock()
	defer h.liveMu.RUnlock()
	online := 0
	for _, s := range rows {
		at := h.started // not heard from since the panel started
		if l := h.live[s.ID]; l != nil {
			at = l.at
		}
		switch since := time.Since(at); {
		case since < agentOnline:
			online++
		case since < strayHold:
			return false
		}
	}
	return online > 0
}

// watchOffline notices servers going offline (no report for dnsOffline)
// and has the DNS manager take them off the entry names right away.
func (h *Hub) watchOffline(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	down := map[string]bool{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		changed := false
		h.liveMu.RLock()
		for id, l := range h.live {
			off := time.Since(l.at) >= dnsOffline
			if off && !down[id] {
				log.Printf("agent %s offline: no report for %s", l.rep.Name, time.Since(l.at).Round(time.Second))
				changed = true
			}
			down[id] = off
		}
		h.liveMu.RUnlock()
		if changed && h.a.dns != nil {
			h.a.dns.kick()
		}
	}
}

// offlineIPs: addresses of servers that are offline now, which no online
// server has: those it reported last, and (after a panel restart) those in
// the servers table of servers not heard from since. Empty in the first
// minute after a start, while the servers report in.
func (h *Hub) offlineIPs() map[string]bool {
	out := map[string]bool{}
	if time.Since(h.started) < time.Minute {
		return out
	}
	h.srvMu.RLock()
	rows := h.srv
	h.srvMu.RUnlock()
	h.liveMu.RLock()
	defer h.liveMu.RUnlock()
	add := func(ips ...string) {
		for _, ip := range ips {
			if ip != "" {
				out[ip] = true
			}
		}
	}
	for _, l := range h.live {
		if time.Since(l.at) >= dnsOffline {
			add(l.rep.IPv4, l.rep.IPv6)
		}
	}
	for _, s := range rows {
		if h.live[s.ID] == nil {
			add(s.IPv4, s.IPv6)
		}
	}
	for _, l := range h.live {
		if time.Since(l.at) < dnsOffline {
			delete(out, l.rep.IPv4)
			delete(out, l.rep.IPv6)
		}
	}
	return out
}

// online: the latest report of every agent heard from recently, by name;
// removed servers are left out.
func (h *Hub) online() []agentReport {
	h.liveMu.RLock()
	defer h.liveMu.RUnlock()
	var out []agentReport
	for id, l := range h.live {
		if time.Since(l.at) < agentOnline && !h.isRemoved(id) {
			rep := l.rep
			if b := l.bw; b != nil && time.Since(b.at) < liveFresh {
				rep.RxBps, rep.TxBps, rep.Rules = b.s.RxBps, b.s.TxBps, b.s.Rules
				if b.s.Load != nil {
					rep.Load = b.s.Load
				}
			}
			out = append(out, rep)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// blockedV4: IPv4 addresses of online servers that are blocked from
// mainland China. DNS keeps them off the entry names (but never removes a
// name's last record) until they answer again or an admin gives the server
// a new IP.
func (h *Hub) blockedV4() map[string]bool {
	out := map[string]bool{}
	for _, r := range h.online() {
		if r.v4Blocked() {
			out[r.IPv4] = true
		}
	}
	return out
}

// blockedV6: IPv6 addresses of online servers that are blocked from
// mainland China. DNS keeps them off every entry name until they answer
// again.
func (h *Hub) blockedV6() map[string]bool {
	out := map[string]bool{}
	for _, r := range h.online() {
		if r.v6Blocked() {
			out[r.IPv6] = true
		}
	}
	return out
}

// liveIPs: addresses of the agents online now (for DNS).
func (h *Hub) liveIPs() (map[string]bool, map[string]bool) { return h.liveIPsIn(0, "") }

// liveIPsIn: like liveIPs, only the servers of group g in one region
// (0 and "" for all).
func (h *Hub) liveIPsIn(g int, region string) (map[string]bool, map[string]bool) {
	v4, v6 := map[string]bool{}, map[string]bool{}
	for _, r := range h.online() {
		if region != "" && h.regionOf(r.ServerID, r.Region) != region {
			continue
		}
		if g > 0 && h.groupOf(r.ServerID) != g {
			continue
		}
		if s := h.a.store.Get(); g > 0 && s != nil && (s.ServerMoves[r.ServerID] != nil || s.ServerDNSOff[r.ServerID]) {
			continue // on its way to another group, or kept off the entry names
		}
		if r.IPv4 != "" {
			v4[r.IPv4] = true
		}
		if r.IPv6 != "" {
			v6[r.IPv6] = true
		}
	}
	return v4, v6
}

// problem: what keeps a rule from working on some server, if anything.
func (h *Hub) problem(id int64) string {
	on := h.online()
	for _, r := range on {
		if p := r.Problems[id]; p != "" {
			if len(on) > 1 {
				return r.Name + "：" + p
			}
			return p
		}
	}
	return ""
}

// portBusy: a server of group g in one of these regions has another
// program listening on the port.
func (h *Hub) portBusy(p, g int, regions []string) bool {
	for _, r := range h.online() {
		if h.groupOf(r.ServerID) != g || !hasRegion(regions, h.regionOf(r.ServerID, r.Region)) {
			continue
		}
		i := sort.SearchInts(r.BusyPorts, p)
		if i < len(r.BusyPorts) && r.BusyPorts[i] == p {
			return true
		}
	}
	return false
}

// ---------------- HTTP: /api/agent/* ----------------

var agentIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func (a *App) agentAuth(w http.ResponseWriter, r *http.Request) (string, bool) {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(tok), []byte(a.cfg.AgentToken)) != 1 {
		http.NotFound(w, r)
		return "", false
	}
	id := r.Header.Get("X-Agent-ID")
	if !agentIDRe.MatchString(id) {
		writeErr(w, userErr(400, "bad agent id"))
		return "", false
	}
	return id, true
}

var regionRe = regexp.MustCompile(`^[a-z0-9-]{2,32}$`)

// cleanRegion: the region an agent reports (report key "region", header
// X-Agent-Region), or "" if it is not plausible. regionOf decides whether it
// is a region this panel knows.
func cleanRegion(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if !regionRe.MatchString(s) {
		return ""
	}
	return s
}

// handleAgentRules: GET /api/agent/rules?rev=X answers at once when the rules
// differ from X, otherwise waits up to 50 seconds for a change (204 if none).
// A server removed while it waited gets 410, not the rules of the default
// group its place falls back to once its rows are gone.
func (a *App) handleAgentRules(w http.ResponseWriter, r *http.Request) {
	id, ok := a.agentAuth(w, r)
	if !ok {
		return
	}
	have := r.URL.Query().Get("rev")
	region := cleanRegion(r.Header.Get("X-Agent-Region"))
	timeout := time.NewTimer(50 * time.Second)
	defer timeout.Stop()
	for {
		if a.refuseRemoved(w, id) {
			return
		}
		pl := a.hub.placeOf(id, region)
		a.hub.mu.RLock()
		rs, changed := a.hub.sets[pl], a.hub.changed
		a.hub.mu.RUnlock()
		if rs == nil {
			writeErr(w, userErr(503, "panel is starting"))
			return
		}
		if rs.set.Rev != have {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.Write(rs.raw)
			return
		}
		select {
		case <-changed:
		case <-timeout.C:
			if !a.refuseRemoved(w, id) {
				w.WriteHeader(http.StatusNoContent)
			}
			return
		case <-r.Context().Done():
			return
		}
	}
}

var monthRe = regexp.MustCompile(`^20[0-9]{2}-(0[1-9]|1[0-2])$`)

// handleAgentReport: POST /api/agent/report every 10 seconds per agent.
func (a *App) handleAgentReport(w http.ResponseWriter, r *http.Request) {
	id, ok := a.agentAuth(w, r)
	if !ok || a.refuseRemoved(w, id) {
		return
	}
	var rep agentReport
	if err := json.NewDecoder(r.Body).Decode(&rep); err != nil || rep.ServerID != id {
		writeErr(w, userErr(400, "bad report"))
		return
	}
	if len([]rune(rep.Name)) > 64 {
		rep.Name = string([]rune(rep.Name)[:64])
	}
	if rep.Name == "" {
		rep.Name = id
	}
	if !validPublicIP(rep.IPv4, true) {
		rep.IPv4 = ""
	}
	if !validPublicIP(rep.IPv6, false) {
		rep.IPv6 = ""
	}
	sort.Ints(rep.BusyPorts)
	rep.Region = cleanRegion(rep.Region)
	ctx := r.Context()
	h := a.hub

	// Traffic: write the batch once; an error makes the agent send it again.
	h.liveMu.RLock()
	seen := rep.Batch == "" || h.batches[id] == rep.Batch
	h.liveMu.RUnlock()
	if !seen && len(rep.Traffic) > 0 {
		if err := a.writeTraffic(ctx, rep.Traffic); err != nil {
			log.Printf("agent %s: traffic not saved: %v", rep.Name, err)
			writeErr(w, errDB)
			return
		}
	}
	for _, p := range rep.History {
		if p.At%300 != 0 || p.At > time.Now().Unix() {
			continue
		}
		a.db.ExecContext(ctx, `INSERT INTO bw_history (server_id, ts, rx_bps, tx_bps) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE rx_bps=VALUES(rx_bps), tx_bps=VALUES(tx_bps)`,
			id, time.Unix(p.At, 0).UTC(), max(p.Rx, 0), max(p.Tx, 0))
	}

	rep.Traffic, rep.History = nil, nil
	h.liveMu.Lock()
	// Removed while this report was on its way (the check above came
	// first): it is not taken. Removing takes this lock to forget the
	// server, after marking it removed.
	if h.isRemoved(id) {
		h.liveMu.Unlock()
		a.refuseRemoved(w, id)
		return
	}
	old := h.live[id]
	nl := &agentLive{rep: rep, at: time.Now()}
	if old != nil {
		nl.bw = old.bw
	}
	h.live[id] = nl
	h.cpu.add(id, rep.Load, nl.at)
	if rep.Batch != "" {
		h.batches[id] = rep.Batch
	}
	beat := h.beats[id]
	h.liveMu.Unlock()

	newIPs := old == nil || old.rep.IPv4 != rep.IPv4 || old.rep.IPv6 != rep.IPv6
	if old != nil && time.Since(old.at) >= dnsOffline {
		log.Printf("agent %s back online after %s", rep.Name, time.Since(old.at).Round(time.Second))
		a.dns.back(rep.IPv4, rep.IPv6)
	}
	if newIPs {
		// The addresses this server had before: from its last report, or
		// after a panel restart from the servers table.
		var prev4, prev6 string
		if old != nil {
			prev4, prev6 = old.rep.IPv4, old.rep.IPv6
		} else {
			a.db.QueryRowContext(ctx, `SELECT ipv4, ipv6 FROM servers WHERE id=?`, id).Scan(&prev4, &prev6)
		}
		h.moved(prev4, rep.IPv4)
		h.moved(prev6, rep.IPv6)
	}
	if (newIPs || time.Since(beat) > 5*time.Minute) && !h.isRemoved(id) {
		_, err := a.db.ExecContext(ctx, `INSERT INTO servers (id, name, ipv4, ipv6, last_seen, created_at) VALUES (?,?,?,?,UTC_TIMESTAMP(),UTC_TIMESTAMP())
			ON DUPLICATE KEY UPDATE name=VALUES(name), ipv4=VALUES(ipv4), ipv6=VALUES(ipv6), last_seen=VALUES(last_seen)`, id, rep.Name, rep.IPv4, rep.IPv6)
		if err == nil {
			h.liveMu.Lock()
			h.beats[id] = time.Now()
			h.liveMu.Unlock()
		}
		if newIPs {
			log.Printf("agent %s online: %s %s", rep.Name, rep.IPv4, rep.IPv6)
			h.srvMu.Lock()
			h.srvAt = time.Time{}
			h.srvMu.Unlock()
			h.kick()
			a.dns.kick()
		}
	}
	// IPv6 blocked from mainland China, or answering again: DNS follows.
	if was := old != nil && old.rep.v6Blocked(); was != rep.v6Blocked() {
		if was {
			log.Printf("gfw: %s IPv6 %s answers from mainland China again", rep.Name, old.rep.IPv6)
		} else {
			log.Printf("gfw: %s IPv6 %s is blocked from mainland China (%d/%d answered); taking it off the entry names", rep.Name, rep.IPv6, rep.GFW6.CN, rep.GFW6.CNTotal)
		}
		a.dns.kick()
	}
	// IPv4 blocked from mainland China, or answering again: DNS follows. A
	// new IPv4 is up to an admin; the server reports it like any new address.
	if was := old != nil && old.rep.v4Blocked(); was != rep.v4Blocked() {
		if was && old.rep.IPv4 != rep.IPv4 {
			log.Printf("gfw: %s has a new IPv4 %s (the blocked one was %s)", rep.Name, rep.IPv4, old.rep.IPv4)
		} else if was {
			log.Printf("gfw: %s IPv4 %s answers from mainland China again", rep.Name, rep.IPv4)
		} else {
			log.Printf("gfw: %s IPv4 %s is blocked from mainland China (%d/%d answered); taking it off the entry names, change its IP by hand", rep.Name, rep.IPv4, rep.GFW.CN, rep.GFW.CNTotal)
		}
		a.dns.kick()
	}
	if old != nil && old.rep.Region != rep.Region {
		a.dns.kick() // its configured region changed: it may belong on other names
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// Agents that serve the same rules report them at the same time. Each batch
// is written in rule order, so two of them lock the same rows in the same
// order; a deadlock that still happens (InnoDB gap locks on new rows) is
// retried a few times instead of failing the report.
func (a *App) writeTraffic(ctx context.Context, ds []trafficDelta) error {
	ds = slices.Clone(ds)
	slices.SortFunc(ds, func(x, y trafficDelta) int {
		if c := cmp.Compare(x.RuleID, y.RuleID); c != 0 {
			return c
		}
		return cmp.Compare(x.Month, y.Month)
	})
	var err error
	for try := 0; try < 4; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(time.Duration(50+rand.IntN(150)) * time.Millisecond):
			}
		}
		if err = a.writeTrafficOnce(ctx, ds); err == nil || !(isMySQLErr(err, 1213) || isMySQLErr(err, 1205)) {
			return err
		}
	}
	return err
}

func (a *App) writeTrafficOnce(ctx context.Context, ds []trafficDelta) error {
	s := a.store.Get()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	hour := time.Now().UTC().Truncate(time.Hour)
	for _, d := range ds {
		if d.RuleID <= 0 || !monthRe.MatchString(d.Month) || (d.In == 0 && d.Out == 0) {
			continue
		}
		uid := d.UserID
		if s != nil {
			if r := s.Rules[d.RuleID]; r != nil {
				uid = r.UserID
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO traffic (rule_id, user_id, month, in_bytes, out_bytes) VALUES (?,?,?,?,?) ON DUPLICATE KEY UPDATE in_bytes=in_bytes+VALUES(in_bytes), out_bytes=out_bytes+VALUES(out_bytes)`,
			d.RuleID, uid, d.Month, d.In, d.Out); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO traffic_hourly (rule_id, hour, user_id, in_bytes, out_bytes) VALUES (?,?,?,?,?) ON DUPLICATE KEY UPDATE in_bytes=in_bytes+VALUES(in_bytes), out_bytes=out_bytes+VALUES(out_bytes)`,
			d.RuleID, hour, uid, d.In, d.Out); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func validPublicIP(s string, want4 bool) bool {
	if s == "" {
		return false
	}
	ip, err := netip.ParseAddr(s)
	if err != nil || ip.Is4() != want4 || !ip.IsGlobalUnicast() {
		return false
	}
	for _, p := range forbiddenNets {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
