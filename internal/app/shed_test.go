package app

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// hotFor: a server that was at shedPct or more for d of the last hour.
func hotFor(pct float64, d time.Duration, now time.Time) *shedServer {
	s := &shedServer{pct: pct}
	for i := 0; i < int(d/shedEvery); i++ {
		s.high = append(s.high, now.Add(-time.Duration(i)*shedEvery))
	}
	return s
}

func TestShedRule(t *testing.T) {
	a := &App{cfg: &Config{}}
	tr := newShedTracker(a)
	t0 := time.Now()
	rep := func(mbps float64) []agentReport {
		return []agentReport{{ServerID: "h1", Name: "h1", CapacityMbps: 512, RxBps: uint64(mbps * 1e6), TxBps: uint64(mbps * 1e6 / 2)}}
	}
	at := t0
	look := func(mbps float64, n int) { // n looks, shedEvery apart
		for i := 0; i < n; i++ {
			tr.observe(rep(mbps), nil, at)
			at = at.Add(shedEvery)
		}
	}
	wants := func() bool { return tr.st["h1"].wants(at) }
	// 10 minutes at 90%, 20 under, 5 more at 90%: 15 minutes, not more than 15.
	look(461, 60)
	look(300, 120)
	look(461, 30)
	if tr.st["h1"].highFor() != 15*time.Minute || wants() {
		t.Fatalf("after exactly 15 minutes: %s %v", tr.st["h1"].highFor(), wants())
	}
	look(380, 1) // 74%: under the line, does not count
	if wants() {
		t.Fatal("a look at 74% counted")
	}
	look(390, 1) // 76%: one more look
	if !wants() {
		t.Fatal("not off after more than 15 minutes in the hour")
	}
	// An hour later the early looks have gone out of the window.
	look(100, 360)
	if tr.st["h1"].highFor() != 0 || wants() {
		t.Fatalf("an hour of quiet: %s", tr.st["h1"].highFor())
	}
	// Time off from the database (kept over a restart) holds whatever the load,
	// then ends: back on, counting from zero.
	tr.st["h1"].high = hotFor(90, 20*time.Minute, at).high
	tr.observe(rep(50), map[string]time.Time{"h1": at.Add(time.Hour)}, at)
	if !tr.st["h1"].off(at) || !wants() {
		t.Fatal("time off from the database not taken")
	}
	at = at.Add(time.Hour)
	tr.observe(rep(50), nil, at)
	if tr.st["h1"].off(at) || len(tr.st["h1"].high) != 0 || wants() {
		t.Fatalf("time off over: %+v", tr.st["h1"])
	}
	// No bandwidth limit: never hot. Offline: forgotten.
	tr.observe([]agentReport{{ServerID: "h2", CapacityMbps: 0, RxBps: 9e9}}, nil, at)
	if tr.st["h2"].pct != 0 || tr.st["h1"] != nil {
		t.Fatalf("state %+v", tr.st)
	}
	// Its limit taken away while hot and off: shedding is over for it, and a
	// time off left in the database does not hold it off.
	tr.observe(rep(500), nil, at)
	tr.st["h1"].high = hotFor(90, 30*time.Minute, at).high
	tr.st["h1"].offUntil = at.Add(time.Hour)
	tr.observe([]agentReport{{ServerID: "h1", CapacityMbps: 0, RxBps: 9e9}}, map[string]time.Time{"h1": at.Add(2 * time.Hour)}, at)
	if s := tr.st["h1"]; s.pct != 0 || len(s.high) != 0 || s.off(at) || s.wants(at) {
		t.Fatalf("no limit, still shedding: %+v", s)
	}
}

func TestShedKeepsOneOnTheNames(t *testing.T) {
	cf := &fakeCF{}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	a := &App{cfg: &Config{PublicIP6: "none", DefaultRegion: "hk"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{
		ServerRegions: map[string]string{},
		Groups:        map[int]*Group{1: {ID: 1}},
		ServerGroups:  map[string]int{},
		ServerMoves:   map[string]*ServerMove{},
		ServerDNSOff:  map[string]bool{},
		Domains:       []*Domain{{ID: 1, Name: "hk.example.com", Region: "hk", Group: 1}},
	}
	a.hub = newHub(a)
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	a.shed = newShedTracker(a)
	now := time.Now()
	set := func(id, v4, v6 string, blocked bool) {
		r := agentReport{ServerID: id, Name: id, IPv4: v4, IPv6: v6, Region: "hk"}
		if blocked {
			r.GFW = &gfwStatus{IP: v4, Blocked: true}
		}
		a.hub.live[id] = &agentLive{rep: r, at: now}
	}
	set("h1", "192.0.2.1", "2001:db8::1", false)
	set("h2", "192.0.2.2", "", false)
	set("h3", "192.0.2.3", "", false)
	a.shed.st["h1"] = hotFor(97, 20*time.Minute, now)
	a.shed.st["h2"] = hotFor(93, 16*time.Minute, now)
	a.shed.st["h3"] = hotFor(20, 0, now)
	ctx := context.Background()
	round := func() map[string]bool {
		t.Helper()
		if err := a.dns.round(ctx, false); err != nil {
			t.Fatal(err)
		}
		return cf.contents("hk.example.com", "A")
	}
	// Three servers, two hot: both come off, one stays; h1's IPv6 is the only one, so it stays.
	if got := round(); len(got) != 1 || !got["192.0.2.3"] {
		t.Fatalf("two hot: %v", got)
	}
	if got := cf.contents("hk.example.com", "AAAA"); !got["2001:db8::1"] {
		t.Fatalf("only IPv6 taken off: %v", got)
	}
	if v := a.shed.view(); v.off["h1"] != "v4" || v.off["h2"] != "v4" || len(v.held) != 0 {
		t.Fatalf("view %+v", v)
	}
	// Coming off starts their 2 hours.
	a.shed.start(ctx, a.shed.view(), now)
	if u := a.shed.st["h1"].offUntil; !u.Equal(now.Add(shedOffFor)) {
		t.Fatalf("h1 off until %v", u)
	}
	if v := a.shed.view(); !v.until["h2"].Equal(now.Add(shedOffFor)) {
		t.Fatalf("until %v", v.until)
	}
	// h3 (the one left) gets blocked: it serves no one, so one of the two goes back on (the cooler one).
	set("h3", "192.0.2.3", "", true)
	if got := round(); !got["192.0.2.2"] || got["192.0.2.1"] {
		t.Fatalf("h3 blocked: %v", got)
	}
	if v := a.shed.view(); !v.held["h2"] || v.off["h1"] != "v4" || len(v.until) != 1 {
		t.Fatalf("view with h3 blocked %+v", v)
	}
	// h3 gets its new IPv4: three again, both come off again (their 2 hours still run), the new one is on.
	set("h3", "192.0.2.33", "", false)
	a.hub.movedFrom["192.0.2.3"] = now // what the hub does when a report brings a new address
	a.dns.round(ctx, false)
	if got := round(); len(got) != 1 || !got["192.0.2.33"] {
		t.Fatalf("h3 new IP: %v", got)
	}
	// A hot server's new address does not go on either.
	set("h1", "192.0.2.11", "2001:db8::1", false)
	a.hub.movedFrom["192.0.2.1"] = now
	if got := round(); got["192.0.2.11"] {
		t.Fatalf("hot server's new IP added: %v", got)
	}
	// All hot: the one not off yet and least loaded stays.
	a.shed.st["h3"] = hotFor(91, 30*time.Minute, now)
	if got := round(); !got["192.0.2.33"] || len(got) != 1 {
		t.Fatalf("all hot: %v", got)
	}
	// An admin turns h3's DNS off: h3 drops out of the count, h2 (cooler of the rest) goes back on.
	a.store.snap.ServerDNSOff["h3"] = true
	if got := round(); !got["192.0.2.2"] || got["192.0.2.11"] {
		t.Fatalf("h3 off by hand: %v", got)
	}
	// Cool now, but off for 2 hours: h1 and h2 stay off while they run.
	delete(a.store.snap.ServerDNSOff, "h3")
	for _, id := range []string{"h1", "h2", "h3"} {
		a.shed.st[id].pct, a.shed.st[id].high = 10, nil
	}
	if got := round(); len(got) != 1 || !got["192.0.2.33"] {
		t.Fatalf("cool, time off running: %v", got)
	}
	// Their 2 hours over: back on.
	for _, id := range []string{"h1", "h2"} {
		a.shed.st[id].offUntil = time.Time{}
	}
	if got := round(); len(got) != 3 {
		t.Fatalf("time off over: %v", got)
	}
}

// TestShedOffMySQL: the time off goes to the database, comes back the same
// (no time zone shift), and starting it again does not push it later.
func TestShedOffMySQL(t *testing.T) {
	addr, dbName := os.Getenv("REALM_TEST_MYSQL"), os.Getenv("REALM_TEST_DB")
	if addr == "" || dbName == "" {
		t.Skip("REALM_TEST_MYSQL / REALM_TEST_DB not set")
	}
	cfg := &Config{StateDir: t.TempDir(), Domain: "panel.test"}
	cfg.DB.Plain, cfg.DB.User, cfg.DB.Name = addr, "root", dbName
	cfg.secret = bytes.Repeat([]byte{7}, 32)
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := migrate(ctx, a.db); err != nil {
		t.Fatal(err)
	}
	a.db.Exec(`DELETE FROM shed_off`)
	now := time.Now().Truncate(time.Second)
	tr := newShedTracker(a)
	tr.st["s1"] = &shedServer{}
	tr.start(ctx, shedView{off: map[string]string{"s1": "v4"}, names: map[string]string{"s1": "s1"}}, now)
	offs := tr.loadOffs(ctx)
	if u := offs["s1"]; !u.Equal(now.Add(shedOffFor)) {
		t.Fatalf("stored %v, want %v", u, now.Add(shedOffFor))
	}
	// Started again a minute later, while it runs: the first time stays.
	restarted := newShedTracker(a)
	restarted.st["s1"] = &shedServer{}
	restarted.start(ctx, shedView{off: map[string]string{"s1": "v4"}, names: map[string]string{}}, now.Add(time.Minute))
	if u := tr.loadOffs(ctx)["s1"]; !u.Equal(now.Add(shedOffFor)) {
		t.Fatalf("pushed later to %v", u)
	}
	// Over: the time off ends.
	a.db.Exec(`UPDATE shed_off SET until = UTC_TIMESTAMP() - INTERVAL 1 SECOND`)
	if _, ok := tr.loadOffs(ctx)["s1"]; ok {
		t.Fatal("ended time off still loaded")
	}
}
