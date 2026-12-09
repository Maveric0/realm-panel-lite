package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func probeTestApp(t *testing.T, password string, settings map[string]string) *App {
	t.Helper()
	a := &App{cfg: &Config{Domain: "panel.example.com", DefaultRegion: "hk"}, limits: newRateLimiter(), probe: newProbeState()}
	a.store = newStore(a)
	a.hub = newHub(a)
	st := map[string]string{setProbeOn: "1"}
	if password != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		st[setProbePass] = string(h)
	}
	for k, v := range settings {
		st[k] = v
	}
	a.store.set(&Snapshot{Settings: st, Groups: map[int]*Group{1: {ID: 1, Name: "默认组"}, 2: {ID: 2, Name: "专属组"}}, ServerGroups: map[string]int{"m-jp": 2}})
	return a
}

func TestProbeToken(t *testing.T) {
	a := probeTestApp(t, "correct horse", nil)
	s := a.store.Get()
	now := time.Now()
	tok := a.probeToken(s, now.Add(time.Hour))
	if !a.probeTokenOK(s, tok, now) {
		t.Fatal("fresh token refused")
	}
	if a.probeTokenOK(s, tok, now.Add(2*time.Hour)) {
		t.Fatal("expired token accepted")
	}
	// A longer life cannot be claimed by editing the token.
	parts := strings.Split(tok, ".")
	forged := "9999999999." + parts[1] + "." + parts[2]
	if a.probeTokenOK(s, forged, now) {
		t.Fatal("token with a changed expiry accepted")
	}
	for _, bad := range []string{"", "x", "1.2", "a.b.c", tok + "0", strings.Repeat("9", 300)} {
		if a.probeTokenOK(s, bad, now) {
			t.Fatalf("%q accepted", bad)
		}
	}
	// "Everybody enters the password again": the epoch went up.
	s2 := &Snapshot{Settings: map[string]string{setProbeOn: "1", setProbePass: s.Settings[setProbePass], setProbeEpoch: "1"}}
	if a.probeTokenOK(s2, tok, now) {
		t.Fatal("token of an old epoch accepted")
	}
	// A new password, even if the epoch were the same.
	s3 := &Snapshot{Settings: map[string]string{setProbeOn: "1", setProbePass: "$2a$04$other"}}
	if a.probeTokenOK(s3, tok, now) {
		t.Fatal("token for the old password accepted")
	}
}

func TestProbeGate(t *testing.T) {
	var g probeGate
	now := time.Now()
	for i := 1; i < probeMaxFails; i++ {
		left, lock := g.fail("1.2.3.4", now)
		if left != probeMaxFails-i || lock != 0 {
			t.Fatalf("try %d: left %d lock %v", i, left, lock)
		}
	}
	if g.locked("1.2.3.4", now) != 0 {
		t.Fatal("paused before the fifth wrong password")
	}
	if left, lock := g.fail("1.2.3.4", now); left != 0 || lock != probeLockFor {
		t.Fatalf("fifth: left %d lock %v", left, lock)
	}
	if d := g.locked("1.2.3.4", now.Add(time.Minute)); d != probeLockFor-time.Minute {
		t.Fatalf("locked for %v", d)
	}
	if g.locked("5.6.7.8", now) != 0 {
		t.Fatal("another address is paused too")
	}
	if g.locked("1.2.3.4", now.Add(probeLockFor+time.Second)) != 0 {
		t.Fatal("still paused after the pause")
	}
	// After the pause the count starts again.
	if left, _ := g.fail("1.2.3.4", now.Add(probeLockFor+time.Second)); left != probeMaxFails-1 {
		t.Fatalf("after the pause: left %d", left)
	}
	// Old failures do not count: four, a long wait, then one more.
	var g2 probeGate
	for i := 0; i < 4; i++ {
		g2.fail("9.9.9.9", now)
	}
	if left, lock := g2.fail("9.9.9.9", now.Add(probeLockFor+time.Second)); left != probeMaxFails-1 || lock != 0 {
		t.Fatalf("stale failures counted: left %d lock %v", left, lock)
	}
	// The right password forgets the failures.
	g2.ok("9.9.9.9")
	if left, _ := g2.fail("9.9.9.9", now.Add(probeLockFor+2*time.Second)); left != probeMaxFails-1 {
		t.Fatalf("after ok: left %d", left)
	}
}

func TestMaskIPAndKey(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.34":        "203.0.•••.•••",
		"2001:db8:12:3400::1": "2001:db8:••••:••••",
		"":                    "",
		"not an ip":           "",
	} {
		if got := maskIP(in); got != want {
			t.Errorf("maskIP(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"HK-01":                   "HK-01",
		"node-1.lan":              "node-1.lan",
		`a"><img src=x onerror=1`: "a---img-src-x-onerror-1",
		"香港 1":                    "---1",
		"":                        "server",
	} {
		if got := probeKey(in); got != want {
			t.Errorf("probeKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProbeJudge(t *testing.T) {
	until := time.Date(2026, 12, 9, 6, 20, 0, 0, time.UTC) // 14:20 in Hong Kong
	cases := []struct {
		name            string
		x               probeServer
		in              probeFacts
		st, entry, note string
	}{
		{"quiet", probeServer{Base: 2500, Rx: 400e6, Tx: 390e6, Port: 7, CPU: 20}, probeFacts{}, "ok", "in", ""},
		{"hot now", probeServer{Base: 2500, Rx: 1940e6, Tx: 1910e6}, probeFacts{}, "busy", "in", "繁忙：当前负载 78%"},
		{"shed", probeServer{Base: 2500, Rx: 1940e6}, probeFacts{shedOff: true, shedUntil: until, hot: 22 * time.Minute}, "busy", "load", "繁忙：过去 1 小时有 22 分钟负载 ≥75%，已从入口域名摘下，14:20 恢复"},
		{"held", probeServer{Base: 2500, Rx: 1940e6}, probeFacts{shedHeld: true, hot: 16 * time.Minute}, "busy", "keep", "繁忙：过去 1 小时有 16 分钟负载 ≥75%；它是这个地区最后一台，仍留在入口域名里"},
		{"v4 blocked", probeServer{Base: 2500, V6: "2001:db8::1", R4: &probeReach{N: 1, Of: 8, Blocked: true}}, probeFacts{v4Blocked: true}, "fail", "gfw", "IPv4 被墙：大陆 1/8 可达，已从入口域名摘下；IPv6 正常"},
		{"v4 blocked, last record", probeServer{Base: 2500, R4: &probeReach{N: 0, Of: 8, Blocked: true}}, probeFacts{v4Blocked: true, v4Kept: true}, "fail", "gfwkeep", "IPv4 被墙：大陆 0/8 可达，它是入口域名里最后一个 IPv4，暂时保留"},
		{"both blocked", probeServer{Base: 2500}, probeFacts{v4Blocked: true, v6Blocked: true}, "fail", "gfw", "IPv4 和 IPv6 都被墙，已从入口域名摘下"},
		{"both blocked, v4 last record", probeServer{Base: 2500}, probeFacts{v4Blocked: true, v6Blocked: true, v4Kept: true}, "fail", "gfwkeep", "IPv4 和 IPv6 都被墙；IPv6 已从入口域名摘下，IPv4 是入口域名里最后一个，暂时保留"},
		{"v6 blocked", probeServer{Base: 2500, R6: &probeReach{N: 0, Of: 8, Blocked: true}}, probeFacts{v6Blocked: true}, "fail", "gfw6", "IPv6 被墙：大陆 0/8 可达，IPv6 已从入口域名摘下；IPv4 正常"},
		{"ports", probeServer{Base: 2500, Port: 83}, probeFacts{}, "warn", "in", "临时端口已用 83%，超过 80% 提醒线"},
		{"cpu", probeServer{Base: 2500, CPU: 93.4}, probeFacts{}, "warn", "in", "CPU 93%，超过 90% 提醒线"},
		{"dns off by an admin", probeServer{Base: 2500}, probeFacts{dnsOff: true}, "ok", "off", ""},
		{"moving", probeServer{Base: 2500}, probeFacts{moving: true}, "ok", "move", ""},
		{"no baseline", probeServer{Rx: 9e9}, probeFacts{}, "ok", "in", ""},
	}
	for _, c := range cases {
		x := c.x
		probeJudge(&x, c.in)
		if x.State != c.st || x.Entry != c.entry || x.Note != c.note {
			t.Errorf("%s: state %q entry %q note %q; want %q %q %q", c.name, x.State, x.Entry, x.Note, c.st, c.entry, c.note)
		}
	}
	x := probeServer{Base: 2500}
	probeJudge(&x, probeFacts{shedOff: true, shedUntil: until})
	if x.EntryUntil != until.Unix() {
		t.Errorf("entry until %d", x.EntryUntil)
	}
}

func TestLatMatrix(t *testing.T) {
	key := latKey(probeLatTargets)
	if len(probeLatTargets) != 9 || key == "" {
		t.Fatalf("targets %d key %q", len(probeLatTargets), key)
	}
	m := latMatrix(&probeStats{LatKey: key, Lat: []int{41, 30, 9, 44, 33, 12, 39, 28, -1}}, key)
	if len(m) != 3 || len(m[0]) != 3 || *m[0][0] != 41 || *m[0][2] != 9 || *m[1][1] != 33 || *m[2][1] != 28 || m[2][2] != nil {
		b, _ := json.Marshal(m)
		t.Fatalf("matrix %s", b)
	}
	if b, _ := json.Marshal(m); string(b) != "[[41,30,9],[44,33,12],[39,28,null]]" {
		t.Fatalf("json %s", b)
	}
	// A round for another target list, a short one, none: no matrix.
	for _, p := range []*probeStats{nil, {}, {LatKey: "deadbeef", Lat: make([]int, 9)}, {LatKey: key, Lat: []int{1, 2, 3}}} {
		if latMatrix(p, key) != nil {
			t.Fatalf("matrix from %+v", p)
		}
	}
	if latMatrix(&probeStats{LatKey: key, Lat: make([]int, 9)}, "") != nil {
		t.Fatal("matrix while the page is off")
	}
	if latKey(nil) != "" || latKey([]string{"a:1"}) == latKey([]string{"b:1"}) {
		t.Fatal("latKey")
	}
}

func TestProbeSlow(t *testing.T) {
	// 13:58:07 in Hong Kong.
	now := time.Date(2026, 12, 9, 5, 58, 7, 0, time.UTC)
	w := func(minsAgo int) int64 {
		return now.Add(-time.Duration(minsAgo) * time.Minute).Truncate(5 * time.Minute).Unix()
	}
	sl := &probeSlow{pts: map[string]map[int64][2]int64{
		"a": {w(5): {800e6, 400e6}, w(10): {600e6, 900e6}, w(130): {2000e6, 100e6}, w(135): {1000e6, 100e6}, w(16 * 60): {5000e6, 5000e6}},
		"b": {w(5): {100e6, 100e6}, w(130): {300e6, 200e6}},
	}}
	sl.derive(now)
	if sl.avg1h["a"] != 850e6 { // (800 + 900) / 2
		t.Errorf("avg1h %d", sl.avg1h["a"])
	}
	if sl.avg12h["a"] != (800e6+900e6+2000e6+1000e6)/4 {
		t.Errorf("avg12h %d", sl.avg12h["a"])
	}
	// The busiest hour of the last 12: 130 and 135 minutes ago is 11:45 and
	// 11:40 Hong Kong time, the hour from 11:00.
	if sl.busiest["a"] != "11:00–12:00" {
		t.Errorf("busiest %q", sl.busiest["a"])
	}
	// Today (Hong Kong): everything but the point 16 hours ago, 300 seconds each.
	wantRx := uint64(800e6+600e6+2000e6+1000e6) * 300 / 8
	if sl.today["a"][0] != wantRx {
		t.Errorf("today rx %d want %d", sl.today["a"][0], wantRx)
	}
	if sl.t0%probeColSecs != 0 || sl.t0+probeCols*probeColSecs <= now.Unix() || sl.t0+probeCols*probeColSecs > now.Unix()+probeColSecs {
		t.Errorf("t0 %d for now %d", sl.t0, now.Unix())
	}

	shown := []probeServer{{ID: "A", sid: "a"}, {ID: "B", sid: "b"}}
	h := sl.hist(shown)
	if len(h.Series) != 3 || len(h.Series["A"].Rx) != probeCols || h.T0 != sl.t0 || h.Step != probeColSecs {
		t.Fatalf("hist %d series", len(h.Series))
	}
	col := func(ts int64) int { return int((ts - sl.t0) / probeColSecs) }
	c := col(w(5))
	// 5 and 10 minutes ago may share a column: the column keeps the highest.
	if col(w(10)) == c {
		if h.Series["A"].Rx[c] != 800e6 || h.Series["A"].Tx[c] != 900e6 {
			t.Errorf("column max: rx %d tx %d", h.Series["A"].Rx[c], h.Series["A"].Tx[c])
		}
	}
	if got := h.Series["ALL"].Rx[col(w(130))]; got != 2300e6 { // a and b at the same time, added up
		t.Errorf("all rx %d", got)
	}
	for _, v := range h.Series["A"].Rx { // the point 16 hours ago is in the chart, the one before the chart is not
		if v == 5000e6 {
			goto found
		}
	}
	t.Error("point 16 hours ago missing from the chart")
found:
	s := &Snapshot{Users: map[int64]*User{7: {ID: 7, Group: 2}}, Groups: map[int]*Group{1: {ID: 1}, 2: {ID: 2}}}
	sl.uToday, sl.uMonth = map[int64]uint64{1: 100, 7: 50}, map[int64]uint64{1: 1000, 7: 500}
	sum := sl.sum(s, map[int]bool{}, shown)
	if sum.Today != 150 || sum.Month != 1500 || sum.Peak != 10000e6/2 || sum.PeakAt != w(16*60) {
		t.Errorf("sum %+v", sum)
	}
	// Group 2 hidden: its users' traffic and its servers are left out.
	sum = sl.sum(s, map[int]bool{2: true}, shown[:1])
	if sum.Today != 100 || sum.Month != 1000 {
		t.Errorf("sum without group 2 %+v", sum)
	}
}

func TestProbeAgentParsers(t *testing.T) {
	if la := parseLoadAvg(strings.NewReader("0.42 0.38 0.31 1/123 4567\n")); la != [3]float64{0.42, 0.38, 0.31} {
		t.Errorf("loadavg %v", la)
	}
	if la := parseLoadAvg(strings.NewReader("")); la != [3]float64{} {
		t.Errorf("empty loadavg %v", la)
	}
	tcp, udp := parseSockstat(strings.NewReader("sockets: used 310\nTCP: inuse 27 orphan 0 tw 3 alloc 31 mem 2\nUDP: inuse 5 mem 1\nUDPLITE: inuse 0\nRAW: inuse 0\nFRAG: inuse 0 memory 0\n"))
	if tcp != 27 || udp != 5 {
		t.Errorf("sockstat %d %d", tcp, udp)
	}
	tcp, udp = parseSockstat(strings.NewReader("TCP6: inuse 4\nUDP6: inuse 2\nUDPLITE6: inuse 0\nRAW6: inuse 1\nFRAG6: inuse 0 memory 0\n"))
	if tcp != 4 || udp != 2 {
		t.Errorf("sockstat6 %d %d", tcp, udp)
	}
	for in, want := range map[string]string{
		"gost 3.3.3 (go1.23.4 linux/amd64)\n":   "3.3.3",
		"gost v3.0.0-rc10 (go1.22 linux/amd64)": "3.0.0-rc10",
		"something else":                        "",
		"gost":                                  "",
	} {
		if got := parseGostVersion(in); got != want {
			t.Errorf("gost version of %q = %q, want %q", in, got, want)
		}
	}
	if used, total := diskUsage("/"); total == 0 || used > total {
		t.Errorf("disk %d of %d", used, total)
	}
}

func probeDo(a *App, method, path, body, ip string, cookie *http.Cookie) *httptest.ResponseRecorder {
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	} else {
		rd = strings.NewReader("")
	}
	r := httptest.NewRequest(method, path, rd)
	r.RemoteAddr = ip + ":40000"
	r.Header.Set("X-Requested-With", "realm-panel")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	a.routes().ServeHTTP(w, r)
	return w
}

func probeCookieOf(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == probeCookie {
			return c
		}
	}
	return nil
}

func TestProbeLoginFlow(t *testing.T) {
	a := probeTestApp(t, "correct horse", nil)
	body := func(w *httptest.ResponseRecorder) map[string]any {
		m := map[string]any{}
		json.Unmarshal(w.Body.Bytes(), &m)
		return m
	}
	// Nothing without the password.
	if w := probeDo(a, "GET", "/api/probe/data", "", "198.51.100.1", nil); w.Code != 401 {
		t.Fatalf("data without a cookie: %d", w.Code)
	}
	if w := probeDo(a, "GET", "/api/probe/stream", "", "198.51.100.1", nil); w.Code != 401 {
		t.Fatalf("stream without a cookie: %d", w.Code)
	}
	if m := body(probeDo(a, "GET", "/api/probe/state", "", "198.51.100.1", nil)); m["enabled"] != true || m["authed"] != false {
		t.Fatalf("state %v", m)
	}
	// Wrong passwords: 4 left, 3, 2, 1, then paused.
	for i := 1; i < probeMaxFails; i++ {
		w := probeDo(a, "POST", "/api/probe/login", `{"password":"nope"}`, "198.51.100.1", nil)
		if m := body(w); w.Code != 401 || m["left"] != float64(probeMaxFails-i) || probeCookieOf(w) != nil {
			t.Fatalf("wrong password %d: %d %v", i, w.Code, m)
		}
	}
	w := probeDo(a, "POST", "/api/probe/login", `{"password":"nope"}`, "198.51.100.1", nil)
	if m := body(w); w.Code != 429 || m["retry_after"] != float64(300) {
		t.Fatalf("fifth wrong password: %d %v", w.Code, m)
	}
	// Paused: even the right password is refused, and the page is told how long.
	if w := probeDo(a, "POST", "/api/probe/login", `{"password":"correct horse"}`, "198.51.100.1", nil); w.Code != 429 || probeCookieOf(w) != nil {
		t.Fatalf("right password while paused: %d", w.Code)
	}
	if m := body(probeDo(a, "GET", "/api/probe/state", "", "198.51.100.1", nil)); m["retry_after"] == nil {
		t.Fatalf("state while paused %v", m)
	}
	// Another address is not paused. Without "remember" the cookie ends with the browser.
	w = probeDo(a, "POST", "/api/probe/login", `{"password":"correct horse"}`, "198.51.100.2", nil)
	c := probeCookieOf(w)
	if w.Code != 200 || c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || !c.Expires.IsZero() {
		t.Fatalf("login: %d cookie %+v", w.Code, c)
	}
	w = probeDo(a, "POST", "/api/probe/login", `{"password":"correct horse","remember":true}`, "198.51.100.2", nil)
	if c2 := probeCookieOf(w); c2 == nil || time.Until(c2.Expires) < 29*24*time.Hour || time.Until(c2.Expires) > 31*24*time.Hour {
		t.Fatalf("remembered login: cookie %+v", c2)
	}
	if m := body(probeDo(a, "GET", "/api/probe/state", "", "198.51.100.2", c)); m["authed"] != true {
		t.Fatalf("state with the cookie %v", m)
	}
	if w := probeDo(a, "GET", "/api/probe/data", "", "198.51.100.2", c); w.Code != 200 {
		t.Fatalf("data with the cookie: %d %s", w.Code, w.Body)
	}
	// Writes need the panel's own script.
	r := httptest.NewRequest("POST", "/api/probe/login", strings.NewReader(`{"password":"correct horse"}`))
	wr := httptest.NewRecorder()
	a.routes().ServeHTTP(wr, r)
	if wr.Code != 403 {
		t.Fatalf("login without X-Requested-With: %d", wr.Code)
	}
	// "Everybody enters the password again".
	s := a.store.Get()
	st := map[string]string{}
	for k, v := range s.Settings {
		st[k] = v
	}
	st[setProbeEpoch] = "1"
	a.store.set(&Snapshot{Settings: st})
	if w := probeDo(a, "GET", "/api/probe/data", "", "198.51.100.2", c); w.Code != 401 {
		t.Fatalf("data after the epoch went up: %d", w.Code)
	}
	// Switched off: nobody gets in, and no password is tried.
	st2 := map[string]string{}
	for k, v := range st {
		st2[k] = v
	}
	st2[setProbeOn] = ""
	a.store.set(&Snapshot{Settings: st2})
	if m := body(probeDo(a, "GET", "/api/probe/state", "", "198.51.100.3", nil)); m["enabled"] != false || m["authed"] != false {
		t.Fatalf("state while off %v", m)
	}
	if w := probeDo(a, "POST", "/api/probe/login", `{"password":"correct horse"}`, "198.51.100.3", nil); w.Code != 403 {
		t.Fatalf("login while off: %d", w.Code)
	}
	// On, but no password yet: still off.
	b := probeTestApp(t, "", nil)
	if m := body(probeDo(b, "GET", "/api/probe/state", "", "198.51.100.3", nil)); m["enabled"] != false {
		t.Fatalf("state without a password %v", m)
	}
	if probeLatList(b.store.Get()) != nil || len(probeLatList(probeTestApp(t, "x", nil).store.Get())) != 9 {
		t.Fatal("latency targets follow the switch")
	}
}

func TestProbeFrame(t *testing.T) {
	a := probeTestApp(t, "correct horse", nil)
	now := time.Now()
	key := latKey(probeLatTargets)
	a.hub.live["m-hk"] = &agentLive{at: now, rep: agentReport{ServerID: "m-hk", Name: "HK-01", IPv4: "203.0.113.34", IPv6: "2001:db8:12:3400::1", CapacityMbps: 2500,
		RxBps: 412e6, TxBps: 398e6, EphemeralPct: 7.04, Region: "hk", Problems: map[int64]string{5: "x"},
		Load:  &sysLoad{CPUPct: 23.4, Cores: 2, MemUsed: 600 << 20, MemTotal: 1900 << 20, Boot: now.Add(-time.Hour).Unix()},
		GFW:   &gfwStatus{IP: "203.0.113.34", CN: 8, CNTotal: 8},
		Probe: &probeStats{Version: Version, Gost: "3.3.3", DiskUsed: 6 << 30, DiskTotal: 40 << 30, LoadAvg: [3]float64{0.4, 0.3, 0.2}, TCP: 1284, UDP: 316, RxBytes: 1, TxBytes: 2, LatKey: key, Lat: []int{41, 30, 9, 44, 33, 12, 39, 28, 8}}}}
	a.hub.live["m-jp"] = &agentLive{at: now, rep: agentReport{ServerID: "m-jp", Name: "JP-01", IPv4: "198.51.100.2", CapacityMbps: 2500, RxBps: 2400e6, TxBps: 100e6, Region: "jp",
		GFW: &gfwStatus{IP: "198.51.100.2", CN: 1, CNTotal: 8, Blocked: true}}}
	a.hub.live["m-old"] = &agentLive{at: now.Add(-time.Minute), rep: agentReport{ServerID: "m-old", Name: "HK-09", IPv4: "203.0.113.9", CapacityMbps: 2500}}
	a.store.Get().Domains = []*Domain{{ID: 1, Name: "hk.example.com", Region: "hk", Group: 1}}

	f := a.probeBuild(now)
	if len(f.Servers) != 2 || f.ShowIP {
		b, _ := json.Marshal(f)
		t.Fatalf("frame %s", b)
	}
	hk, jp := f.Servers[0], f.Servers[1]
	if hk.ID != "HK-01" || hk.Group != "默认组" || hk.Region != "HK" || hk.RegionName != "香港" || hk.State != "ok" || hk.Entry != "in" ||
		hk.V4 != "203.0.•••.•••" || hk.V6 != "2001:db8:••••:••••" || hk.Dom != "" || hk.Bad != 1 || hk.Port != 7 ||
		hk.R4 == nil || hk.R4.N != 8 || hk.R6 != nil || hk.TCP != 1284 || hk.Agent != Version || hk.Lat == nil || *hk.Lat[2][2] != 8 || hk.Last != 0 {
		b, _ := json.Marshal(hk)
		t.Errorf("hk %s", b)
	}
	if jp.ID != "JP-01" || jp.Group != "专属组" || jp.Region != "JP" || jp.State != "fail" || jp.Entry != "gfw" || jp.Lat != nil || !strings.Contains(jp.Note, "大陆 1/8 可达") {
		b, _ := json.Marshal(jp)
		t.Errorf("jp %s", b)
	}
	// Nothing of a machine id or a full address leaves the panel.
	raw, _ := json.Marshal(f)
	for _, secret := range []string{"m-hk", "m-jp", "12.34", "3400", "198.51.100.2", "hk.example.com"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("frame contains %q: %s", secret, raw)
		}
	}

	// Addresses allowed, group 2 hidden.
	st := map[string]string{}
	for k, v := range a.store.Get().Settings {
		st[k] = v
	}
	st[setProbeShowIP], st[setProbeHide] = "1", "2"
	snap := *a.store.Get()
	snap.Settings = st
	a.store.set(&snap)
	f = a.probeBuild(now)
	if len(f.Servers) != 1 || !f.ShowIP || f.Servers[0].V4 != "203.0.113.34" || f.Servers[0].Dom != "hk.example.com" {
		b, _ := json.Marshal(f)
		t.Fatalf("frame with addresses %s", b)
	}

	// HK-01 goes silent: offline, still listed, with no live numbers and its
	// address as the setting says now (masked again).
	st2 := map[string]string{}
	for k, v := range st {
		st2[k] = v
	}
	st2[setProbeShowIP], st2[setProbeHide] = "", ""
	snap2 := snap
	snap2.Settings = st2
	a.store.set(&snap2)
	a.hub.live["m-hk"].at = now.Add(-2 * time.Minute)
	later := now.Add(3 * time.Minute)
	a.hub.live["m-jp"].at = later
	f = a.probeBuild(later)
	var down *probeServer
	for i := range f.Servers {
		if f.Servers[i].Name == "HK-01" {
			down = &f.Servers[i]
		}
	}
	if down == nil || down.State != "down" || down.Entry != "down" || down.Rx != 0 || down.OffSec != 180 || down.V4 != "203.0.•••.•••" || down.Dom != "" || down.Note != "离线 3 分钟：超过 40 秒没有上报" {
		b, _ := json.Marshal(f)
		t.Fatalf("offline server: %s", b)
	}
	// Still listed, offline, a day later.
	a.hub.live["m-jp"].at = now.Add(24 * time.Hour)
	if f = a.probeBuild(now.Add(24 * time.Hour)); len(f.Servers) != 2 || f.Servers[0].Name != "HK-01" || f.Servers[0].State != "down" {
		b, _ := json.Marshal(f)
		t.Fatalf("a day later: %s", b)
	}
	// After a panel restart nothing of HK-01 is in memory: still listed
	// offline, from the server list.
	a.probe = newProbeState()
	delete(a.hub.live, "m-hk")
	a.hub.srv = []ServerRow{{ID: "m-hk", Name: "HK-01", IPv4: "203.0.113.34", LastSeen: now.Add(-time.Hour)}}
	f = a.probeBuild(now.Add(24 * time.Hour))
	down = nil
	for i := range f.Servers {
		if f.Servers[i].Name == "HK-01" {
			down = &f.Servers[i]
		}
	}
	if len(f.Servers) != 2 || down == nil || down.State != "down" || down.OffSec != 25*3600 || down.V4 != "203.0.•••.•••" {
		b, _ := json.Marshal(f)
		t.Fatalf("after a panel restart: %s", b)
	}
	// Removed by an admin: gone from the page.
	a.hub.removed.put("m-hk", removedServer{name: "HK-01", deadline: now.Add(24 * time.Hour)})
	if f = a.probeBuild(now.Add(24 * time.Hour)); len(f.Servers) != 1 || f.Servers[0].Name != "JP-01" {
		b, _ := json.Marshal(f)
		t.Fatalf("after removal: %s", b)
	}
}

func TestProbeSpark(t *testing.T) {
	p := newProbeState()
	if rx, _ := p.sparkOf("x"); rx != nil {
		t.Fatal("readings of an unknown server")
	}
	for i := 1; i <= 75; i++ {
		p.spark("x", uint64(i), uint64(i*2))
	}
	rx, tx := p.sparkOf("x")
	if len(rx) != 60 || rx[0] != 16 || rx[59] != 75 || tx[59] != 150 {
		t.Fatalf("ring: %d readings, first %d last %d", len(rx), rx[0], rx[59])
	}
	var nilState *probeState
	nilState.spark("x", 1, 1) // agents report to a panel built without the page in tests
}
