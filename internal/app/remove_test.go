package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestDNSRemovedTakesLastRecord: a removed server's address comes off the
// names at once, even as the last record, and is not added back while it is
// removed.
func TestDNSRemovedTakesLastRecord(t *testing.T) {
	cf := &fakeCF{}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	a := &App{cfg: &Config{PublicIP6: "none", DefaultRegion: "hk"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{ServerRegions: map[string]string{}, Domains: []*Domain{{ID: 1, Name: "hk.example.com", Region: "hk"}}}
	a.hub = newHub(a)
	a.hub.started = time.Now().Add(-time.Hour)
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	ctx := context.Background()
	a.hub.live["h1"] = &agentLive{rep: agentReport{ServerID: "h1", IPv4: "192.0.2.1", Region: "hk"}, at: time.Now()}
	a.hub.live["j1"] = &agentLive{rep: agentReport{ServerID: "j1", IPv4: "192.0.2.3", Region: "jp"}, at: time.Now()}
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := cf.contents("hk.example.com", "A"); !g["192.0.2.1"] {
		t.Fatalf("not added: %v", g)
	}
	// Remove h1 (what handleAdminServerRemove does in memory).
	a.hub.removed.put("h1", removedServer{name: "h1", ipv4: "192.0.2.1", deadline: time.Now().Add(removeGrace)})
	a.hub.forget("h1")
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := cf.contents("hk.example.com", "A"); g["192.0.2.1"] {
		t.Fatalf("removed server's address kept: %v", g)
	}
	// A new server that got the same address is added again.
	a.hub.live["h2"] = &agentLive{rep: agentReport{ServerID: "h2", IPv4: "192.0.2.1", Region: "hk"}, at: time.Now()}
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := cf.contents("hk.example.com", "A"); !g["192.0.2.1"] {
		t.Fatalf("address of another server not added: %v", g)
	}
}

func TestRefuseRemoved(t *testing.T) {
	a := &App{cfg: &Config{}}
	a.hub = newHub(a)
	w := httptest.NewRecorder()
	if a.refuseRemoved(w, "x") {
		t.Fatal("refused a server that is not removed")
	}
	dl := time.Now().Add(removeGrace).Truncate(time.Second)
	a.hub.removed.put("x", removedServer{name: "x", deadline: dl})
	if !a.refuseRemoved(w, "x") || w.Code != http.StatusGone {
		t.Fatalf("code %d", w.Code)
	}
	var n removeNotice
	json.Unmarshal(w.Body.Bytes(), &n)
	if !n.Removed || n.Deadline != dl.Unix() {
		t.Fatalf("%+v", n)
	}
	// Allowed again: answered normally.
	a.hub.removed.del("x")
	if a.refuseRemoved(httptest.NewRecorder(), "x") {
		t.Fatal("refused after allow again")
	}
}

// agentReq: a request from agent id with the shared token.
func agentReq(a *App, method, path, id, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+a.cfg.AgentToken)
	r.Header.Set("X-Agent-ID", id)
	return r
}

// TestAgentTestsBeforeLoad: until the panel has read the removed servers,
// the check a removed agent makes gets no normal answer (that would let it
// back); afterwards a removed one gets 410.
func TestAgentTestsBeforeLoad(t *testing.T) {
	a := &App{cfg: &Config{AgentToken: strings.Repeat("t", 32)}}
	a.hub = newHub(a)
	a.tests = newRuleTests()
	w := httptest.NewRecorder()
	a.handleAgentTests(w, agentReq(a, "GET", "/api/agent/tests", "s1", ""))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("before the list is read: %d, want 503", w.Code)
	}
	a.hub.removed.mu.Lock()
	a.hub.removed.m, a.hub.removed.loaded = map[string]removedServer{"s1": {name: "s1", deadline: time.Now()}}, true
	a.hub.removed.mu.Unlock()
	w = httptest.NewRecorder()
	a.handleAgentTests(w, agentReq(a, "GET", "/api/agent/tests", "s1", ""))
	if w.Code != http.StatusGone {
		t.Fatalf("removed, list read: %d, want 410", w.Code)
	}
}

// TestAgentRulesRemovedWhileWaiting: an agent waiting for rule changes when
// its server is removed gets 410, not the rules of the default group its
// place falls back to once its rows are gone.
func TestAgentRulesRemovedWhileWaiting(t *testing.T) {
	a := groupsApp()
	a.cfg.AgentToken = strings.Repeat("t", 32)
	s := a.store.snap
	s.Users[1] = &User{ID: 1, Email: "a@x.io", Group: 1}
	s.Users[2] = &User{ID: 2, Email: "b@x.io", Group: 2}
	s.Rules[10] = &Rule{ID: 10, UserID: 1, Port: 1000, Enabled: true, Group: 1}
	s.Rules[20] = &Rule{ID: 20, UserID: 2, Port: 2000, Enabled: true, Group: 2}
	a.hub.rebuild()
	rs := a.hub.sets[place(2, "hk")]
	if rs == nil {
		t.Fatal("no rules for the VIP group")
	}
	r := agentReq(a, "GET", "/api/agent/rules?rev="+rs.set.Rev, "g1", "")
	r.Header.Set("X-Agent-Region", "hk")
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		a.handleAgentRules(w, r)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond) // waiting for a change
	// Removed: its group row goes, it is marked removed and forgotten.
	snap := *a.store.Get()
	snap.ServerGroups = map[string]int{}
	a.store.set(&snap)
	a.hub.removed.put("g1", removedServer{name: "g1", deadline: time.Now().Add(removeGrace)})
	a.hub.forget("g1")
	a.hub.rebuild()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
	}
	if w.Code != http.StatusGone {
		t.Fatalf("answer %d %s, want 410", w.Code, w.Body)
	}
}

// TestOnlineLeavesRemoved: a report taken just before the removal does not
// keep the server online.
func TestOnlineLeavesRemoved(t *testing.T) {
	a := &App{cfg: &Config{DefaultRegion: "hk"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{ServerRegions: map[string]string{}}
	a.hub = newHub(a)
	a.hub.live["h1"] = &agentLive{rep: agentReport{ServerID: "h1", IPv4: "192.0.2.1"}, at: time.Now()}
	a.hub.live["h2"] = &agentLive{rep: agentReport{ServerID: "h2", IPv4: "192.0.2.2"}, at: time.Now()}
	a.hub.removed.put("h1", removedServer{name: "h1", ipv4: "192.0.2.1", deadline: time.Now()})
	if on := a.hub.online(); len(on) != 1 || on[0].ServerID != "h2" {
		t.Fatalf("online: %+v", on)
	}
	if v4, _ := a.hub.liveIPs(); v4["192.0.2.1"] || !v4["192.0.2.2"] {
		t.Fatalf("live addresses: %v", v4)
	}
}

func TestAgentRemoved(t *testing.T) {
	cfg := &Config{StateDir: t.TempDir()}
	a := &Agent{cfg: cfg}
	if a.isRemoved() {
		t.Fatal("removed at start")
	}
	dl := time.Now().Add(removeGrace).Unix()
	a.removedByPanel(strings.NewReader(`{"removed":true,"deadline":` + itoa(dl) + `}`))
	if !a.isRemoved() || a.removedAt.Load() != dl || a.idle() {
		t.Fatalf("not removed, or idle before the deadline: %d", a.removedAt.Load())
	}
	// A second notice does not change the deadline.
	a.removedByPanel(strings.NewReader(`{"removed":true,"deadline":` + itoa(dl+60) + `}`))
	if a.removedAt.Load() != dl {
		t.Fatalf("deadline moved: %d", a.removedAt.Load())
	}
	// A restart: the marker keeps it removed, with the same deadline.
	b := &Agent{cfg: cfg}
	b.resumeRemoved()
	if !b.isRemoved() || b.removedAt.Load() != dl {
		t.Fatalf("after restart: %d", b.removedAt.Load())
	}
	// Allowed again: the marker goes, a restart does not bring the removal back.
	b.allowedAgain()
	if b.isRemoved() {
		t.Fatal("still removed after allow again")
	}
	if _, err := os.Stat(b.removedFile()); !os.IsNotExist(err) {
		t.Fatalf("marker left: %v", err)
	}
	c := &Agent{cfg: cfg}
	c.resumeRemoved()
	if c.isRemoved() {
		t.Fatal("removed again after a restart")
	}
	// No marker: a fresh agent is not removed.
	d := &Agent{cfg: &Config{StateDir: t.TempDir()}}
	d.resumeRemoved()
	if d.isRemoved() {
		t.Fatal("removed without a marker")
	}
}

// TestAgentIdleGost: past the deadline gost runs nothing but the health
// service; allowed again, the rules come back.
func TestAgentIdleGost(t *testing.T) {
	a := &Agent{cfg: &Config{StateDir: t.TempDir(), HealthPort: 9999}}
	a.gost = newGost(a)
	a.targets = newTargetResolver(a)
	a.set = &agentRuleSet{Rev: "1", Rules: []agentRule{{ID: 7, Port: 20007, RateMbps: 10}}}
	a.targets.addr[7] = []resolvedTarget{{Addr: "198.51.100.7:443"}}
	names := func() []string {
		svcs, _ := a.gost.desired()
		var out []string
		for n := range svcs {
			out = append(out, n)
		}
		return out
	}
	if n := names(); len(n) != 3 {
		t.Fatalf("services before removal: %v", n)
	}
	// Removed, in its grace time: still forwarding.
	a.startRemoved(removeNotice{Removed: true, Deadline: time.Now().Add(time.Hour).Unix()})
	if n := names(); len(n) != 3 {
		t.Fatalf("services in the grace time: %v", n)
	}
	// Past the deadline (a restart after it): only the health service.
	a.allowedAgain()
	a.startRemoved(removeNotice{Removed: true, Deadline: time.Now().Add(-time.Second).Unix()})
	if n := names(); len(n) != 1 || n[0] != "health" {
		t.Fatalf("services when idle: %v", n)
	}
	a.allowedAgain()
	if n := names(); len(n) != 3 {
		t.Fatalf("services after allow again: %v", n)
	}
}

// TestAgentAllowedAgain: a removed agent asks the panel now and then; while
// it gets 410 it stays removed, the first normal answer clears the marker.
func TestAgentAllowedAgain(t *testing.T) {
	defer func(c, m time.Duration) { removedCheck, removedCheckMax = c, m }(removedCheck, removedCheckMax)
	removedCheck, removedCheckMax = 10*time.Millisecond, 20*time.Millisecond
	var removed atomic.Bool
	var asked atomic.Int32
	removed.Store(true)
	dl := time.Now().Add(time.Hour).Unix()
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/tests" || r.Header.Get("X-Agent-ID") != "s1" {
			http.NotFound(w, r)
			return
		}
		asked.Add(1)
		if removed.Load() {
			writeJSON(w, http.StatusGone, removeNotice{Removed: true, Deadline: dl})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer panel.Close()
	cfg := &Config{StateDir: t.TempDir(), ServerID: "s1", PanelURL: panel.URL, AgentToken: strings.Repeat("t", 32)}
	a, err := NewAgent(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.testLoop(ctx)
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !ok(); {
			if time.Now().After(end) {
				t.Fatal(what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitFor("not removed by the 410", a.isRemoved)
	if a.removedAt.Load() != dl {
		t.Fatalf("deadline %d, want %d", a.removedAt.Load(), dl)
	}
	if _, err := os.Stat(a.removedFile()); err != nil {
		t.Fatalf("no marker: %v", err)
	}
	// It keeps asking, and stays removed.
	n := asked.Load()
	waitFor("stopped asking", func() bool { return asked.Load() >= n+2 })
	if !a.isRemoved() {
		t.Fatal("left the removal on a 410")
	}
	// Allowed again: the next answer is normal.
	removed.Store(false)
	waitFor("still removed after allow again", func() bool { return !a.isRemoved() })
	if _, err := os.Stat(a.removedFile()); !os.IsNotExist(err) {
		t.Fatalf("marker left: %v", err)
	}
}

// TestServerRemoveMySQL: remove → every agent route answers 410 and the
// server's rows are gone, the admin list keeps it as removed long after its
// deadline; allow again → its next report is taken.
func TestServerRemoveMySQL(t *testing.T) {
	addr, dbName := os.Getenv("REALM_TEST_MYSQL"), os.Getenv("REALM_TEST_DB")
	if addr == "" || dbName == "" {
		t.Skip("REALM_TEST_MYSQL / REALM_TEST_DB not set")
	}
	cfg := &Config{StateDir: t.TempDir(), Domain: "panel.test", AgentToken: strings.Repeat("t", 32), NoDNS: true}
	cfg.DB.Plain, cfg.DB.User, cfg.DB.Name = addr, "root", dbName
	cfg.secret = bytes.Repeat([]byte{7}, 32)
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := migrate(ctx, a.db); err != nil {
		t.Fatal(err)
	}
	go a.store.run(ctx)
	const id = "rm-test-1"
	for _, q := range []string{
		`DELETE FROM removed_servers WHERE server_id=?`, `DELETE FROM servers WHERE id=?`, `DELETE FROM server_regions WHERE server_id=?`,
		`DELETE FROM server_groups WHERE server_id=?`, `DELETE FROM server_moves WHERE server_id=?`, `DELETE FROM server_dns_off WHERE server_id=?`,
		`DELETE FROM shed_off WHERE server_id=?`,
	} {
		if _, err := a.db.Exec(q, id); err != nil {
			t.Fatal(err)
		}
	}
	// An offline server, with its own settings.
	for _, q := range []string{
		`INSERT INTO servers (id, name, ipv4, ipv6, last_seen, created_at) VALUES (?, 'RM-1', '203.0.113.5', '', UTC_TIMESTAMP() - INTERVAL 3 DAY, UTC_TIMESTAMP() - INTERVAL 9 DAY)`,
		`INSERT INTO server_regions (server_id, region) VALUES (?, 'jp')`,
		`INSERT INTO server_groups (server_id, grp) VALUES (?, 1)`,
		`INSERT INTO server_moves (server_id, from_grp, to_grp, switch_at, created_at) VALUES (?, 1, 1, UTC_TIMESTAMP() + INTERVAL 1 HOUR, UTC_TIMESTAMP())`,
		`INSERT INTO server_dns_off (server_id, created_at) VALUES (?, UTC_TIMESTAMP())`,
		`INSERT INTO shed_off (server_id, until) VALUES (?, UTC_TIMESTAMP() + INTERVAL 1 HOUR)`,
	} {
		if _, err := a.db.Exec(q, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.store.loadDB(ctx); err != nil {
		t.Fatal(err)
	}
	admin := &authUser{User: &User{Email: "admin@x.test"}, Admin: true}
	adminDo := func(h func(http.ResponseWriter, *http.Request, *authUser), method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		h(w, r, admin)
		return w
	}
	type listed struct {
		ID      string     `json:"id"`
		Online  bool       `json:"online"`
		Removed *time.Time `json:"removed"`
	}
	list := func() map[string]listed {
		t.Helper()
		w := adminDo(a.handleAdminServers, "GET", "/api/admin/servers")
		var rows []listed
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		m := map[string]listed{}
		for _, r := range rows {
			m[r.ID] = r
		}
		return m
	}
	agentDo := func(h func(http.ResponseWriter, *http.Request), method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+cfg.AgentToken)
		r.Header.Set("X-Agent-ID", id)
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	report := `{"server_id":"` + id + `","name":"RM-1"}`

	// Offline for days: still listed.
	a.hub.refreshServers(ctx)
	if x, ok := list()[id]; !ok || x.Online || x.Removed != nil {
		t.Fatalf("offline server not listed as offline: %+v %v", x, ok)
	}

	if w := adminDo(a.handleAdminServerRemove, "POST", "/api/admin/servers/"+id+"/remove"); w.Code != 200 {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
	if w := adminDo(a.handleAdminServerRemove, "POST", "/api/admin/servers/"+id+"/remove"); w.Code != 409 {
		t.Fatalf("second remove: %d", w.Code)
	}
	for _, tbl := range []string{"servers WHERE id=?", "server_regions WHERE server_id=?", "server_groups WHERE server_id=?",
		"server_moves WHERE server_id=?", "server_dns_off WHERE server_id=?", "shed_off WHERE server_id=?"} {
		var n int
		a.db.QueryRow(`SELECT COUNT(*) FROM `+tbl, id).Scan(&n)
		if n != 0 {
			t.Fatalf("%s: %d rows left", tbl, n)
		}
	}
	if s := a.store.Get(); s.ServerDNSOff[id] || s.ServerRegions[id] != "" || s.ServerMoves[id] != nil {
		t.Fatal("snapshot still has the removed server's settings")
	}
	for _, c := range []struct {
		h            func(http.ResponseWriter, *http.Request)
		method, path string
		body         string
	}{
		{a.handleAgentReport, "POST", "/api/agent/report", report},
		{a.handleAgentRules, "GET", "/api/agent/rules?rev=", ""},
		{a.handleAgentLive, "POST", "/api/agent/live", `{}`},
		{a.handleAgentTests, "GET", "/api/agent/tests", ""},
		{a.handleAgentTestResult, "POST", "/api/agent/tests", `[]`},
	} {
		if w := agentDo(c.h, c.method, c.path, c.body); w.Code != http.StatusGone {
			t.Fatalf("%s %s: %d, want 410", c.method, c.path, w.Code)
		}
	}

	// Long past its deadline (and after a reload from the database): still
	// listed as removed, not as a server.
	if _, err := a.db.Exec(`UPDATE removed_servers SET deadline = UTC_TIMESTAMP() - INTERVAL 2 DAY WHERE server_id=?`, id); err != nil {
		t.Fatal(err)
	}
	a.hub.loadRemoved(ctx)
	a.hub.srvAt = time.Time{}
	a.hub.refreshServers(ctx)
	if x, ok := list()[id]; !ok || x.Removed == nil {
		t.Fatalf("removed server not listed as removed: %+v %v", x, ok)
	}

	// Allow again: answered normally; its report makes it a server again.
	if w := adminDo(a.handleAdminServerAllow, "POST", "/api/admin/servers/"+id+"/allow"); w.Code != 200 {
		t.Fatalf("allow: %d %s", w.Code, w.Body)
	}
	if w := adminDo(a.handleAdminServerAllow, "POST", "/api/admin/servers/"+id+"/allow"); w.Code != 404 {
		t.Fatalf("second allow: %d", w.Code)
	}
	var n int
	a.db.QueryRow(`SELECT COUNT(*) FROM removed_servers WHERE server_id=?`, id).Scan(&n)
	if n != 0 {
		t.Fatal("removed_servers row left")
	}
	if w := agentDo(a.handleAgentReport, "POST", "/api/agent/report", report); w.Code != 200 {
		t.Fatalf("report after allow again: %d %s", w.Code, w.Body)
	}
	if x, ok := list()[id]; !ok || !x.Online || x.Removed != nil {
		t.Fatalf("allowed server: %+v %v", x, ok)
	}
	a.db.Exec(`DELETE FROM servers WHERE id=?`, id)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
