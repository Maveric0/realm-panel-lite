package app

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestPricingMySQL: plans keep a speed cap and their own reset price, the
// settings keep bulk prices, and users see both. Needs REALM_TEST_MYSQL /
// REALM_TEST_DB like TestTGFlowMySQL.
func TestPricingMySQL(t *testing.T) {
	addr, dbName := os.Getenv("REALM_TEST_MYSQL"), os.Getenv("REALM_TEST_DB")
	if addr == "" || dbName == "" {
		t.Skip("REALM_TEST_MYSQL / REALM_TEST_DB not set")
	}
	cfg := &Config{StateDir: t.TempDir(), Domain: "panel.test", AdminEmails: []string{"admin@x.test"}}
	cfg.DB.Plain, cfg.DB.User, cfg.DB.Name = addr, "root", dbName
	cfg.secret = bytes.Repeat([]byte{7}, 32)
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.store.run(ctx)
	if err := migrate(ctx, a.db); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM users`, `DELETE FROM settings WHERE k IN ('traffic_tiers','traffic_reset_fen_per_tb')`, `DELETE FROM plans WHERE name='限速50'`, `DELETE FROM plans WHERE name='包月'`} {
		if _, err := a.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	a.db.Exec(`INSERT INTO users (email, pass_hash, created_at) VALUES ('admin@x.test', 'x', UTC_TIMESTAMP())`)
	if err := a.store.loadDB(ctx); err != nil {
		t.Fatal(err)
	}
	admin := &authUser{User: a.store.Get().UserByEmail("admin@x.test"), Admin: true}

	save := func(id int, body string) int {
		t.Helper()
		path := "/api/admin/plans"
		if id > 0 {
			path += "/" + strconv.Itoa(id)
		}
		r := httptest.NewRequest("PUT", path, bytes.NewReader([]byte(body)))
		if id > 0 {
			r.SetPathValue("id", strconv.Itoa(id))
		}
		w := httptest.NewRecorder()
		a.handleAdminPlanSave(w, r, admin)
		return w.Code
	}
	// Unlimited traffic with a cap; a reset price on it is dropped.
	if c := save(0, `{"name":"限速50","ports":10,"price_fen":20000,"sort":60,"active":true,"traffic_gb":0,"rate_cap_mbps":50,"reset_fen":999}`); c != 200 {
		t.Fatalf("new capped plan: %d", c)
	}
	if c := save(0, `{"name":"太快","ports":10,"price_fen":1,"sort":1,"active":true,"traffic_gb":0,"rate_cap_mbps":6000}`); c != 400 {
		t.Fatalf("cap over the maximum: %d", c)
	}
	var capID, monthlyID, cap, reset, gb int
	a.db.QueryRow(`SELECT id, rate_cap_mbps, reset_fen, traffic_gb FROM plans WHERE name='限速50'`).Scan(&capID, &cap, &reset, &gb)
	if cap != 50 || reset != 0 || gb != 0 {
		t.Fatalf("stored cap %d reset %d gb %d", cap, reset, gb)
	}
	if c := save(0, `{"name":"包月","ports":10,"price_fen":3000,"sort":40,"active":true,"traffic_gb":5120,"reset_fen":3000}`); c != 200 {
		t.Fatalf("monthly plan with its own reset price: %d", c)
	}
	a.db.QueryRow(`SELECT id FROM plans WHERE name='包月'`).Scan(&monthlyID)

	// The metered plan goes on sale only once the per-TB price is set.
	var meteredID int
	a.db.QueryRow(`SELECT id FROM plans WHERE metered=1`).Scan(&meteredID)
	const meteredOn = `{"name":"按流量","ports":100,"sort":50,"active":true,"metered":true}`
	if c := save(meteredID, meteredOn); c != 400 {
		t.Fatalf("metered plan on sale without a per-TB price: %d", c)
	}

	// Bulk prices through the settings.
	r := httptest.NewRequest("PUT", "/api/admin/settings", bytes.NewReader([]byte(`{"traffic_reset_fen_per_tb":1500,"traffic_tiers":[{"min_tb":10,"fen_per_tb":1000},{"min_tb":5,"fen_per_tb":1200}]}`)))
	w := httptest.NewRecorder()
	a.handleAdminSettingsSave(w, r, admin)
	if w.Code != 200 {
		t.Fatalf("settings: %d %s", w.Code, w.Body.String())
	}
	r = httptest.NewRequest("PUT", "/api/admin/settings", bytes.NewReader([]byte(`{"traffic_tiers":[{"min_tb":1,"fen_per_tb":1000}]}`)))
	w = httptest.NewRecorder()
	a.handleAdminSettingsSave(w, r, admin)
	if w.Code != 400 {
		t.Fatalf("bad tier accepted: %d", w.Code)
	}

	if err := a.store.loadDB(ctx); err != nil {
		t.Fatal(err)
	}
	s := a.store.Get()
	if p := s.Plans[capID]; p == nil || p.RateCapMbps != 50 {
		t.Fatalf("loaded capped plan %+v", p)
	}
	if f := a.planResetFen(s, s.Plans[monthlyID]); f != 3000 {
		t.Fatalf("monthly reset %d", f)
	}
	if f := a.trafficFenPerTB(s, 7*1024); f != 1200 {
		t.Fatalf("7 TB at %d fen/TB", f)
	}

	// A user on the capped plan sees the cap and no reset; on 包月 the reset.
	exp := time.Now().Add(48 * time.Hour)
	u := &User{ID: 99, Email: "bob@x.test", PlanID: capID, PlanExpires: &exp}
	ti := a.trafficOf(s, u, time.Now())
	if ti.RateCap != 50 || ti.ResetFen != 0 || ti.Quota != 0 || len(ti.Tiers) != 2 {
		t.Fatalf("capped user sees %+v", ti)
	}
	u.PlanID = monthlyID
	if ti := a.trafficOf(s, u, time.Now()); ti.RateCap != 0 || ti.ResetFen != 3000 {
		t.Fatalf("monthly user sees cap %d reset %d", ti.RateCap, ti.ResetFen)
	}

	// Half a TB: the order pays out 512 GB.
	a.db.Exec(`INSERT INTO users (email, pass_hash, created_at) VALUES ('carol@x.test', 'x', UTC_TIMESTAMP())`)
	a.store.loadDB(ctx)
	carol := a.store.Get().UserByEmail("carol@x.test")
	const oid = "RP20261208000000aaaaaab1"
	a.db.Exec(`DELETE FROM orders WHERE id=?`, oid)
	if _, err := a.db.Exec(`INSERT INTO orders (id, user_id, plan_id, months, amount_fen, status, pay_type, created_at, kind, gb) VALUES (?,?,?,0,750,'pending','alipay',UTC_TIMESTAMP(),'traffic',512)`, oid, carol.ID, meteredID); err != nil {
		t.Fatal(err)
	}
	if err := a.creditOrder(ctx, oid, "T-half", 750, true); err != nil {
		t.Fatal(err)
	}
	var bought uint64
	a.db.QueryRow(`SELECT meter_bought FROM users WHERE id=?`, carol.ID).Scan(&bought)
	if bought != 512*gib {
		t.Fatalf("bought %d bytes, want 512 GiB", bought)
	}
	if o, err := a.loadOrder(ctx, oid, admin); err != nil || o.GB != 512 {
		t.Fatalf("loaded order %+v %v", o, err)
	}

	// An administrator limits one user; "" goes back to the plan.
	setCap := func(v string) int {
		r := httptest.NewRequest("PUT", "/api/admin/users/x", bytes.NewReader([]byte(`{"rate_cap":"`+v+`"}`)))
		r.SetPathValue("id", strconv.FormatInt(carol.ID, 10))
		w := httptest.NewRecorder()
		a.handleAdminUserUpdate(w, r, admin)
		return w.Code
	}
	if c := setCap("30"); c != 200 {
		t.Fatalf("set cap: %d", c)
	}
	if c := setCap("9999"); c != 400 {
		t.Fatalf("cap too big: %d", c)
	}
	a.store.loadDB(ctx)
	if c := a.store.Get().RateCap(a.store.Get().Users[carol.ID], time.Now(), false); c != 30 {
		t.Fatalf("user cap %d", c)
	}
	setCap("")
	a.store.loadDB(ctx)
	if u := a.store.Get().Users[carol.ID]; u.RateCapOverride != nil {
		t.Fatalf("cap not cleared: %v", *u.RateCapOverride)
	}

	// The public plan list and the landing page show them, the metered plan
	// once it is on sale.
	if c := save(meteredID, meteredOn); c != 200 {
		t.Fatalf("metered plan on sale: %d", c)
	}
	if err := a.store.loadDB(ctx); err != nil {
		t.Fatal(err)
	}
	page := httptest.NewRecorder()
	a.handleLanding(page, httptest.NewRequest("GET", "/", nil))
	body := page.Body.String()
	// 按流量 comes first.
	if i, j := strings.Index(body, `<h3 class="price-name">按流量</h3>`), strings.Index(body, `<h3 class="price-name">包月</h3>`); i < 0 || j < 0 || i > j {
		t.Errorf("按流量 card at %d, 包月 at %d", i, j)
	}
	for _, want := range []string{"限速50", "<span class=\"num\">50</span> Mbps", "5</span> TB 起", "¥12</span>/TB", "¥30</span>/次"} {
		if !bytes.Contains([]byte(body), []byte(want)) {
			t.Errorf("landing page lacks %q", want)
		}
	}
}
