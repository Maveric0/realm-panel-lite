package app

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A server on its way to another group is off the old group's entry name at
// once, and on the new group's only after the switch.
func TestDNSServerMove(t *testing.T) {
	cf := &fakeCF{}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	a := &App{cfg: &Config{PublicIP6: "none", DefaultRegion: "hk"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{
		ServerRegions: map[string]string{},
		Groups:        map[int]*Group{1: {ID: 1}, 2: {ID: 2}},
		ServerGroups:  map[string]int{"b1": 2},
		ServerMoves:   map[string]*ServerMove{},
		Domains: []*Domain{
			{ID: 1, Name: "hk.example.com", Region: "hk", Group: 1},
			{ID: 2, Name: "vip.example.com", Region: "hk", Group: 2},
		},
	}
	a.hub = newHub(a)
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	now := time.Now()
	for id, ip := range map[string]string{"h1": "192.0.2.1", "h2": "192.0.2.2", "b1": "192.0.2.5"} {
		a.hub.live[id] = &agentLive{rep: agentReport{ServerID: id, IPv4: ip, Region: "hk"}, at: now}
	}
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
	round := func() {
		t.Helper()
		if err := a.dns.round(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
	round()
	check("hk.example.com", "192.0.2.1", "192.0.2.2")
	check("vip.example.com", "192.0.2.5")

	// h2 starts moving to group 2: off hk at once, not on vip yet, and still
	// in group 1 for its rules.
	a.store.snap.ServerMoves["h2"] = &ServerMove{From: 1, To: 2, SwitchAt: now.Add(serverMoveWait)}
	round()
	check("hk.example.com", "192.0.2.1")
	check("vip.example.com", "192.0.2.5")
	if g := a.hub.groupOf("h2"); g != 1 {
		t.Fatalf("group while moving: %d", g)
	}
	if v4, _ := a.hub.liveIPsIn(1, "hk"); v4["192.0.2.2"] {
		t.Fatal("a leaving server is shown to its old group's users")
	}

	// The switch.
	a.store.snap.ServerGroups["h2"] = 2
	delete(a.store.snap.ServerMoves, "h2")
	round()
	check("hk.example.com", "192.0.2.1")
	check("vip.example.com", "192.0.2.2", "192.0.2.5")

	// A move of a group's last server keeps its record (a name never goes
	// empty).
	a.store.snap.ServerMoves["b1"] = &ServerMove{From: 2, To: 1, SwitchAt: now.Add(serverMoveWait)}
	a.store.snap.ServerMoves["h2"] = &ServerMove{From: 2, To: 1, SwitchAt: now.Add(serverMoveWait)}
	round()
	if got := cf.contents("vip.example.com", "A"); len(got) != 1 {
		t.Fatalf("vip emptied: %v", got)
	}
}

// A server an admin turns DNS off for leaves its region's entry names (and
// the IP list users see) but keeps forwarding; turned back on, it returns.
func TestDNSServerOff(t *testing.T) {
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
	now := time.Now()
	for id, ip := range map[string]string{"h1": "192.0.2.1", "h2": "192.0.2.2"} {
		a.hub.live[id] = &agentLive{rep: agentReport{ServerID: id, IPv4: ip, Region: "hk"}, at: now}
	}
	ctx := context.Background()
	round := func() {
		t.Helper()
		if err := a.dns.round(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
	names := func(n string) map[string]bool { return cf.contents(n, "A") }
	round()
	if got := names("hk.example.com"); len(got) != 2 {
		t.Fatalf("start: %v", got)
	}
	a.store.snap.ServerDNSOff["h2"] = true
	round()
	if got := names("hk.example.com"); len(got) != 1 || !got["192.0.2.1"] {
		t.Fatalf("h2 off: %v", got)
	}
	if got := names("v4-hk.example.com"); len(got) != 1 || !got["192.0.2.1"] {
		t.Fatalf("h2 off, v4- name: %v", got)
	}
	if v4, _ := a.hub.liveIPsIn(1, "hk"); v4["192.0.2.2"] || !v4["192.0.2.1"] {
		t.Fatalf("IP list with h2 off: %v", v4)
	}
	if g := a.hub.groupOf("h2"); g != 1 {
		t.Fatalf("h2 left its group: %d", g)
	}
	// Both off (the panel refuses this; DNS still never empties a name).
	a.store.snap.ServerDNSOff["h1"] = true
	round()
	if got := names("hk.example.com"); len(got) != 1 {
		t.Fatalf("name emptied: %v", got)
	}
	delete(a.store.snap.ServerDNSOff, "h1")
	delete(a.store.snap.ServerDNSOff, "h2")
	round()
	if got := names("hk.example.com"); len(got) != 2 {
		t.Fatalf("back on: %v", got)
	}
}

// DNS cannot be turned off for a server whose only peer on the names has a
// blocked IPv4: that peer is off the A names (or only kept as the last one).
func TestServerDNSOffBlockedPeer(t *testing.T) {
	a := &App{cfg: &Config{DefaultRegion: "hk"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{
		ServerRegions: map[string]string{},
		Groups:        map[int]*Group{1: {ID: 1}},
		ServerGroups:  map[string]int{},
		ServerMoves:   map[string]*ServerMove{},
		ServerDNSOff:  map[string]bool{},
	}
	a.hub = newHub(a)
	now := time.Now()
	a.hub.live["h1"] = &agentLive{rep: agentReport{ServerID: "h1", IPv4: "192.0.2.1", Region: "hk"}, at: now}
	a.hub.live["h2"] = &agentLive{rep: agentReport{ServerID: "h2", IPv4: "192.0.2.2", Region: "hk",
		GFW: &gfwStatus{IP: "192.0.2.2", Blocked: true, Streak: 2}}, at: now}
	req := httptest.NewRequest("PUT", "/api/admin/servers/h1/dns", strings.NewReader(`{"on":false}`))
	req.SetPathValue("id", "h1")
	w := httptest.NewRecorder()
	a.handleAdminServerDNS(w, req, &authUser{User: &User{ID: 1, Email: "admin@x.io"}, Admin: true})
	if w.Code != 409 || !strings.Contains(w.Body.String(), "唯一") {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}
