package app

import (
	"context"
	"encoding/json"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNewExpiry(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	std := &Plan{ID: 3, PriceFen: 1800}
	pro := &Plan{ID: 4, PriceFen: 3000}
	in10 := now.Add(10 * 24 * time.Hour)

	// New buyer: now + months.
	if got, _ := newExpiry(planState{}, std, 1, now); !got.Equal(now.AddDate(0, 1, 0)) {
		t.Fatalf("new: %v", got)
	}
	// Renewal of the same plan extends from the current expiry.
	if got, _ := newExpiry(planState{PlanID: 3, Expires: &in10, OldPrice: 1800}, std, 3, now); !got.Equal(in10.AddDate(0, 3, 0)) {
		t.Fatalf("renew: %v", got)
	}
	// Change: 10 days of ¥18 = ¥6 → 6 days of ¥30.
	got, credit := newExpiry(planState{PlanID: 3, Expires: &in10, OldPrice: 1800}, pro, 1, now)
	if credit != 6*24*time.Hour || !got.Equal(now.Add(6*24*time.Hour).AddDate(0, 1, 0)) {
		t.Fatalf("change: %v credit %v", got, credit)
	}
	// Expired plan gives no credit.
	past := now.Add(-time.Hour)
	if got, _ := newExpiry(planState{PlanID: 3, Expires: &past, OldPrice: 1800}, pro, 1, now); !got.Equal(now.AddDate(0, 1, 0)) {
		t.Fatalf("expired: %v", got)
	}
}

func TestEpaySignVerify(t *testing.T) {
	v := url.Values{"pid": {"1001"}, "money": {"18.00"}, "out_trade_no": {"RP1"}, "empty": {""}}
	v.Set("sign", epaySign(v, "k"))
	v.Set("sign_type", "MD5")
	if !epayVerify(v, "k") {
		t.Fatal("valid signature rejected")
	}
	v.Set("money", "0.01")
	if epayVerify(v, "k") {
		t.Fatal("tampered amount accepted")
	}
}

func TestParseMoney(t *testing.T) {
	for in, want := range map[string]int{"18": 1800, "18.5": 1850, "18.05": 1805, "0.01": 1} {
		if got, ok := parseMoney(in); !ok || got != want {
			t.Errorf("%s → %d %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "1e3", "-1", "1.234", "abc", ".5"} {
		if _, ok := parseMoney(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCheckoutCashier(t *testing.T) {
	a := &App{cfg: &Config{Domain: "panel.example.com"}}
	cfg := &epayConfig{Gateway: "https://pay.example.com", PID: "1001", Key: "secret-key"}
	co, err := a.checkout(context.Background(), cfg, "20261206001", "月付 · 1 个月", 1200, "alipay", "198.51.100.7")
	if err != nil || co.QRImage != "" || co.PayType != "alipay" || co.AmountFen != 1200 {
		t.Fatalf("checkout %+v %v", co, err)
	}
	u, err := url.Parse(co.Cashier)
	if err != nil || u.Scheme != "https" || u.Host != "pay.example.com" || u.Path != "/submit.php" {
		t.Fatalf("cashier %q", co.Cashier)
	}
	q := u.Query()
	want := map[string]string{"pid": "1001", "type": "alipay", "out_trade_no": "20261206001", "money": "12.00", "name": "月付 · 1 个月",
		"notify_url": "https://panel.example.com/pay/notify", "return_url": "https://panel.example.com/pay/return", "sign_type": "MD5"}
	for k, v := range want {
		if q.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, q.Get(k), v)
		}
	}
	if q.Has("clientip") || q.Has("device") {
		t.Errorf("mapi-only fields on the cashier link: %v", q)
	}
	if !epayVerify(q, cfg.Key) {
		t.Fatal("cashier link signature does not verify")
	}
}

func TestEffectiveRules(t *testing.T) {
	now := time.Now()
	future, past := now.Add(time.Hour), now.Add(-time.Hour)
	a := &App{cfg: &Config{AdminEmails: []string{"boss@x.io"}}}
	s := &Snapshot{
		Plans: map[int]*Plan{2: {ID: 2, Ports: 2}},
		Users: map[int64]*User{
			1: {ID: 1, Email: "boss@x.io"},
			2: {ID: 2, Email: "paid@x.io", PlanID: 2, PlanExpires: &future},
			3: {ID: 3, Email: "late@x.io", PlanID: 2, PlanExpires: &past},
			4: {ID: 4, Email: "off@x.io", PlanID: 2, PlanExpires: &future, Disabled: true},
		},
		Rules: map[int64]*Rule{
			10: {ID: 10, UserID: 1, Enabled: true},
			20: {ID: 20, UserID: 2, Enabled: true}, 21: {ID: 21, UserID: 2, Enabled: false}, 22: {ID: 22, UserID: 2, Enabled: true},
			30: {ID: 30, UserID: 3, Enabled: true},
			40: {ID: 40, UserID: 4, Enabled: true},
		},
	}
	got := map[int64]bool{}
	for _, r := range a.EffectiveRules(s, now) {
		got[r.ID] = true
	}
	// Admin: all. Paid user with 2 ports: first two rules count (21 paused), 22 over quota. Expired and disabled: none.
	want := map[int64]bool{10: true, 20: true}
	if len(got) != len(want) || !got[10] || !got[20] {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestParseRuleSvc(t *testing.T) {
	if id, ok := parseRuleSvc("r42-udp"); !ok || id != 42 {
		t.Fatal("r42-udp")
	}
	for _, bad := range []string{"health", "r-tcp", "rx-tcp", "r1-http", "lim-r1"} {
		if _, ok := parseRuleSvc(bad); ok {
			t.Errorf("%s parsed", bad)
		}
	}
	if l := limitFor(1000); l[0] != "$ 125000000B 125000000B" {
		t.Fatal(l)
	}
}

func TestTrafficQuota(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	future := now.Add(24 * time.Hour)
	month := monthKey(now)
	a := &App{cfg: &Config{AdminEmails: []string{"boss@x.io"}}}
	a.traffic = newTrafficGuard(a)
	a.traffic.month = month
	plan := &Plan{ID: 2, Ports: 2, PriceFen: 1200, TrafficGB: 1024}
	s := &Snapshot{
		Plans:    map[int]*Plan{2: plan},
		Settings: map[string]string{"traffic_reset_fen_per_tb": "1000"},
		Users: map[int64]*User{
			1: {ID: 1, Email: "boss@x.io"},
			2: {ID: 2, Email: "full@x.io", PlanID: 2, PlanExpires: &future},
			3: {ID: 3, Email: "reset@x.io", PlanID: 2, PlanExpires: &future, TrafficBase: 1024 * gib, TrafficMonth: month},
			4: {ID: 4, Email: "oldreset@x.io", PlanID: 2, PlanExpires: &future, TrafficBase: 1024 * gib, TrafficMonth: "2026-11"},
		},
		Rules: map[int64]*Rule{
			10: {ID: 10, UserID: 1, Enabled: true}, 20: {ID: 20, UserID: 2, Enabled: true},
			30: {ID: 30, UserID: 3, Enabled: true}, 40: {ID: 40, UserID: 4, Enabled: true},
		},
	}
	a.traffic.sums = map[int64]uint64{1: 5000 * gib, 2: 1024 * gib, 3: 1500 * gib, 4: 1100 * gib}
	got := map[int64]bool{}
	for _, r := range a.EffectiveRules(s, now) {
		got[r.ID] = true
	}
	// Admin: unlimited. 2: exactly at quota → stopped. 3: reset this month, 476 GB used → runs.
	// 4: reset was last month, so it does not count → over.
	if !got[10] || got[20] || !got[30] || got[40] {
		t.Fatalf("effective %v", got)
	}
	if u := a.traffic.used(s.Users[3], now); u != 476*gib {
		t.Fatalf("used after reset %d", u/gib)
	}
	// 1 TB quota at ¥10/TB; a 1.5 TB quota rounds up to 2 TB.
	if fen, _, err := a.resetPrice(s, s.Users[2], now); err != nil || fen != 1000 {
		t.Fatalf("reset price %d %v", fen, err)
	}
	plan.TrafficGB = 1536
	if fen, _, _ := a.resetPrice(s, s.Users[2], now); fen != 2000 {
		t.Fatalf("rounded price %d", fen)
	}
	if _, _, err := a.resetPrice(s, s.Users[1], now); err == nil {
		t.Fatal("admin can buy a reset")
	}
	// Months follow Hong Kong time: 2026-11-30 17:00 UTC is already December there.
	if m := monthKey(time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)); m != "2026-12" {
		t.Fatalf("month %s", m)
	}
	if n := nextMonthStart(now); !n.Equal(time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("next month %v", n)
	}
}

func TestPlanOfMetered(t *testing.T) {
	now := time.Now()
	later, earlier := now.Add(24*time.Hour), now.Add(-24*time.Hour)
	s := &Snapshot{Plans: map[int]*Plan{
		5: {ID: 5, Name: "包月", Ports: 10, PriceFen: 3000, TrafficGB: 1024},
		7: {ID: 7, Name: "按流量", Ports: 100, Metered: true},
	}}
	cases := []struct {
		name string
		u    User
		want int
	}{
		{"free", User{}, 0},
		{"monthly", User{PlanID: 5, PlanExpires: &later}, 5},
		{"expired, never bought", User{PlanID: 5, PlanExpires: &earlier}, 0},
		{"expired, bought traffic", User{PlanID: 5, PlanExpires: &earlier, MeterBought: 1}, 7},
		{"monthly wins over bought traffic", User{PlanID: 5, PlanExpires: &later, MeterBought: 1}, 5},
		{"metered plan id is not a monthly plan", User{PlanID: 7, PlanExpires: &later}, 0},
	}
	for _, c := range cases {
		got := 0
		if p := s.PlanOf(&c.u, now); p != nil {
			got = p.ID
		}
		if got != c.want {
			t.Errorf("%s: plan %d, want %d", c.name, got, c.want)
		}
	}
}

func TestParseTargets(t *testing.T) {
	ok := func(netip.Addr) string { return "" }
	got, err := parseTargets("1.1.1.1:1234\n\n [2001:4860::8888]:53 \r\nExample.COM.:443\n1.1.1.1:1234\n", ok)
	if err != nil {
		t.Fatal(err)
	}
	want := "1.1.1.1:1234\n[2001:4860::8888]:53\nexample.com:443"
	if joinTargets(got) != want {
		t.Fatalf("got %q", joinTargets(got))
	}
	if back := splitTargets(want); joinTargets(back) != want {
		t.Fatalf("round trip %q", joinTargets(back))
	}
	for _, bad := range []string{"", "1.1.1.1", "2001:4860::8888:53", "1.1.1.1:0", "bad_host:80", "1.1.1.1:70000"} {
		if _, err := parseTargets(bad, ok); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	many := strings.Repeat("1.1.1.1:1\n", 1)
	for i := 2; i <= maxTargets+1; i++ {
		many += "1.1.1.1:" + strconv.Itoa(i) + "\n"
	}
	if _, err := parseTargets(many, ok); err == nil {
		t.Error("too many targets accepted")
	}
	if _, err := parseTargets("10.0.0.1:80", func(netip.Addr) string { return "no" }); err == nil {
		t.Error("forbidden address accepted")
	}
}

func TestParseImport(t *testing.T) {
	text := "\ufeff日本#23456#1.2.3.4#443\n随机##[2001:db8::1]#80\n// comment\n\n" +
		`{"name":"多目标","listen_port":0,"dest":["1.1.1.1:1","example.com:2"],"proxy_protocol":2,"proxy_protocol_udp":true,"balance":"fifo","rate_mbps":50,"enabled":false}` + "\n" +
		`{"name":"别家","listen_port":30000,"targets":"8.8.8.8:53","lb":"failover","send_pp":1,"paused":true}` + "\n" +
		"bad line\n"
	lines, err := parseImport(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 5 {
		t.Fatalf("%d lines", len(lines))
	}
	l := lines[0].in
	if lines[0].n != 1 || l.Port != 23456 || l.Targets != "1.2.3.4:443" || l.Remark != "日本" || !*l.Enabled || *l.Balance != "rand" || *l.ProxyProtocol != 0 {
		t.Errorf("old format: %+v", lines[0])
	}
	if l := lines[1].in; l.Port != 0 || l.Targets != "[2001:db8::1]:80" {
		t.Errorf("random port: %+v", l)
	}
	if l := lines[2].in; lines[2].n != 5 || l.Targets != "1.1.1.1:1\nexample.com:2" || *l.Balance != "fifo" || *l.ProxyProtocol != ppV2UDP || l.RateMbps != 50 || *l.Enabled {
		t.Errorf("json: %+v", l)
	}
	if l := lines[3].in; l.Targets != "8.8.8.8:53" || *l.Balance != "fifo" || *l.ProxyProtocol != 1 || *l.Enabled {
		t.Errorf("other panel: %+v", l)
	}
	if lines[4].err == nil {
		t.Error("bad line accepted")
	}
	// Export then import gives the same rule back.
	r := &Rule{Port: 31000, Remark: "x", Targets: []Target{{"1.1.1.1", 1}, {"2001:db8::1", 2}}, Balance: "fifo", ProxyProtocol: ppV2UDP, RateMbps: 10, Regions: []string{"hk"}}
	b, _ := json.Marshal(exportRule(r))
	back, err := parseImport(string(b))
	if err != nil {
		t.Fatal(err)
	}
	in := back[0].in
	if in.Port != 31000 || in.Targets != "1.1.1.1:1\n[2001:db8::1]:2" || *in.Balance != "fifo" || *in.ProxyProtocol != ppV2UDP || *in.Enabled {
		t.Errorf("round trip: %s → %+v", b, in)
	}
}

func TestForwarderHash(t *testing.T) {
	fw := forwarderFor([]string{"1.1.1.1:1", "2.2.2.2:2"}, balanceHash)
	if fw.Selector == nil || fw.Selector.Strategy != "hash" {
		t.Fatalf("hash selector: %+v", fw.Selector)
	}
	if fw := forwarderFor([]string{"1.1.1.1:1", "2.2.2.2:2"}, "bogus"); fw.Selector.Strategy != balanceRandom {
		t.Fatalf("unknown balance should be random: %+v", fw.Selector)
	}
	if !validBalance("hash") {
		t.Fatal("hash should be valid")
	}
	lines, err := parseImport(`{"name":"a","listen_port":0,"dest":["1.1.1.1:1","2.2.2.2:2"],"lb":"iphash"}` + "\n" + `{"name":"b","listen_port":0,"dest":["1.1.1.1:1"],"balance":"hash"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if *l.in.Balance != balanceHash {
			t.Fatalf("line %d balance %q", l.n, *l.in.Balance)
		}
	}
}

// Entry domains and server IPs: only for administrators and users who can
// forward now (a paid-up plan with traffic left).
func TestCanSeeEntries(t *testing.T) {
	now := time.Now()
	later, earlier := now.Add(24*time.Hour), now.Add(-24*time.Hour)
	month := monthKey(now)
	a := &App{cfg: &Config{AdminEmails: []string{"boss@x.io"}}}
	a.traffic = newTrafficGuard(a)
	a.traffic.month = month
	s := &Snapshot{
		Plans: map[int]*Plan{2: {ID: 2, Ports: 2, TrafficGB: 1024}, 7: {ID: 7, Ports: 200, Metered: true}},
		Users: map[int64]*User{
			1: {ID: 1, Email: "boss@x.io"},
			2: {ID: 2, Email: "new@x.io"},
			3: {ID: 3, Email: "paid@x.io", PlanID: 2, PlanExpires: &later},
			4: {ID: 4, Email: "expired@x.io", PlanID: 2, PlanExpires: &earlier},
			5: {ID: 5, Email: "usedup@x.io", PlanID: 2, PlanExpires: &later},
			6: {ID: 6, Email: "meter@x.io", MeterBought: 1024 * gib, MeterLeft: int64(10 * gib)},
			7: {ID: 7, Email: "meterout@x.io", MeterBought: 1024 * gib, MeterLeft: 0},
		},
		// The expired user still has a rule: a rule alone does not show entries.
		Rules: map[int64]*Rule{40: {ID: 40, UserID: 4, Enabled: true}},
	}
	a.traffic.sums = map[int64]uint64{3: 10 * gib, 5: 1024 * gib}
	want := map[int64]bool{1: true, 2: false, 3: true, 4: false, 5: false, 6: true, 7: false}
	for id, ok := range want {
		u := &authUser{User: s.Users[id], Admin: id == 1}
		if got := a.canSeeEntries(s, u); got != ok {
			t.Errorf("user %d (%s): see entries %v, want %v", id, s.Users[id].Email, got, ok)
		}
	}
}
