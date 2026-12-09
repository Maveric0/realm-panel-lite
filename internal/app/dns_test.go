package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCF keeps DNS records in memory and answers like the Cloudflare API.
type fakeCF struct {
	mu   sync.Mutex
	recs []cfRecord
	n    int
}

func (f *fakeCF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(v any) {
		b, _ := json.Marshal(v)
		w.Write([]byte(`{"success":true,"errors":[],"result":` + string(b) + `}`))
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/zones":
		reply([]map[string]string{{"id": "z1", "name": "example.com"}})
	case r.Method == "GET":
		out := []cfRecord{}
		for _, x := range f.recs {
			q := r.URL.Query()
			if (q.Get("name") == "" || x.Name == q.Get("name")) && (q.Get("type") == "" || x.Type == q.Get("type")) {
				out = append(out, x)
			}
		}
		reply(out)
	case r.Method == "POST":
		var b struct{ Type, Name, Content string }
		json.NewDecoder(r.Body).Decode(&b)
		f.n++
		f.recs = append(f.recs, cfRecord{ID: "r" + strconv.Itoa(f.n), Type: b.Type, Name: b.Name, Content: b.Content})
		reply(map[string]string{})
	case r.Method == "PATCH":
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		var b struct{ Content string }
		json.NewDecoder(r.Body).Decode(&b)
		for i, x := range f.recs {
			if x.ID == id {
				f.recs[i].Content = b.Content
			}
		}
		reply(map[string]string{})
	case r.Method == "DELETE":
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		for i, x := range f.recs {
			if x.ID == id {
				f.recs = append(f.recs[:i], f.recs[i+1:]...)
				break
			}
		}
		reply(map[string]string{})
	}
}

func (f *fakeCF) contents(name, typ string) map[string]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]bool{}
	for _, x := range f.recs {
		if x.Name == name && x.Type == typ {
			out[x.Content] = true
		}
	}
	return out
}

func TestDNSFollowsAgents(t *testing.T) {
	probeTimeout, probePause = 300*time.Millisecond, 10*time.Millisecond
	defer func() { probeTimeout, probePause = 5*time.Second, 2*time.Second }()
	// A health port that answers, on 127.0.0.1.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	cf := &fakeCF{recs: []cfRecord{
		{ID: "old", Type: "A", Name: "hk.example.com", Content: "198.51.100.7"},
	}}
	srv := httptest.NewServer(cf)
	defer srv.Close()

	a := &App{cfg: &Config{HealthPort: port, PublicIP6: "none"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{Domains: []*Domain{{ID: 1, Name: "hk.example.com"}}}
	a.hub = newHub(a)
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	now := time.Now()
	a.hub.live["good"] = &agentLive{rep: agentReport{ServerID: "good", Name: "good", IPv4: "127.0.0.1"}, at: now}
	a.hub.live["deaf"] = &agentLive{rep: agentReport{ServerID: "deaf", Name: "deaf", IPv4: "127.0.0.2"}, at: now}
	ctx := context.Background()

	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}

	// The online agents are on every entry name.
	got := cf.contents("hk.example.com", "A")
	if !got["127.0.0.1"] || !got["127.0.0.2"] || !got["198.51.100.7"] {
		t.Fatalf("after add: %v", got)
	}
	// The v4- name has the online agents' IPv4 only.
	if v4 := cf.contents("v4-hk.example.com", "A"); len(v4) != 2 || !v4["127.0.0.1"] || !v4["127.0.0.2"] {
		t.Fatalf("v4 name: %v", v4)
	}
	if v4 := cf.contents("v4-hk.example.com", "AAAA"); len(v4) != 0 {
		t.Fatalf("v4 name AAAA: %v", v4)
	}

	// Two probe rounds: the address with no agent behind it and the agent
	// whose health port is closed go away; the good agent stays.
	for i := 0; i < 2; i++ {
		if err := a.dns.round(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	got = cf.contents("hk.example.com", "A")
	if !got["127.0.0.1"] || got["198.51.100.7"] || got["127.0.0.2"] {
		t.Fatalf("after probes: %v", got)
	}
	// The removed agent is not added back while it still fails.
	a.dns.round(ctx, false)
	if cf.contents("hk.example.com", "A")["127.0.0.2"] {
		t.Fatal("dead agent re-added")
	}

	// With no agent reporting at all, nothing changes.
	a.hub.live = map[string]*agentLive{}
	for i := 0; i < 3; i++ {
		a.dns.round(ctx, true)
	}
	if !cf.contents("hk.example.com", "A")["127.0.0.1"] {
		t.Fatal("removed a record while no agent was reporting")
	}
}

// Each entry name resolves to its own region's servers only, and a server
// that moves to another region leaves the old region's names.
func TestDNSRegions(t *testing.T) {
	cf := &fakeCF{}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	a := &App{cfg: &Config{PublicIP6: "none", DefaultRegion: "hk"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{ServerRegions: map[string]string{}, Domains: []*Domain{
		{ID: 1, Name: "hk.example.com", Region: "hk"},
		{ID: 2, Name: "jp.example.com", Region: "jp"},
	}}
	a.hub = newHub(a)
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	now := time.Now()
	a.hub.live["h1"] = &agentLive{rep: agentReport{ServerID: "h1", IPv4: "192.0.2.1", Region: "hk"}, at: now}
	a.hub.live["h2"] = &agentLive{rep: agentReport{ServerID: "h2", IPv4: "192.0.2.2", Region: "hk"}, at: now}
	a.hub.live["j1"] = &agentLive{rep: agentReport{ServerID: "j1", IPv4: "192.0.2.3", Region: "jp"}, at: now}
	a.hub.live["x1"] = &agentLive{rep: agentReport{ServerID: "x1", IPv4: "192.0.2.9"}, at: now}                // no region in its config: the default
	a.hub.live["y1"] = &agentLive{rep: agentReport{ServerID: "y1", IPv4: "192.0.2.10", Region: "zz"}, at: now} // a code we do not know: the default
	ctx := context.Background()
	check := func(name string, want ...string) {
		t.Helper()
		got := cf.contents(name, "A")
		if len(got) != len(want) {
			t.Fatalf("%s: got %v, want %v", name, got, want)
		}
		for _, ip := range want {
			if !got[ip] {
				t.Fatalf("%s: got %v, want %v", name, got, want)
			}
		}
	}
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	check("hk.example.com", "192.0.2.1", "192.0.2.2", "192.0.2.9", "192.0.2.10")
	check("v4-jp.example.com", "192.0.2.3")
	check("jp.example.com", "192.0.2.3")

	// An admin moves h2 to Japan.
	a.store.snap.ServerRegions["h2"] = "jp"
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	check("hk.example.com", "192.0.2.1", "192.0.2.9", "192.0.2.10")
	check("jp.example.com", "192.0.2.2", "192.0.2.3")

	// Region lookup: admin choice first, then the agent's config, then the
	// default.
	for _, c := range []struct{ id, reported, want string }{
		{"h2", "", "jp"},   // admin choice over the config's hk
		{"j1", "", "jp"},   // config, from its last report
		{"h1", "jp", "jp"}, // config, as the agent sends it with this request
		{"x1", "", "hk"},   // nothing configured
		{"y1", "", "hk"},   // unknown code
	} {
		if got := a.hub.regionOf(c.id, c.reported); got != c.want {
			t.Fatalf("regionOf(%s, %q) = %q, want %q", c.id, c.reported, got, c.want)
		}
	}
}

// A server that gets a new address (same server ID) has its old one taken
// off the entry names in the same round, without waiting for health checks.
func TestDNSServerMoved(t *testing.T) {
	cf := &fakeCF{}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	a := &App{cfg: &Config{PublicIP6: "none", DefaultRegion: "hk"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{ServerRegions: map[string]string{}, Domains: []*Domain{{ID: 1, Name: "hk.example.com", Region: "hk"}}}
	a.hub = newHub(a)
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	ctx := context.Background()
	set := func(id, ip string) {
		a.hub.live[id] = &agentLive{rep: agentReport{ServerID: id, IPv4: ip, Region: "hk"}, at: time.Now()}
	}
	got := func() map[string]bool { return cf.contents("hk.example.com", "A") }

	set("h1", "192.0.2.1")
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	// h1 is the only server and moves: the new address is added, the old
	// one (not the last record then) removed.
	a.hub.moved("192.0.2.1", "192.0.2.5")
	set("h1", "192.0.2.5")
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := got(); len(g) != 1 || !g["192.0.2.5"] {
		t.Fatalf("after move: %v", g)
	}
	if g := cf.contents("v6-hk.example.com", "AAAA"); len(g) != 0 {
		t.Fatalf("v6 name after move: %v", g)
	}

	// Another server now has the old address (its first report clears it
	// from the moved-from list): it stays.
	a.hub.moved("", "192.0.2.1")
	set("h2", "192.0.2.1")
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := got(); len(g) != 2 || !g["192.0.2.1"] {
		t.Fatalf("address reused by another server: %v", g)
	}

	// An address that merely went offline is not on the moved-from list: it
	// stays until the health checks remove it.
	delete(a.hub.live, "h2")
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := got(); !g["192.0.2.1"] {
		t.Fatalf("offline server removed without health checks: %v", g)
	}
}

// With every known server online, an address none of them has (left over
// from before a panel restart, say) goes at once; with one server offline
// it waits for the health checks.
func TestDNSOrphanAddress(t *testing.T) {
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
	set := func(id, ip string) {
		a.hub.live[id] = &agentLive{rep: agentReport{ServerID: id, IPv4: ip, Region: "hk"}, at: time.Now()}
	}
	got := func() map[string]bool { return cf.contents("hk.example.com", "A") }
	a.hub.srv = []ServerRow{{ID: "h1"}, {ID: "h2"}}
	set("h1", "192.0.2.1")
	set("h2", "192.0.2.2")
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	// A stale record nobody reports, as after a panel restart.
	if err := a.dns.cf.create(ctx, "hk.example.com", "A", "192.0.2.9"); err != nil {
		t.Fatal(err)
	}

	// h2 just went offline: its address goes at once; the unknown one stays
	// (not every server is accounted for yet).
	a.hub.live["h2"].at = time.Now().Add(-agentOnline - 5*time.Second)
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := got(); !g["192.0.2.9"] || g["192.0.2.2"] || !g["192.0.2.1"] {
		t.Fatalf("with h2 offline: %v", g)
	}

	// h2 offline for long: it stays listed but does not hold the cleanup
	// back, so the unknown address goes.
	a.hub.live["h2"].at = time.Now().Add(-strayHold - time.Second)
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := got(); g["192.0.2.9"] || len(g) != 1 || !g["192.0.2.1"] {
		t.Fatalf("with h2 offline for long: %v", g)
	}

	// The same when h2 has not reported since the panel started.
	delete(a.hub.live, "h2")
	a.dns.cf.create(ctx, "hk.example.com", "A", "192.0.2.9")
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := got(); g["192.0.2.9"] || !g["192.0.2.1"] {
		t.Fatalf("with h2 unheard since the start: %v", g)
	}

	// Every listed server offline for long (the panel may be cut off):
	// nothing is removed as an orphan.
	a.hub.live["h1"].at = time.Now().Add(-time.Hour)
	a.dns.cf.create(ctx, "hk.example.com", "A", "192.0.2.9")
	if a.hub.allOnline() {
		t.Fatal("allOnline with no server online")
	}

	// Both online: h2 is back on the name, the stale one goes.
	set("h1", "192.0.2.1")
	set("h2", "192.0.2.2")
	a.dns.back("192.0.2.2")
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := got(); len(g) != 2 || !g["192.0.2.1"] || !g["192.0.2.2"] {
		t.Fatalf("after cleanup: %v", g)
	}

	// Server list not loaded: nothing is removed on that basis.
	a.hub.srv = nil
	a.dns.cf.create(ctx, "hk.example.com", "A", "192.0.2.9")
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := got(); !g["192.0.2.9"] {
		t.Fatalf("removed without a server list: %v", g)
	}
}

// The last record of a name stays even when its server is offline.
func TestDNSOfflineKeepsLast(t *testing.T) {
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
	a.hub.live["h1"].at = time.Now().Add(-time.Minute)
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	if g := cf.contents("hk.example.com", "A"); !g["192.0.2.1"] {
		t.Fatalf("last record removed: %v", g)
	}
}

// A blocked IPv4 comes off the A names, but never as a name's last record
// (it is reported as kept then), is not added while blocked, and goes back
// once it answers.
func TestDNSBlockedV4(t *testing.T) {
	cf := &fakeCF{}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	a := &App{cfg: &Config{PublicIP6: "none", DefaultRegion: "hk"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{ServerRegions: map[string]string{}, Domains: []*Domain{{ID: 1, Name: "hk.example.com", Region: "hk"}}}
	a.hub = newHub(a)
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	ctx := context.Background()
	set := func(id, v4 string, blocked bool) {
		rep := agentReport{ServerID: id, IPv4: v4, Region: "hk"}
		if blocked {
			rep.GFW = &gfwStatus{IP: v4, Blocked: true, Streak: 2}
		}
		a.hub.live[id] = &agentLive{rep: rep, at: time.Now()}
	}
	round := func() {
		t.Helper()
		if err := a.dns.round(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
	dual := func() map[string]bool { return cf.contents("hk.example.com", "A") }
	v4only := func() map[string]bool { return cf.contents("v4-hk.example.com", "A") }

	set("h1", "192.0.2.1", false)
	set("h2", "192.0.2.2", false)
	round()
	if g := dual(); len(g) != 2 {
		t.Fatalf("start: %v", g)
	}
	set("h1", "192.0.2.1", true)
	round()
	if g := dual(); len(g) != 1 || !g["192.0.2.2"] {
		t.Fatalf("h1 blocked, dual-stack name: %v", g)
	}
	if g := v4only(); len(g) != 1 || !g["192.0.2.2"] {
		t.Fatalf("h1 blocked, v4 name: %v", g)
	}
	if a.dns.keptBlocked("192.0.2.1") {
		t.Fatal("h1 is off the names, not kept")
	}
	// A new server blocked from the start is not added.
	set("h3", "192.0.2.3", true)
	round()
	if g := dual(); len(g) != 1 || g["192.0.2.3"] {
		t.Fatalf("blocked new server added: %v", g)
	}
	// All blocked: each name keeps its last record, reported as kept.
	set("h2", "192.0.2.2", true)
	round()
	if g := dual(); len(g) != 1 || !g["192.0.2.2"] {
		t.Fatalf("all blocked, dual-stack name keeps its last: %v", g)
	}
	if g := v4only(); len(g) != 1 || !g["192.0.2.2"] {
		t.Fatalf("all blocked, v4 name keeps its last: %v", g)
	}
	if !a.dns.keptBlocked("192.0.2.2") || a.dns.keptBlocked("192.0.2.1") || a.dns.keptBlocked("192.0.2.3") {
		t.Fatalf("kept: %v", a.dns.kept4)
	}
	// Answering again: back on both names.
	set("h1", "192.0.2.1", false)
	set("h2", "192.0.2.2", false)
	set("h3", "192.0.2.3", false)
	round()
	if g := dual(); len(g) != 3 {
		t.Fatalf("unblocked, dual-stack name: %v", g)
	}
	if g := v4only(); len(g) != 3 {
		t.Fatalf("unblocked, v4 name: %v", g)
	}
	if a.dns.keptBlocked("192.0.2.2") {
		t.Fatal("still reported as kept")
	}
	// A status for an old address does not count.
	a.hub.live["h1"].rep.GFW = &gfwStatus{IP: "192.0.2.99", Blocked: true}
	round()
	if g := dual(); len(g) != 3 {
		t.Fatalf("stale status: %v", g)
	}
}

// TestDNSBlockedV4Last: a blocked IPv4 is never what empties a name, when
// the other servers of its place are removed, whatever order Cloudflare
// lists the records in.
func TestDNSBlockedV4Last(t *testing.T) {
	setup := func(t *testing.T) (*App, *fakeCF, func()) {
		cf := &fakeCF{}
		srv := httptest.NewServer(cf)
		a := &App{cfg: &Config{PublicIP6: "none", DefaultRegion: "hk"}}
		a.store = newStore(a)
		a.store.snap = &Snapshot{ServerRegions: map[string]string{}, Domains: []*Domain{{ID: 1, Name: "hk.example.com", Region: "hk"}}}
		a.hub = newHub(a)
		a.hub.started = time.Now().Add(-time.Hour)
		a.dns = newDNSManager(a)
		a.dns.cf.base = srv.URL
		a.hub.live["h1"] = &agentLive{rep: agentReport{ServerID: "h1", IPv4: "192.0.2.1", Region: "hk"}, at: time.Now()}
		a.hub.live["h2"] = &agentLive{rep: agentReport{ServerID: "h2", IPv4: "192.0.2.2", Region: "hk"}, at: time.Now()}
		a.hub.live["j1"] = &agentLive{rep: agentReport{ServerID: "j1", IPv4: "192.0.2.9", Region: "jp"}, at: time.Now()}
		return a, cf, srv.Close
	}
	block := func(a *App, id string) {
		r := &a.hub.live[id].rep
		r.GFW = &gfwStatus{IP: r.IPv4, Blocked: true, Streak: 2}
	}
	remove := func(a *App, id string) { // what handleAdminServerRemove does in memory
		a.hub.removed.put(id, removedServer{name: id, ipv4: a.hub.live[id].rep.IPv4, deadline: time.Now().Add(removeGrace)})
		a.hub.forget(id)
	}
	check := func(t *testing.T, a *App, cf *fakeCF, what string) {
		t.Helper()
		for i := 0; i < 3; i++ {
			if err := a.dns.round(context.Background(), false); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"hk.example.com", "v4-hk.example.com"} {
				if g := cf.contents(name, "A"); len(g) != 1 || !g["192.0.2.1"] {
					t.Fatalf("%s, round %d: %s has %v", what, i+1, name, g)
				}
			}
			if !a.dns.keptBlocked("192.0.2.1") {
				t.Fatalf("%s: the blocked address is not reported as kept", what)
			}
		}
	}

	// h1 blocked comes off (h2 is there); then h2 is removed: h1 goes back on.
	t.Run("one after the other", func(t *testing.T) {
		a, cf, done := setup(t)
		defer done()
		if err := a.dns.round(context.Background(), false); err != nil {
			t.Fatal(err)
		}
		block(a, "h1")
		if err := a.dns.round(context.Background(), false); err != nil {
			t.Fatal(err)
		}
		if g := cf.contents("hk.example.com", "A"); len(g) != 1 || !g["192.0.2.2"] {
			t.Fatalf("h1 blocked: %v", g)
		}
		remove(a, "h2")
		check(t, a, cf, "h2 removed")
	})
	// Both in one round, in either order of the records.
	for _, first := range []string{"192.0.2.1", "192.0.2.2"} {
		t.Run("listed first "+first, func(t *testing.T) {
			a, cf, done := setup(t)
			defer done()
			second := map[string]string{"192.0.2.1": "192.0.2.2", "192.0.2.2": "192.0.2.1"}[first]
			for _, name := range []string{"hk.example.com", "v4-hk.example.com"} {
				for _, ip := range []string{first, second} {
					cf.n++
					cf.recs = append(cf.recs, cfRecord{ID: "r" + strconv.Itoa(cf.n), Type: "A", Name: name, Content: ip})
				}
			}
			block(a, "h1")
			remove(a, "h2")
			check(t, a, cf, "blocked and removed")
		})
	}
}

// A blocked IPv6 comes off the dual-stack name (even its last AAAA) and the
// v6- name (unless it is the last one there), and goes back once it answers.
func TestDNSBlockedV6(t *testing.T) {
	cf := &fakeCF{}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	a := &App{cfg: &Config{PublicIP6: "none", DefaultRegion: "hk"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{ServerRegions: map[string]string{}, Domains: []*Domain{{ID: 1, Name: "hk.example.com", Region: "hk"}}}
	a.hub = newHub(a)
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	ctx := context.Background()
	set := func(id, v4, v6 string, blocked bool) {
		rep := agentReport{ServerID: id, IPv4: v4, IPv6: v6, Region: "hk"}
		if blocked {
			rep.GFW6 = &gfwStatus{IP: v6, Blocked: true, Streak: 2}
		}
		a.hub.live[id] = &agentLive{rep: rep, at: time.Now()}
	}
	round := func() {
		t.Helper()
		if err := a.dns.round(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
	dual := func() map[string]bool { return cf.contents("hk.example.com", "AAAA") }
	v6only := func() map[string]bool { return cf.contents("v6-hk.example.com", "AAAA") }

	set("h1", "192.0.2.1", "2001:db8::1", false)
	set("h2", "192.0.2.2", "2001:db8::2", false)
	round()
	if g := dual(); len(g) != 2 {
		t.Fatalf("start: %v", g)
	}
	set("h1", "192.0.2.1", "2001:db8::1", true)
	round()
	if g := dual(); len(g) != 1 || !g["2001:db8::2"] {
		t.Fatalf("h1 blocked, dual-stack name: %v", g)
	}
	if g := v6only(); len(g) != 1 || !g["2001:db8::2"] {
		t.Fatalf("h1 blocked, v6 name: %v", g)
	}
	if g := cf.contents("hk.example.com", "A"); len(g) != 2 {
		t.Fatalf("IPv4 untouched: %v", g)
	}
	// Both blocked: the dual-stack name has no AAAA left (IPv4 only), the
	// v6- name keeps its last record.
	set("h2", "192.0.2.2", "2001:db8::2", true)
	round()
	if g := dual(); len(g) != 0 {
		t.Fatalf("both blocked, dual-stack name: %v", g)
	}
	if g := v6only(); len(g) != 1 {
		t.Fatalf("both blocked, v6 name keeps its last: %v", g)
	}
	// Answering again: back on both names.
	set("h1", "192.0.2.1", "2001:db8::1", false)
	set("h2", "192.0.2.2", "2001:db8::2", false)
	round()
	if g := dual(); len(g) != 2 {
		t.Fatalf("unblocked, dual-stack name: %v", g)
	}
	if g := v6only(); len(g) != 2 {
		t.Fatalf("unblocked, v6 name: %v", g)
	}
	// A status for an old address does not count.
	a.hub.live["h1"].rep.GFW6 = &gfwStatus{IP: "2001:db8::99", Blocked: true}
	round()
	if g := dual(); len(g) != 2 {
		t.Fatalf("stale status: %v", g)
	}
}
