package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTrafficTiers(t *testing.T) {
	a := &App{cfg: &Config{}}
	s := &Snapshot{Settings: map[string]string{"traffic_reset_fen_per_tb": "1500", "traffic_tiers": "10:1000, 5:1200,bad,1:100,7:x,30:1600"}}
	got := trafficTiers(s)
	if len(got) != 3 || got[0] != (trafficTier{5, 1200}) || got[1] != (trafficTier{10, 1000}) || got[2] != (trafficTier{30, 1600}) {
		t.Fatalf("tiers %+v", got)
	}
	for tb, want := range map[int]int{1: 1500, 4: 1500, 5: 1200, 9: 1200, 10: 1000, 30: 1000, 100: 1000} {
		if f := a.trafficFenPerTB(s, tb*1024); f != want {
			t.Errorf("%d TB: %d fen/TB, want %d", tb, f, want)
		}
	}
	if f := a.trafficFenPerTB(&Snapshot{Settings: map[string]string{}}, 50*1024); f != 0 {
		t.Fatalf("no settings: %d", f)
	}
}

// Until the administrator sets a per-TB price, metered traffic is not sold
// and a plan without its own reset price has no reset.
func TestNoPerTBPrice(t *testing.T) {
	a := &App{cfg: &Config{}}
	future := time.Now().Add(48 * time.Hour)
	monthly := &Plan{ID: 2, Ports: 2, PriceFen: 1200, TrafficGB: 1024}
	s := &Snapshot{
		Plans:    map[int]*Plan{2: monthly, 3: {ID: 3, Ports: 5, Metered: true, Active: true}},
		Settings: map[string]string{"traffic_tiers": "10:1000"},
		Users:    map[int64]*User{2: {ID: 2, Email: "m@example.com", PlanID: 2, PlanExpires: &future}, 5: {ID: 5, Email: "n@example.com"}},
	}
	if f := a.resetFenPerTB(s); f != 0 {
		t.Fatalf("per-TB price %d", f)
	}
	if _, _, err := a.resetPrice(s, s.Users[2], time.Now()); err == nil {
		t.Fatal("reset sold without a price")
	}
	if ti := a.trafficOf(s, s.Users[2], time.Now()); ti.ResetFen != 0 || ti.FenPerTB != 0 {
		t.Fatalf("traffic info %+v", ti)
	}
	if _, err := a.trafficCheck(s, &authUser{User: s.Users[5]}, 1024); err == nil {
		t.Fatal("metered traffic sold without a price")
	}
	// A plan's own reset price works without the per-TB price.
	monthly.ResetFen = 900
	if fen, _, err := a.resetPrice(s, s.Users[2], time.Now()); err != nil || fen != 900 {
		t.Fatalf("own reset price %d %v", fen, err)
	}
	s.Settings["traffic_reset_fen_per_tb"] = "1500"
	if _, err := a.trafficCheck(s, &authUser{User: s.Users[5]}, 1024); err != nil {
		t.Fatalf("metered traffic with a price: %v", err)
	}
}

// Traffic in half-TB steps: 512 GB is half the price of a TB, and the bulk
// price applies once the amount reaches it.
func TestTrafficFenHalfTB(t *testing.T) {
	a := &App{cfg: &Config{}}
	s := &Snapshot{Settings: map[string]string{"traffic_reset_fen_per_tb": "1500", "traffic_tiers": "10:1200,30:1000"}}
	for gb, want := range map[int]int{512: 750, 1024: 1500, 1536: 2250, 3 * 1024: 4500, 9*1024 + 512: 14250, 10 * 1024: 12000, 30 * 1024: 30000} {
		if f := a.trafficFen(s, gb); f != want {
			t.Errorf("%d GB: %d fen, want %d", gb, f, want)
		}
	}
	// A per-TB price that does not halve evenly rounds up to the fen.
	s.Settings["traffic_reset_fen_per_tb"] = "1501"
	if f := a.trafficFen(s, 512); f != 751 {
		t.Fatalf("odd price: %d", f)
	}
	if l := tbLabel(512); l != "0.5 TB" {
		t.Fatalf("label %q", l)
	}
	if l := tbLabel(3072); l != "3 TB" {
		t.Fatalf("label %q", l)
	}
}

func TestEncodeTiers(t *testing.T) {
	v, err := encodeTiers([]trafficTier{{10, 1000}, {5, 1200}})
	if err != nil || v != "5:1200,10:1000" {
		t.Fatalf("%q %v", v, err)
	}
	if v, err := encodeTiers(nil); err != nil || v != "" {
		t.Fatalf("empty: %q %v", v, err)
	}
	for _, bad := range [][]trafficTier{{{1, 1000}}, {{101, 1000}}, {{5, 0}}, {{5, 1000}, {5, 900}}, make([]trafficTier, 9)} {
		if _, err := encodeTiers(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestPlanResetFen(t *testing.T) {
	a := &App{cfg: &Config{}}
	s := &Snapshot{Settings: map[string]string{"traffic_reset_fen_per_tb": "1500"}}
	if f := a.planResetFen(s, &Plan{TrafficGB: 4 * 1024}); f != 6000 {
		t.Fatalf("formula: %d", f)
	}
	if f := a.planResetFen(s, &Plan{TrafficGB: 4*1024 + 1}); f != 7500 {
		t.Fatalf("rounded up: %d", f)
	}
	if f := a.planResetFen(s, &Plan{TrafficGB: 4 * 1024, ResetFen: 3000}); f != 3000 {
		t.Fatalf("own price: %d", f)
	}
}

// A capped user's rules share one limiter at the cap; other rules keep
// their own.
func TestGostUserCapLimiter(t *testing.T) {
	cfg := &Config{HealthPort: 9999}
	ag := &Agent{cfg: cfg}
	ag.targets = newTargetResolver(ag)
	ag.set = &agentRuleSet{Rules: []agentRule{
		{ID: 1, UserID: 7, Port: 10001, RateMbps: 50, Cap: 50},
		{ID: 2, UserID: 7, Port: 10002, RateMbps: 30, Cap: 50},
		{ID: 3, UserID: 8, Port: 10003, RateMbps: 100},
	}}
	for id := int64(1); id <= 3; id++ {
		ag.targets.addr[id] = []resolvedTarget{{Addr: "1.2.3.4:80"}}
	}
	g := newGost(ag)
	svcs, lims := g.desired()
	for _, name := range []string{"r1-tcp", "r1-udp", "r2-tcp", "r2-udp"} {
		if svcs[name].Limiter != "lim-u7" {
			t.Fatalf("%s uses %q", name, svcs[name].Limiter)
		}
	}
	if svcs["r3-tcp"].Limiter != "lim-r3" {
		t.Fatalf("uncapped rule uses %q", svcs["r3-tcp"].Limiter)
	}
	if l := lims["lim-u7"]; strings.Join(l.Limits, "") != "$ 6250000B 6250000B" {
		t.Fatalf("user limiter %+v", l)
	}
	if _, ok := lims["lim-r1"]; ok {
		t.Fatal("capped rule kept its own limiter")
	}
	if len(lims) != 2 {
		t.Fatalf("limiters %v", lims)
	}

	// UDP listeners sized for 2 Gbps, as strings (gost reads JSON numbers
	// as 0), and the same after the round trip through gost's API, so the
	// agent does not recreate them every time.
	udp := svcs["r3-udp"]
	md, _ := udp.Listener["metadata"].(map[string]any)
	if md["keepalive"] != "true" || md["readQueueSize"] != "4096" || md["backlog"] != "512" || md["ttl"] != "60s" {
		t.Fatalf("udp listener %v", udp.Listener)
	}
	if _, ok := svcs["r3-tcp"].Listener["metadata"]; ok {
		t.Fatal("tcp listener got the udp settings")
	}
	b, _ := json.Marshal(udp)
	var back gostService
	if err := json.Unmarshal(b, &back); err != nil || !sameService(back, udp) {
		t.Fatalf("udp service changes after a round trip: %v", err)
	}
}

// The panel sends a capped user's rules with the cap.
func TestHubSendsPlanCap(t *testing.T) {
	a := groupsApp()
	s := a.store.snap
	exp := time.Now().Add(24 * time.Hour)
	s.Plans = map[int]*Plan{1: {ID: 1, Name: "限速50", Ports: 10, RateCapMbps: 50, Active: true}, 2: {ID: 2, Name: "包月", Ports: 10, Active: true}}
	s.Users[1] = &User{ID: 1, Email: "u1@x.io", Group: 1, PlanID: 1, PlanExpires: &exp}
	s.Users[2] = &User{ID: 2, Email: "u2@x.io", Group: 1, PlanID: 2, PlanExpires: &exp}
	s.Users[3] = &User{ID: 3, Email: "a@x.io", Group: 1, PlanID: 1, PlanExpires: &exp} // administrator
	s.Rules[10] = &Rule{ID: 10, UserID: 1, Port: 1000, Enabled: true, Group: 1, RateMbps: 5000}
	s.Rules[11] = &Rule{ID: 11, UserID: 1, Port: 1001, Enabled: true, Group: 1, RateMbps: 20}
	s.Rules[20] = &Rule{ID: 20, UserID: 2, Port: 2000, Enabled: true, Group: 1, RateMbps: 5000}
	s.Rules[30] = &Rule{ID: 30, UserID: 3, Port: 3000, Enabled: true, Group: 1, RateMbps: 5000}
	// An administrator's limit for one user wins over the plan (and also
	// applies to an administrator account).
	forty, none := 40, 0
	s.Users[2].RateCapOverride = &forty
	s.Users[3].RateCapOverride = &none
	s.Rules[21] = &Rule{ID: 21, UserID: 2, Port: 2001, Enabled: true, Group: 1, RateMbps: 10}
	a.hub.rebuild()
	got := map[int64]agentRule{}
	for _, r := range a.hub.sets["1:hk"].set.Rules {
		got[r.ID] = r
	}
	want := map[int64][2]int{10: {5000, 50}, 11: {20, 50}, 20: {5000, 40}, 21: {10, 40}, 30: {5000, 0}}
	for id, w := range want {
		r, ok := got[id]
		if !ok {
			t.Fatalf("rule %d not sent: %v", id, got)
		}
		if r.RateMbps != w[0] || r.Cap != w[1] {
			t.Errorf("rule %d: rate %d cap %d, want %v", id, r.RateMbps, r.Cap, w)
		}
	}
}
