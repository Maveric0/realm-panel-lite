package app

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"
	"time"
)

func groupsApp() *App {
	a := &App{cfg: &Config{PublicIP6: "none", DefaultRegion: "hk", AdminEmails: []string{"a@x.io", "b@x.io", "c@x.io", "d@x.io", "e@x.io"}}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{
		ServerRegions: map[string]string{},
		Groups:        map[int]*Group{1: {ID: 1, Name: "默认组"}, 2: {ID: 2, Name: "VIP"}},
		ServerGroups:  map[string]int{"g1": 2},
		Users:         map[int64]*User{},
		Rules:         map[int64]*Rule{},
	}
	a.hub = newHub(a)
	return a
}

// Each group's servers get the rules of their group only; a moved rule stays
// on the old group's servers during its grace time, unless its port is taken
// there; a rule waiting for its port runs nowhere new.
func TestRuleSetsPerGroup(t *testing.T) {
	a := groupsApp()
	s := a.store.snap
	now := time.Now()
	soon, gone := now.Add(time.Hour), now.Add(-time.Minute)
	s.Users[1] = &User{ID: 1, Email: "a@x.io", Group: 1}
	s.Users[2] = &User{ID: 2, Email: "b@x.io", Group: 2}
	s.Users[3] = &User{ID: 3, Email: "c@x.io", Group: 2}
	s.Users[4] = &User{ID: 4, Email: "d@x.io", Group: 2}
	s.Users[5] = &User{ID: 5, Email: "e@x.io", Group: 2}
	s.Rules[10] = &Rule{ID: 10, UserID: 1, Port: 1000, Enabled: true, Group: 1}
	s.Rules[20] = &Rule{ID: 20, UserID: 2, Port: 1000, Enabled: true, Group: 2} // same port, other group
	// Moved from group 1 an hour ago: runs in both.
	s.Rules[30] = &Rule{ID: 30, UserID: 3, Port: 3000, Enabled: true, Group: 2, PrevGroup: 1, PrevUntil: &soon}
	// Moved, grace over: group 2 only.
	s.Rules[40] = &Rule{ID: 40, UserID: 4, Port: 4000, Enabled: true, Group: 2, PrevGroup: 1, PrevUntil: &gone}
	// Moved, but port 1000 is taken in group 2: waits there, keeps running in
	// group 1 only if the port is free there (rule 10 has it: not at all).
	s.Rules[50] = &Rule{ID: 50, UserID: 5, Port: 1000, Enabled: true, Group: 2, PortConflict: true, PrevGroup: 1, PrevUntil: &soon}
	a.hub.rebuild()
	ids := func(pl string) []int64 {
		t.Helper()
		rs := a.hub.sets[pl]
		if rs == nil {
			t.Fatalf("no set for %s", pl)
		}
		out := []int64{}
		for _, r := range rs.set.Rules {
			out = append(out, r.ID)
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return out
	}
	if got := ids("1:hk"); !reflect.DeepEqual(got, []int64{10, 30}) {
		t.Fatalf("group 1: %v", got)
	}
	if got := ids("2:hk"); !reflect.DeepEqual(got, []int64{20, 30, 40}) {
		t.Fatalf("group 2: %v", got)
	}
	if got := ids("2:jp"); len(got) != 0 {
		t.Fatalf("group 2 jp: %v", got)
	}
	// A server's place: its group (default unless set) and region.
	if got := a.hub.placeOf("g1", "hk"); got != "2:hk" {
		t.Fatalf("placeOf g1 = %s", got)
	}
	if got := a.hub.placeOf("h1", "jp"); got != "1:jp" {
		t.Fatalf("placeOf h1 = %s", got)
	}
	// A server of a group that was deleted is in the default group.
	s.ServerGroups["old"] = 9
	if got := a.hub.groupOf("old"); got != defaultGroup {
		t.Fatalf("groupOf old = %d", got)
	}
	// Rule 20's port frees up in group 1 if rule 10 goes: rule 50's grace
	// copy may then run there.
	delete(s.Rules, 10)
	a.hub.rebuild()
	if got := ids("1:hk"); !reflect.DeepEqual(got, []int64{30, 50}) {
		t.Fatalf("group 1 after delete: %v", got)
	}
}

// An entry domain resolves only to the servers of its group.
func TestDNSGroups(t *testing.T) {
	cf := &fakeCF{}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	a := groupsApp()
	a.store.snap.Domains = []*Domain{
		{ID: 1, Name: "hk.example.com", Region: "hk", Group: 1},
		{ID: 2, Name: "vip.example.com", Region: "hk", Group: 2},
	}
	// Records already in the zone: the group's own v4- name gets its servers,
	// names the panel does not manage stay.
	cf.recs = append(cf.recs, cfRecord{ID: "o1", Type: "A", Name: "v4-hk.example.com", Content: "192.0.2.1"},
		cfRecord{ID: "o2", Type: "A", Name: "v4-other.example.com", Content: "198.51.100.1"},
		cfRecord{ID: "o3", Type: "A", Name: "www.hk.example.com", Content: "198.51.100.2"})
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	now := time.Now()
	a.hub.live["h1"] = &agentLive{rep: agentReport{ServerID: "h1", IPv4: "192.0.2.1", Region: "hk"}, at: now}
	a.hub.live["h2"] = &agentLive{rep: agentReport{ServerID: "h2", IPv4: "192.0.2.2", Region: "hk"}, at: now}
	a.hub.live["g1"] = &agentLive{rep: agentReport{ServerID: "g1", IPv4: "192.0.2.3", Region: "hk"}, at: now}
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
	check("hk.example.com", "192.0.2.1", "192.0.2.2")
	check("v4-hk.example.com", "192.0.2.1", "192.0.2.2")
	check("v4-other.example.com", "198.51.100.1")
	check("www.hk.example.com", "198.51.100.2")
	check("vip.example.com", "192.0.2.3")
	check("v4-vip.example.com", "192.0.2.3")

	// h2 moves to the VIP group.
	a.store.snap.ServerGroups["h2"] = 2
	if err := a.dns.round(ctx, false); err != nil {
		t.Fatal(err)
	}
	check("hk.example.com", "192.0.2.1")
	check("vip.example.com", "192.0.2.2", "192.0.2.3")

	// Entries for users: their group's domains and servers.
	ip4, _ := a.hub.liveIPsIn(2, "hk")
	if len(ip4) != 2 || !ip4["192.0.2.2"] || !ip4["192.0.2.3"] {
		t.Fatalf("liveIPsIn(2, hk) = %v", ip4)
	}
	if got := domainRegionsIn(a.store.snap, 2); !reflect.DeepEqual(got, []string{"hk"}) {
		t.Fatalf("domainRegionsIn 2 = %v", got)
	}
}

func TestMovedRegions(t *testing.T) {
	for _, c := range []struct{ have, offered, want []string }{
		{[]string{"hk", "jp"}, []string{"hk"}, []string{"hk"}},
		{[]string{"jp"}, []string{"hk", "sg"}, []string{"hk", "sg"}},
		{[]string{"jp"}, nil, []string{"jp"}},
	} {
		if got := movedRegions(c.have, c.offered); !reflect.DeepEqual(got, c.want) {
			t.Errorf("movedRegions(%v, %v) = %v, want %v", c.have, c.offered, got, c.want)
		}
	}
}

// Users see the servers of their own group on the monitor page; admins see
// every server, with its group.
func TestMonitorPerGroup(t *testing.T) {
	a := groupsApp()
	s := a.store.snap
	s.Users[1] = &User{ID: 1, Email: "u@x.io", Group: 2}
	s.Users[2] = &User{ID: 2, Email: "d@x.io", Group: 1}
	now := time.Now()
	a.hub.live["h1"] = &agentLive{rep: agentReport{ServerID: "h1", Name: "h1", IPv4: "192.0.2.1", Region: "hk"}, at: now}
	a.hub.live["g1"] = &agentLive{rep: agentReport{ServerID: "g1", Name: "g1", IPv4: "192.0.2.3", Region: "hk"}, at: now}
	names := func(u *authUser) []string {
		var out []string
		for _, x := range a.monitorView(context.Background(), u, false).Servers {
			out = append(out, x.Name+"/"+x.Group)
		}
		sort.Strings(out)
		return out
	}
	if got := names(&authUser{User: s.Users[1]}); !reflect.DeepEqual(got, []string{"g1/"}) {
		t.Fatalf("VIP user sees %v", got)
	}
	if got := names(&authUser{User: s.Users[2]}); !reflect.DeepEqual(got, []string{"h1/"}) {
		t.Fatalf("default user sees %v", got)
	}
	if got := names(&authUser{User: s.Users[2], Admin: true}); !reflect.DeepEqual(got, []string{"g1/VIP", "h1/默认组"}) {
		t.Fatalf("admin sees %v", got)
	}
}

// Each user's bandwidth: their rules added up over every online server.
func TestUserBandwidth(t *testing.T) {
	a := groupsApp()
	s := a.store.snap
	s.Rules[1] = &Rule{ID: 1, UserID: 10, Port: 1001}
	s.Rules[2] = &Rule{ID: 2, UserID: 10, Port: 1002}
	s.Rules[3] = &Rule{ID: 3, UserID: 20, Port: 1003}
	now := time.Now()
	a.hub.live["h1"] = &agentLive{rep: agentReport{ServerID: "h1", Rules: map[int64][2]uint64{1: {100, 1000}, 3: {5, 50}}}, at: now}
	a.hub.live["h2"] = &agentLive{rep: agentReport{ServerID: "h2", Rules: map[int64][2]uint64{2: {200, 2000}, 99: {1, 1}}}, at: now}
	// Offline: not counted.
	a.hub.live["h3"] = &agentLive{rep: agentReport{ServerID: "h3", Rules: map[int64][2]uint64{1: {7, 7}}}, at: now.Add(-time.Hour)}
	// The one-second reading wins over the report while it is fresh.
	a.hub.live["h2"].bw = &liveBW{at: now, s: liveSample{Rules: map[int64][2]uint64{2: {300, 3000}}}}
	got := a.userBandwidth()
	want := map[int64][2]uint64{10: {400, 4000}, 20: {5, 50}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// TestAdminServersOfflineRegion: an offline server whose agent config has a
// region (from its last report) shows that region as coming from its
// config, not as the default region.
func TestAdminServersOfflineRegion(t *testing.T) {
	a := groupsApp()
	a.shed = newShedTracker(a)
	a.hub.live["s1"] = &agentLive{rep: agentReport{ServerID: "s1", Name: "S1", Region: "jp"}, at: time.Now().Add(-10 * time.Minute)}
	a.hub.srv = []ServerRow{{ID: "s1", Name: "S1"}}
	w := httptest.NewRecorder()
	a.handleAdminServers(w, httptest.NewRequest("GET", "/api/admin/servers", nil), &authUser{User: &User{Email: "a@x.io"}, Admin: true})
	var rows []struct {
		ID           string `json:"id"`
		Online       bool   `json:"online"`
		Region       string `json:"region"`
		RegionSet    bool   `json:"region_set"`
		ConfigRegion string `json:"config_region"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Online || rows[0].Region != "jp" || rows[0].RegionSet || rows[0].ConfigRegion != "jp" {
		t.Fatalf("%s", w.Body)
	}
}
