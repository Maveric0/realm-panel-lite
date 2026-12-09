package app

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// The probe page (/probe): a read-only status page of the forwarding
// servers, apart from the panel. No account: one shared access password
// that an administrator sets under 管理 → 设置. The page is off until it is
// switched on and has a password.
//
//   - A device that entered the password keeps a signed cookie (no table).
//     The cookie names the epoch it was made in; raising the epoch, or a new
//     password, makes every device enter the password again.
//   - Five wrong passwords from one address pause that address for five
//     minutes.
//   - Unless the administrator allows it, addresses are masked and the entry
//     names (which resolve to the same addresses) are left out.
//   - Every viewer gets the same frame, built at most once a second.
const (
	setProbeOn     = "probe_on"          // "1": the page is on (it also needs a password)
	setProbePass   = "probe_pass"        // bcrypt hash of the access password
	setProbePassAt = "probe_pass_at"     // unix time the password was set
	setProbeEpoch  = "probe_epoch"       // goes up to make every device enter the password again
	setProbeShowIP = "probe_show_ip"     // "1": addresses and entry names in full
	setProbeHide   = "probe_hide_groups" // server groups that are not shown, "2,5"

	probeCookie   = "rp_probe"
	probeRemember = 30 * 24 * time.Hour // "remember this device"
	probeSession  = 12 * time.Hour      // otherwise: until the browser closes, at most this long

	probeMaxFails = 5
	probeLockFor  = 5 * time.Minute

	probeSlowTTL  = time.Minute      // numbers read from the database are this fresh
	probeCols     = 96               // chart columns: 24 hours in 15-minute steps
	probeColSecs  = 900              //
	probeStreamIP = 6                // open streams per address
	probeStreams  = 200              // and in all
	probeStreamTO = 10 * time.Minute // then the browser reconnects (and the cookie is checked again)
)

// probeLatTargets: where the agents measure their latency to mainland
// China: telecom, unicom and mobile (rows) in Beijing, Shanghai and
// Guangdong (columns), province nodes from the Zstatic CDN node directory.
var probeLatTargets = []string{
	"bj-ct-v4.ip.zstaticcdn.com:80", "sh-ct-v4.ip.zstaticcdn.com:80", "gd-ct-v4.ip.zstaticcdn.com:80",
	"bj-cu-v4.ip.zstaticcdn.com:80", "sh-cu-v4.ip.zstaticcdn.com:80", "gd-cu-v4.ip.zstaticcdn.com:80",
	"bj-cm-v4.ip.zstaticcdn.com:80", "sh-cm-v4.ip.zstaticcdn.com:80", "gd-cm-v4.ip.zstaticcdn.com:80",
}

func probeOn(s *Snapshot) bool {
	return s != nil && s.Settings[setProbeOn] == "1" && s.Settings[setProbePass] != ""
}

// probeLatList: the latency targets for the agents; none while the page is
// off, so nothing is measured for a page nobody can open.
func probeLatList(s *Snapshot) []string {
	if !probeOn(s) {
		return nil
	}
	return probeLatTargets
}

func probeEpoch(s *Snapshot) string {
	if n, err := strconv.ParseUint(s.Settings[setProbeEpoch], 10, 63); err == nil {
		return strconv.FormatUint(n, 10)
	}
	return "0"
}

// probeHidden: the server groups an administrator keeps off the page.
func probeHidden(s *Snapshot) map[int]bool {
	out := map[int]bool{}
	for _, f := range strings.Split(s.Settings[setProbeHide], ",") {
		if id, err := strconv.Atoi(strings.TrimSpace(f)); err == nil && id > 0 {
			out[id] = true
		}
	}
	return out
}

// ---------------- access ----------------

// probeToken: "<expires>.<epoch>.<mac>". The MAC also covers the password
// hash, so a token made for an old password is worth nothing.
func (a *App) probeToken(s *Snapshot, exp time.Time) string {
	body := strconv.FormatInt(exp.Unix(), 10) + "." + probeEpoch(s)
	return body + "." + a.mac("probe", body+"|"+s.Settings[setProbePass])
}

func (a *App) probeTokenOK(s *Snapshot, tok string, now time.Time) bool {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || len(tok) > 200 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || now.Unix() >= exp || parts[1] != probeEpoch(s) {
		return false
	}
	want := a.mac("probe", parts[0]+"."+parts[1]+"|"+s.Settings[setProbePass])
	return subtle.ConstantTimeCompare([]byte(want), []byte(parts[2])) == 1
}

// probeAuthed: the page is on and this browser entered the password.
func (a *App) probeAuthed(r *http.Request) bool {
	s := a.store.Get()
	if !probeOn(s) {
		return false
	}
	c, err := r.Cookie(probeCookie)
	return err == nil && a.probeTokenOK(s, c.Value, time.Now())
}

// probeGate counts wrong passwords per address.
type probeGate struct {
	mu sync.Mutex
	m  map[string]*probeTries
}

type probeTries struct {
	fails []time.Time
	until time.Time
}

// locked: how long this address still has to wait; 0 if it may try.
func (g *probeGate) locked(ip string, now time.Time) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	if t := g.m[ip]; t != nil && now.Before(t.until) {
		return t.until.Sub(now)
	}
	return 0
}

// fail records a wrong password: the tries left, or for how long the
// address is paused now.
func (g *probeGate) fail(ip string, now time.Time) (left int, lock time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m == nil || len(g.m) > 50000 { // bound memory under attack
		g.m = map[string]*probeTries{}
	}
	t := g.m[ip]
	if t == nil {
		t = &probeTries{}
		g.m[ip] = t
	}
	kept := t.fails[:0]
	for _, at := range t.fails {
		if now.Sub(at) < probeLockFor {
			kept = append(kept, at)
		}
	}
	t.fails = append(kept, now)
	if len(t.fails) >= probeMaxFails {
		t.fails, t.until = nil, now.Add(probeLockFor)
		return 0, probeLockFor
	}
	return probeMaxFails - len(t.fails), 0
}

func (g *probeGate) ok(ip string) {
	g.mu.Lock()
	delete(g.m, ip)
	g.mu.Unlock()
}

// reset forgets every address (a new password: nobody stays paused for
// tries at the old one).
func (g *probeGate) reset() {
	g.mu.Lock()
	g.m = nil
	g.mu.Unlock()
}

func secsUp(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }

// handleProbeState: GET /api/probe/state, what the page shows first: the
// "probe is off" notice, the password prompt, or the servers.
func (a *App) handleProbeState(w http.ResponseWriter, r *http.Request) {
	on := probeOn(a.store.Get())
	out := map[string]any{"enabled": on, "authed": on && a.probeAuthed(r)}
	if d := a.probe.gate.locked(clientIP(r), time.Now()); on && d > 0 {
		out["retry_after"] = secsUp(d)
	}
	writeJSON(w, 200, out)
}

// handleProbeLogin: POST /api/probe/login {password, remember}.
func (a *App) handleProbeLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Remember bool   `json:"remember"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	s := a.store.Get()
	if !probeOn(s) {
		writeJSON(w, 403, map[string]any{"error": "探针未开启", "off": true})
		return
	}
	ip, now := clientIP(r), time.Now()
	if d := a.probe.gate.locked(ip, now); d > 0 {
		writeJSON(w, 429, map[string]any{"error": "尝试次数过多，请稍后再试", "retry_after": secsUp(d)})
		return
	}
	// Every try costs a bcrypt comparison: keep them rare whoever asks.
	if !a.limits.allow("probe:all", 120, time.Minute) {
		writeJSON(w, 429, map[string]any{"error": "现在尝试的人太多，请一分钟后再试", "retry_after": 60})
		return
	}
	pw := req.Password
	if pw == "" || len(pw) > 72 || bcrypt.CompareHashAndPassword([]byte(s.Settings[setProbePass]), []byte(pw)) != nil {
		left, lock := a.probe.gate.fail(ip, now)
		if lock > 0 {
			log.Printf("probe: %s paused for %s after %d wrong passwords", ip, lock, probeMaxFails)
			writeJSON(w, 429, map[string]any{"error": "尝试次数过多，请稍后再试", "retry_after": secsUp(lock)})
			return
		}
		writeJSON(w, 401, map[string]any{"error": "密码不正确", "left": left})
		return
	}
	a.probe.gate.ok(ip)
	c := &http.Cookie{Name: probeCookie, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode}
	if req.Remember {
		exp := now.Add(probeRemember)
		c.Value, c.Expires = a.probeToken(s, exp), exp
	} else {
		c.Value = a.probeToken(s, now.Add(probeSession)) // no Expires: gone when the browser closes
	}
	http.SetCookie(w, c)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleProbeLogout: POST /api/probe/logout (the page's "lock").
func (a *App) handleProbeLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: probeCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	writeJSON(w, 200, map[string]any{"ok": true})
}

// probeOnly: h for browsers that entered the password.
func (a *App) probeOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !probeOn(a.store.Get()) {
			writeJSON(w, 403, map[string]any{"error": "探针未开启", "off": true})
			return
		}
		if !a.probeAuthed(r) {
			writeJSON(w, 401, map[string]any{"error": "请先输入访问密码"})
			return
		}
		h(w, r)
	}
}

// handleProbePage: GET /probe.
func (a *App) handleProbePage(w http.ResponseWriter, r *http.Request) {
	b, err := webFS.ReadFile("web/probe.html")
	if err != nil {
		http.Error(w, "missing", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Write(b)
}

// ---------------- what the page shows ----------------

type probeReach struct {
	N       int  `json:"n"`  // mainland servers that answered in the last check
	Of      int  `json:"of"` // out of this many
	Blocked bool `json:"blocked,omitempty"`
}

// probeServer: one server on the page. Without live numbers (offline) only
// the first block is meaningful.
type probeServer struct {
	ID         string `json:"id"` // unique on the page and safe in markup; not the machine id
	Name       string `json:"name"`
	Group      string `json:"g"`
	Region     string `json:"r"` // HK
	RegionName string `json:"rn"`
	State      string `json:"st"`             // ok busy warn fail down
	Note       string `json:"note,omitempty"` // why it needs attention
	Base       int    `json:"base"`           // bandwidth limit, Mbps (0: not set)
	V4         string `json:"v4"`             // masked unless the administrator shows addresses
	V6         string `json:"v6"`             //
	Dom        string `json:"dom"`            // entry name of its place; "" when addresses are masked
	Entry      string `json:"entry"`          // in load keep gfw gfwkeep gfw6 off move down
	EntryUntil int64  `json:"entry_until,omitempty"`
	Rules      int    `json:"rules"`
	Bad        int    `json:"bad"`
	OffSec     int    `json:"off_sec,omitempty"` // offline for this long

	Rx     uint64      `json:"rx"` // bits per second
	Tx     uint64      `json:"tx"`
	CPU    float64     `json:"cpu"`
	Cores  int         `json:"cores"`
	MemU   uint64      `json:"mu"` // bytes
	MemT   uint64      `json:"mt"`
	Boot   int64       `json:"boot,omitempty"`
	Port   float64     `json:"port"` // outgoing ports in use, percent
	R4     *probeReach `json:"r4,omitempty"`
	R6     *probeReach `json:"r6,omitempty"`
	Last   int         `json:"last"` // seconds since it was heard from
	DiskU  uint64      `json:"du"`
	DiskT  uint64      `json:"dt"`
	LoadAv [3]float64  `json:"la"`
	TCP    int         `json:"tcp"`
	UDP    int         `json:"udp"`
	Cum    [2]uint64   `json:"cum"`           // bytes in and out since boot
	Lat    [][]*int    `json:"lat,omitempty"` // ms, carriers × cities; null: no answer
	Agent  string      `json:"agent,omitempty"`
	Gost   string      `json:"gost,omitempty"`
	Avg1h  uint64      `json:"avg1h"` // bits per second, the larger of in and out
	Avg12h uint64      `json:"avg12h"`
	Busy   string      `json:"busiest,omitempty"` // "21:00–22:00", the busiest hour of the last 12
	Today  [2]uint64   `json:"today"`             // bytes in and out since midnight (Hong Kong)
	Week   [2]uint64   `json:"week"`              // the last 7 days

	sid string // the machine id
	grp int
}

type probeSum struct {
	Today  uint64 `json:"today"` // bytes forwarded today (Hong Kong), in and out
	Month  uint64 `json:"month"`
	Peak   uint64 `json:"peak"`    // highest 5-minute bandwidth of the last 24 hours, bits per second
	PeakAt int64  `json:"peak_at"` // unix seconds
}

type probeFrame struct {
	At      int64         `json:"at"` // unix milliseconds
	ShowIP  bool          `json:"show_ip"`
	Servers []probeServer `json:"servers"`
	Sum     probeSum      `json:"sum"`
}

type probeSeries struct {
	Rx []int64 `json:"rx"` // bits per second, the highest 5-minute average in each column
	Tx []int64 `json:"tx"`
}

type probeHist struct {
	T0     int64                  `json:"t0"`   // start of the first column, unix seconds
	Step   int                    `json:"step"` // seconds per column
	Series map[string]probeSeries `json:"series"`
}

type sparkRing struct {
	rx, tx [60]uint64
	n      int // samples written in all
}

// probeKnown: a server as it was when last online. The addresses are kept
// as reported: whether they are shown is decided when a frame is built.
type probeKnown struct {
	srv      probeServer
	ip4, ip6 string
	region   string // hk
	lastOn   time.Time
}

// probeState: everything the probe page keeps in memory.
type probeState struct {
	gate probeGate

	spMu   sync.Mutex
	sparks map[string]*sparkRing // by machine id: the last 60 one-second readings

	frMu   sync.Mutex
	frAt   time.Time
	frame  *probeFrame
	frJSON []byte
	known  map[string]*probeKnown // servers seen online or in the server list: shown offline while silent

	slowMu   sync.Mutex
	slow     *probeSlow
	slowBusy bool

	stMu  sync.Mutex
	stIP  map[string]int
	stAll int
}

func newProbeState() *probeState {
	return &probeState{sparks: map[string]*sparkRing{}, known: map[string]*probeKnown{}, stIP: map[string]int{}}
}

// spark adds a one-second reading (bits per second).
func (p *probeState) spark(id string, rx, tx uint64) {
	if p == nil {
		return
	}
	p.spMu.Lock()
	defer p.spMu.Unlock()
	if len(p.sparks) > 4096 {
		p.sparks = map[string]*sparkRing{}
	}
	s := p.sparks[id]
	if s == nil {
		s = &sparkRing{}
		p.sparks[id] = s
	}
	s.rx[s.n%60], s.tx[s.n%60] = rx, tx
	s.n++
}

// sparkOf: the readings of the last minute, oldest first.
func (p *probeState) sparkOf(id string) (rx, tx []uint64) {
	p.spMu.Lock()
	defer p.spMu.Unlock()
	s := p.sparks[id]
	if s == nil {
		return nil, nil
	}
	k := min(s.n, 60)
	rx, tx = make([]uint64, k), make([]uint64, k)
	for i := 0; i < k; i++ {
		j := (s.n - k + i) % 60
		rx[i], tx[i] = s.rx[j], s.tx[j]
	}
	return rx, tx
}

// maskIP: "203.0.113.34" → "203.0.•••.•••"; "2001:db8:…" → "2001:db8:••••:••••".
func maskIP(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	if a.Is4() {
		b := a.As4()
		return fmt.Sprintf("%d.%d.•••.•••", b[0], b[1])
	}
	b := a.As16()
	return fmt.Sprintf("%x:%x:••••:••••", uint16(b[0])<<8|uint16(b[1]), uint16(b[2])<<8|uint16(b[3]))
}

// probeKey: a name as a key that is safe anywhere in the page's markup.
func probeKey(name string) string {
	var b strings.Builder
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	if b.Len() == 0 {
		return "server"
	}
	return b.String()
}

// heard: when server id was last heard from, its one-second readings
// included; zero if never.
func (h *Hub) heard(id string) time.Time {
	h.liveMu.RLock()
	defer h.liveMu.RUnlock()
	l := h.live[id]
	if l == nil {
		return time.Time{}
	}
	if l.bw != nil && l.bw.at.After(l.at) {
		return l.bw.at
	}
	return l.at
}

// rulesAt: how many rules the servers of a place forward.
func (h *Hub) rulesAt(pl string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if rs := h.sets[pl]; rs != nil && rs.set != nil {
		return len(rs.set.Rules)
	}
	return 0
}

func round1(v float64) float64 { return float64(int64(v*10+0.5)) / 10 }

// latMatrix: an agent's latency round as carriers × cities; nil unless the
// round is for the panel's current targets.
func latMatrix(p *probeStats, key string) [][]*int {
	n := len(probeLatTargets)
	if p == nil || key == "" || p.LatKey != key || len(p.Lat) != n || n%3 != 0 {
		return nil
	}
	out := make([][]*int, 3)
	for i := range out {
		row := make([]*int, n/3)
		for j := range row {
			if v := p.Lat[i*(n/3)+j]; v >= 0 {
				row[j] = &v
			}
		}
		out[i] = row
	}
	return out
}

// probeJudge sets a server's state, entry status and note from what is
// known about it. A server without live numbers is judged by its caller.
func probeJudge(x *probeServer, in probeFacts) {
	hhmm := func(t time.Time) string { return t.In(hkZone).Format("15:04") }
	x.Entry = "in"
	switch {
	case in.v4Blocked && in.v4Kept:
		x.Entry = "gfwkeep"
	case in.v4Blocked:
		x.Entry = "gfw"
	case in.dnsOff:
		x.Entry = "off"
	case in.moving:
		x.Entry = "move"
	case in.shedOff:
		x.Entry = "load"
		if !in.shedUntil.IsZero() {
			x.EntryUntil = in.shedUntil.Unix()
		}
	case in.shedHeld:
		x.Entry = "keep"
	case in.v6Blocked:
		x.Entry = "gfw6"
	}
	load := 0.0
	if x.Base > 0 {
		load = float64(max(x.Rx, x.Tx)) * 100 / (float64(x.Base) * 1e6)
	}
	reach := func(r *probeReach) string {
		if r == nil {
			return ""
		}
		return fmt.Sprintf("大陆 %d/%d 可达", r.N, r.Of)
	}
	// A blocked IPv4 stays on a name as its last record (see dns.go round).
	v4Off := "已从入口域名摘下"
	if in.v4Kept {
		v4Off = "它是入口域名里最后一个 IPv4，暂时保留"
	}
	switch {
	case in.v4Blocked && in.v6Blocked && in.v4Kept:
		x.State, x.Note = "fail", "IPv4 和 IPv6 都被墙；IPv6 已从入口域名摘下，IPv4 是入口域名里最后一个，暂时保留"
	case in.v4Blocked && in.v6Blocked:
		x.State, x.Note = "fail", "IPv4 和 IPv6 都被墙，已从入口域名摘下"
	case in.v4Blocked:
		x.State, x.Note = "fail", "IPv4 被墙："+reach(x.R4)+"，"+v4Off
		if x.V6 != "" {
			x.Note += "；IPv6 正常"
		}
	case in.v6Blocked:
		x.State, x.Note = "fail", "IPv6 被墙："+reach(x.R6)+"，IPv6 已从入口域名摘下；IPv4 正常"
	case in.shedOff || in.shedHeld || load >= shedPct:
		x.State = "busy"
		hot := ""
		if m := int(in.hot.Minutes()); m > 0 {
			hot = fmt.Sprintf("过去 1 小时有 %d 分钟负载 ≥%.0f%%", m, shedPct)
		} else {
			hot = fmt.Sprintf("当前负载 %.0f%%", load)
		}
		switch {
		case in.shedOff && !in.shedUntil.IsZero():
			x.Note = "繁忙：" + hot + "，已从入口域名摘下，" + hhmm(in.shedUntil) + " 恢复"
		case in.shedOff:
			x.Note = "繁忙：" + hot + "，已从入口域名摘下"
		case in.shedHeld:
			x.Note = "繁忙：" + hot + "；它是这个地区最后一台，仍留在入口域名里"
		default:
			x.Note = "繁忙：" + hot
		}
	case x.Port >= 80:
		x.State, x.Note = "warn", fmt.Sprintf("临时端口已用 %.0f%%，超过 80%% 提醒线", x.Port)
	case x.CPU >= 90:
		x.State, x.Note = "warn", fmt.Sprintf("CPU %.0f%%，超过 90%% 提醒线", x.CPU)
	default:
		x.State = "ok"
	}
}

// probeFacts: what the panel knows about a server besides its report.
type probeFacts struct {
	v4Blocked, v6Blocked bool
	v4Kept               bool // the blocked IPv4 is still a name's last record
	dnsOff, moving       bool
	shedOff, shedHeld    bool
	shedUntil            time.Time
	hot                  time.Duration // at shedPct or more within the last hour
}

// probeBuild: the page's servers now.
func (a *App) probeBuild(now time.Time) *probeFrame {
	f := &probeFrame{At: now.UnixMilli(), Servers: []probeServer{}}
	s := a.store.Get()
	if s == nil || a.hub == nil {
		return f
	}
	p := a.probe
	showIP := s.Settings[setProbeShowIP] == "1"
	f.ShowIP = showIP
	hidden := probeHidden(s)
	shed := a.shed.view()
	slow := p.slowGet(a)
	key := latKey(probeLatList(s))
	dom := func(g int, region string) string {
		if !showIP {
			return ""
		}
		for _, d := range s.Domains {
			if s.groupID(d.Group) == g && d.Region == region {
				return d.Name
			}
		}
		return ""
	}
	addr := func(ip string) string {
		if ip == "" || showIP {
			return ip
		}
		return maskIP(ip)
	}

	var all []probeServer
	online := map[string]bool{}
	for _, r := range a.hub.online() {
		id := r.ServerID
		online[id] = true
		g, reg := a.hub.groupOf(id), a.hub.regionOf(id, r.Region)
		x := probeServer{Name: r.Name, Group: s.groupName(g), Region: strings.ToUpper(reg), RegionName: regionName(reg),
			Base: r.CapacityMbps, V4: addr(r.IPv4), V6: addr(r.IPv6), Dom: dom(g, reg),
			Rules: a.hub.rulesAt(place(g, reg)), Bad: r.ruleProblems(), Rx: r.RxBps, Tx: r.TxBps, Port: round1(r.EphemeralPct), sid: id, grp: g}
		if at := a.hub.heard(id); !at.IsZero() {
			x.Last = max(int(now.Sub(at).Seconds()), 0)
		}
		if l := r.Load; l != nil {
			x.CPU, x.Cores, x.MemU, x.MemT, x.Boot = l.CPUPct, l.Cores, l.MemUsed, l.MemTotal, l.Boot
		}
		if g4 := r.GFW; g4 != nil && r.IPv4 != "" && g4.IP == r.IPv4 {
			x.R4 = &probeReach{N: g4.CN, Of: g4.CNTotal, Blocked: g4.Blocked}
		}
		if g6 := r.GFW6; g6 != nil && r.IPv6 != "" && g6.IP == r.IPv6 {
			x.R6 = &probeReach{N: g6.CN, Of: g6.CNTotal, Blocked: g6.Blocked}
		}
		if ps := r.Probe; ps != nil {
			x.DiskU, x.DiskT, x.LoadAv, x.TCP, x.UDP = ps.DiskUsed, ps.DiskTotal, ps.LoadAvg, ps.TCP, ps.UDP
			x.Cum, x.Agent, x.Gost, x.Lat = [2]uint64{ps.RxBytes, ps.TxBytes}, ps.Version, ps.Gost, latMatrix(ps, key)
		}
		facts := probeFacts{v4Blocked: r.v4Blocked(), v4Kept: r.v4Blocked() && a.dns.keptBlocked(r.IPv4), v6Blocked: r.v6Blocked(), dnsOff: s.ServerDNSOff[id], moving: s.ServerMoves[id] != nil,
			shedOff: shed.off[id] != "", shedHeld: shed.held[id], shedUntil: shed.until[id], hot: a.shed.hotFor(id)}
		probeJudge(&x, facts)
		all = append(all, x)
		p.known[id] = &probeKnown{srv: x, ip4: r.IPv4, ip6: r.IPv6, region: reg, lastOn: now}
	}

	// Silent since before this panel started: from the server list.
	for _, sr := range a.hub.servers() {
		if online[sr.ID] || p.known[sr.ID] != nil || a.hub.isRemoved(sr.ID) {
			continue
		}
		g, reg := a.hub.groupOf(sr.ID), a.hub.regionOf(sr.ID, "")
		ip4, ip6 := a.hub.addrOf(sr.ID)
		p.known[sr.ID] = &probeKnown{srv: probeServer{Name: sr.Name, Region: strings.ToUpper(reg), RegionName: regionName(reg), sid: sr.ID, grp: g},
			ip4: ip4, ip6: ip6, region: reg, lastOn: sr.LastSeen}
	}
	// Silent now: offline, until an admin removes it.
	for id, k := range p.known {
		if online[id] {
			continue
		}
		if a.hub.isRemoved(id) {
			delete(p.known, id)
			continue
		}
		o := k.srv
		off := int(now.Sub(k.lastOn).Seconds())
		x := probeServer{Name: o.Name, Group: s.groupName(o.grp), Region: o.Region, RegionName: o.RegionName, Base: o.Base,
			V4: addr(k.ip4), V6: addr(k.ip6), Dom: dom(o.grp, k.region), State: "down", Entry: "down",
			Cores: o.Cores, MemT: o.MemT, OffSec: off, Last: off, sid: id, grp: o.grp}
		if off < 120 {
			x.Note = "离线：超过 40 秒没有上报"
		} else {
			x.Note = fmt.Sprintf("离线 %d 分钟：超过 40 秒没有上报", off/60)
		}
		all = append(all, x)
	}

	sort.SliceStable(all, func(i, j int) bool {
		x, y := all[i], all[j]
		if x.grp != y.grp || x.Region != y.Region || x.Name != y.Name {
			return serverBefore(x.grp, strings.ToLower(x.Region), x.Name, y.grp, strings.ToLower(y.Region), y.Name)
		}
		return x.sid < y.sid
	})
	used := map[string]int{}
	for _, x := range all {
		if hidden[x.grp] {
			continue
		}
		k := probeKey(x.Name)
		if used[k]++; used[k] > 1 {
			k += "-" + strconv.Itoa(used[k])
		}
		x.ID = k
		if slow != nil {
			x.Avg1h, x.Avg12h, x.Busy = slow.avg1h[x.sid], slow.avg12h[x.sid], slow.busiest[x.sid]
			x.Today, x.Week = slow.today[x.sid], slow.week[x.sid]
		}
		f.Servers = append(f.Servers, x)
	}
	if slow != nil {
		f.Sum = slow.sum(s, hidden, f.Servers)
	}
	return f
}

// probeFrameNow: the frame every viewer gets, built at most once a second.
func (a *App) probeFrameNow() (*probeFrame, []byte) {
	p := a.probe
	p.frMu.Lock()
	defer p.frMu.Unlock()
	now := time.Now()
	if p.frame != nil && now.Sub(p.frAt) < 900*time.Millisecond {
		return p.frame, p.frJSON
	}
	f := a.probeBuild(now)
	b, err := json.Marshal(f)
	if err != nil {
		b = []byte(`{"servers":[]}`)
	}
	p.frame, p.frJSON, p.frAt = f, b, now
	return f, b
}

// probeTrack keeps the list of known servers current while nobody watches,
// so a server that goes away is shown as offline to the next viewer.
func (a *App) probeTrack(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if probeOn(a.store.Get()) {
			a.probeFrameNow()
		}
	}
}

// ---------------- numbers from the database ----------------

// probeSlow: what changes slowly and is read from the database once a
// minute: the 24-hour bandwidth of every server and the traffic totals.
type probeSlow struct {
	at      time.Time
	t0      int64                         // start of the first chart column
	pts     map[string]map[int64][2]int64 // machine id → 5-minute window start → in, out bits per second
	avg1h   map[string]uint64
	avg12h  map[string]uint64
	busiest map[string]string
	today   map[string][2]uint64 // bytes through the network interface
	week    map[string][2]uint64
	uToday  map[int64]uint64 // user → bytes forwarded today (in and out)
	uMonth  map[int64]uint64
}

// slowGet: the latest numbers (nil before the first read); a refresh starts
// in the background when they are older than probeSlowTTL.
func (p *probeState) slowGet(a *App) *probeSlow {
	p.slowMu.Lock()
	defer p.slowMu.Unlock()
	if a.db != nil && !p.slowBusy && (p.slow == nil || time.Since(p.slow.at) > probeSlowTTL) {
		p.slowBusy = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			sl, err := a.probeSlowLoad(ctx, time.Now())
			p.slowMu.Lock()
			if err == nil {
				p.slow = sl
			} else if p.slow != nil {
				p.slow.at = time.Now().Add(-probeSlowTTL + 15*time.Second) // try again in a moment
			}
			p.slowBusy = false
			p.slowMu.Unlock()
		}()
	}
	return p.slow
}

func (a *App) probeSlowLoad(ctx context.Context, now time.Time) (*probeSlow, error) {
	sl := &probeSlow{at: now, pts: map[string]map[int64][2]int64{}, week: map[string][2]uint64{}, uToday: map[int64]uint64{}, uMonth: map[int64]uint64{}}
	rows, err := a.db.QueryContext(ctx, `SELECT server_id, ts, rx_bps, tx_bps FROM bw_history WHERE ts > UTC_TIMESTAMP() - INTERVAL 25 HOUR`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var at time.Time
		var rx, tx int64
		if rows.Scan(&id, &at, &rx, &tx) != nil {
			continue
		}
		ts := at.Unix()
		if sl.pts[id] == nil {
			sl.pts[id] = map[int64][2]int64{}
		}
		sl.pts[id][ts] = [2]int64{max(rx, 0), max(tx, 0)}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sl.derive(now)

	rows, err = a.db.QueryContext(ctx, `SELECT server_id, CAST(COALESCE(SUM(rx_bps),0) AS SIGNED), CAST(COALESCE(SUM(tx_bps),0) AS SIGNED) FROM bw_history
		WHERE ts > UTC_TIMESTAMP() - INTERVAL 7 DAY GROUP BY server_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var rx, tx int64
		if rows.Scan(&id, &rx, &tx) == nil {
			sl.week[id] = [2]uint64{uint64(max(rx, 0)) * 300 / 8, uint64(max(tx, 0)) * 300 / 8}
		}
	}
	rows.Close()

	day := time.Date(now.In(hkZone).Year(), now.In(hkZone).Month(), now.In(hkZone).Day(), 0, 0, 0, 0, hkZone)
	for _, q := range []struct {
		into  map[int64]uint64
		query string
		arg   any
	}{
		{sl.uToday, `SELECT user_id, CAST(COALESCE(SUM(in_bytes+out_bytes),0) AS UNSIGNED) FROM traffic_hourly WHERE hour >= ? GROUP BY user_id`, day.UTC()},
		{sl.uMonth, `SELECT user_id, CAST(COALESCE(SUM(in_bytes+out_bytes),0) AS UNSIGNED) FROM traffic WHERE month = ? GROUP BY user_id`, monthKey(now)},
	} {
		rows, err := a.db.QueryContext(ctx, q.query, q.arg)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var uid int64
			var n uint64
			if rows.Scan(&uid, &n) == nil {
				q.into[uid] = n
			}
		}
		rows.Close()
	}
	return sl, nil
}

// derive works out, from the 5-minute points, each server's averages, its
// busiest hour and today's bytes.
func (sl *probeSlow) derive(now time.Time) {
	sl.avg1h, sl.avg12h, sl.busiest, sl.today = map[string]uint64{}, map[string]uint64{}, map[string]string{}, map[string][2]uint64{}
	end := now.Unix()/probeColSecs*probeColSecs + probeColSecs
	sl.t0 = end - probeCols*probeColSecs
	local := now.In(hkZone)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, hkZone).Unix()
	for id, pts := range sl.pts {
		var s1, n1, s12, n12 int64
		hours := map[int64][2]int64{} // hour start → sum, count
		var today [2]uint64
		for ts, v := range pts {
			m := max(v[0], v[1])
			age := now.Unix() - ts
			if age >= 0 && age < 3600+300 {
				s1, n1 = s1+m, n1+1
			}
			if age >= 0 && age < 12*3600+300 {
				s12, n12 = s12+m, n12+1
				h := hours[ts/3600*3600]
				hours[ts/3600*3600] = [2]int64{h[0] + m, h[1] + 1}
			}
			if ts >= day {
				today[0] += uint64(v[0]) * 300 / 8
				today[1] += uint64(v[1]) * 300 / 8
			}
		}
		if n1 > 0 {
			sl.avg1h[id] = uint64(s1 / n1)
		}
		if n12 > 0 {
			sl.avg12h[id] = uint64(s12 / n12)
		}
		sl.today[id] = today
		best, bestAt := int64(0), int64(-1)
		for at, h := range hours {
			if avg := h[0] / h[1]; avg > best || (avg == best && bestAt >= 0 && at > bestAt) {
				best, bestAt = avg, at
			}
		}
		if bestAt >= 0 && best > 0 {
			t := time.Unix(bestAt, 0).In(hkZone)
			sl.busiest[id] = t.Format("15:04") + "–" + t.Add(time.Hour).Format("15:04")
		}
	}
}

// sum: the totals for the servers and groups on the page.
func (sl *probeSlow) sum(s *Snapshot, hidden map[int]bool, shown []probeServer) probeSum {
	var out probeSum
	for uid, n := range sl.uToday {
		if !hidden[s.userGroup(uid)] {
			out.Today += n
		}
	}
	for uid, n := range sl.uMonth {
		if !hidden[s.userGroup(uid)] {
			out.Month += n
		}
	}
	at := map[int64][2]int64{}
	for _, x := range shown {
		for ts, v := range sl.pts[x.sid] {
			if ts >= sl.t0 {
				t := at[ts]
				at[ts] = [2]int64{t[0] + v[0], t[1] + v[1]}
			}
		}
	}
	for ts, v := range at {
		if m := uint64(max(v[0], v[1])); m > out.Peak || (m == out.Peak && ts > out.PeakAt) {
			out.Peak, out.PeakAt = m, ts
		}
	}
	return out
}

// hist: the chart of every shown server and of all of them together
// ("ALL"): the highest 5-minute average in each 15-minute column.
func (sl *probeSlow) hist(shown []probeServer) probeHist {
	h := probeHist{T0: sl.t0, Step: probeColSecs, Series: map[string]probeSeries{}}
	col := func(ts int64) int {
		if ts < sl.t0 {
			return -1
		}
		c := int((ts - sl.t0) / probeColSecs)
		if c >= probeCols {
			return -1
		}
		return c
	}
	series := func(pts map[int64][2]int64) probeSeries {
		out := probeSeries{Rx: make([]int64, probeCols), Tx: make([]int64, probeCols)}
		for ts, v := range pts {
			if c := col(ts); c >= 0 {
				out.Rx[c], out.Tx[c] = max(out.Rx[c], v[0]), max(out.Tx[c], v[1])
			}
		}
		return out
	}
	all := map[int64][2]int64{}
	for _, x := range shown {
		h.Series[x.ID] = series(sl.pts[x.sid])
		for ts, v := range sl.pts[x.sid] {
			t := all[ts]
			all[ts] = [2]int64{t[0] + v[0], t[1] + v[1]}
		}
	}
	h.Series["ALL"] = series(all)
	return h
}

// ---------------- HTTP ----------------

// handleProbeData: GET /api/probe/data, everything the page needs to draw
// itself: the frame, the last minute of each server for the small curves
// and the 24-hour charts. The page asks again every few minutes; in
// between it follows /api/probe/stream.
func (a *App) handleProbeData(w http.ResponseWriter, r *http.Request) {
	f, _ := a.probeFrameNow()
	type spark struct {
		Rx []uint64 `json:"rx"`
		Tx []uint64 `json:"tx"`
	}
	out := struct {
		*probeFrame
		Spark map[string]spark `json:"spark"`
		Hist  *probeHist       `json:"hist"`
	}{probeFrame: f, Spark: map[string]spark{}}
	for _, x := range f.Servers {
		if rx, tx := a.probe.sparkOf(x.sid); len(rx) > 0 && x.State != "down" {
			out.Spark[x.ID] = spark{rx, tx}
		}
	}
	if sl := a.probe.slowGet(a); sl != nil {
		h := sl.hist(f.Servers)
		out.Hist = &h
	}
	writeJSON(w, 200, out)
}

func (p *probeState) streamTake(ip string) bool {
	p.stMu.Lock()
	defer p.stMu.Unlock()
	if p.stAll >= probeStreams || p.stIP[ip] >= probeStreamIP {
		return false
	}
	p.stIP[ip]++
	p.stAll++
	return true
}

func (p *probeState) streamGive(ip string) {
	p.stMu.Lock()
	defer p.stMu.Unlock()
	if p.stIP[ip]--; p.stIP[ip] <= 0 {
		delete(p.stIP, ip)
	}
	p.stAll--
}

// handleProbeStream: GET /api/probe/stream, the frame every second as
// Server-Sent Events. It ends when the password or the settings no longer
// let this browser in; the page then asks /api/probe/state what to show.
func (a *App) handleProbeStream(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !a.probe.streamTake(ip) {
		writeJSON(w, 429, map[string]any{"error": "打开的探针页太多了，请关掉一些再试"})
		return
	}
	defer a.probe.streamGive(ip)
	rc := http.NewResponseController(w)
	hd := w.Header()
	hd.Set("Content-Type", "text/event-stream; charset=utf-8")
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Accel-Buffering", "no") // nginx-style reverse proxies: pass each frame on at once
	w.WriteHeader(http.StatusOK)
	ctx := r.Context()
	write := func(s string) error {
		rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.WriteString(w, s); err != nil {
			return err
		}
		return rc.Flush()
	}
	if write("retry: 3000\n\n") != nil {
		return
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	end := time.After(probeStreamTO)
	for n := 0; ; n++ {
		if n%5 == 4 && !a.probeAuthed(r) {
			write("event: bye\ndata: {}\n\n")
			return
		}
		_, b := a.probeFrameNow()
		if write("data: "+string(b)+"\n\n") != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-end:
			return
		case <-t.C:
		}
	}
}

// ---------------- administrators ----------------

// handleAdminProbe: GET /api/admin/probe.
func (a *App) handleAdminProbe(w http.ResponseWriter, r *http.Request, u *authUser) {
	writeJSON(w, 200, a.probeAdminView())
}

func (a *App) probeAdminView() map[string]any {
	s := a.store.Get()
	st := s.Settings
	hidden := probeHidden(s)
	type grp struct {
		ID      int    `json:"id"`
		Name    string `json:"name"`
		Servers int    `json:"servers"`
		Shown   bool   `json:"shown"`
	}
	groups := []grp{}
	for _, id := range s.groupIDs() {
		groups = append(groups, grp{ID: id, Name: s.groupName(id), Servers: len(a.hub.groupServers(id)), Shown: !hidden[id]})
	}
	passAt, _ := strconv.ParseInt(st[setProbePassAt], 10, 64)
	return map[string]any{
		"enabled":  st[setProbeOn] == "1",
		"pass_set": st[setProbePass] != "",
		"pass_at":  passAt,
		"active":   probeOn(s),
		"url":      "https://" + a.cfg.Domain + "/probe",
		"show_ip":  st[setProbeShowIP] == "1",
		"groups":   groups,
	}
}

// handleAdminProbeSave: PUT /api/admin/probe. Absent fields keep their
// value. A new password makes every device enter it again.
func (a *App) handleAdminProbeSave(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Enabled  *bool   `json:"enabled"`
		Password *string `json:"password"`
		ShowIP   *bool   `json:"show_ip"`
		Hide     *[]int  `json:"hide_groups"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	s := a.store.Get()
	vals := map[string]string{}
	onoff := func(b bool) string {
		if b {
			return "1"
		}
		return ""
	}
	if req.Password != nil {
		if err := validPassword(*req.Password); err != nil {
			writeErr(w, err)
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(*req.Password), 11)
		if err != nil {
			writeErr(w, err)
			return
		}
		vals[setProbePass], vals[setProbePassAt] = string(hash), strconv.FormatInt(time.Now().Unix(), 10)
		vals[setProbeEpoch] = nextEpoch(s)
		defer a.probe.gate.reset()
	}
	if req.Enabled != nil {
		if *req.Enabled && s.Settings[setProbePass] == "" && req.Password == nil {
			writeErr(w, userErr(400, "先设置访问密码，才能开启探针"))
			return
		}
		vals[setProbeOn] = onoff(*req.Enabled)
	}
	if req.ShowIP != nil {
		vals[setProbeShowIP] = onoff(*req.ShowIP)
	}
	if req.Hide != nil {
		ids := []string{}
		seen := map[int]bool{}
		for _, id := range *req.Hide {
			if id == defaultGroup || s.Groups[id] != nil {
				if !seen[id] {
					seen[id] = true
					ids = append(ids, strconv.Itoa(id))
				}
			}
		}
		vals[setProbeHide] = strings.Join(ids, ",")
	}
	if len(vals) == 0 {
		writeJSON(w, 200, a.probeAdminView())
		return
	}
	if err := a.saveSettings(r.Context(), vals); err != nil {
		writeErr(w, err)
		return
	}
	a.hub.kick() // the agents start or stop measuring latency
	log.Printf("probe: settings changed by %s (on=%v)", u.Email, probeOn(a.store.Get()))
	writeJSON(w, 200, a.probeAdminView())
}

func nextEpoch(s *Snapshot) string {
	n, _ := strconv.ParseUint(probeEpoch(s), 10, 63)
	return strconv.FormatUint(n+1, 10)
}

// handleAdminProbeRevoke: POST /api/admin/probe/revoke: every device
// enters the password again (the password stays).
func (a *App) handleAdminProbeRevoke(w http.ResponseWriter, r *http.Request, u *authUser) {
	if err := a.saveSettings(r.Context(), map[string]string{setProbeEpoch: nextEpoch(a.store.Get())}); err != nil {
		writeErr(w, err)
		return
	}
	log.Printf("probe: %s made every device enter the password again", u.Email)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) saveSettings(ctx context.Context, vals map[string]string) error {
	return a.writeTx(ctx, func(tx *sql.Tx) error {
		for k, v := range vals {
			if _, err := tx.ExecContext(ctx, `INSERT INTO settings (k, v) VALUES (?,?) ON DUPLICATE KEY UPDATE v=VALUES(v)`, k, v); err != nil {
				return err
			}
		}
		return nil
	})
}
