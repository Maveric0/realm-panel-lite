package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// TestOrderCancelAndManualPayMySQL: unpaid orders are cancelled after
// orderPayWindow, money arriving later still pays them, and an
// administrator can mark an order paid. Needs REALM_TEST_MYSQL /
// REALM_TEST_DB like TestTGFlowMySQL.
func TestOrderCancelAndManualPayMySQL(t *testing.T) {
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
	for _, q := range []string{`DELETE FROM orders`, `DELETE FROM usdt_payments`, `DELETE FROM users`} {
		if _, err := a.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []string{"bob@x.test", "admin@x.test"} {
		a.db.Exec(`INSERT INTO users (email, pass_hash, created_at) VALUES (?, 'x', UTC_TIMESTAMP())`, e)
	}
	if _, err := a.db.Exec(`DELETE FROM plans WHERE name='包月'`); err != nil {
		t.Fatal(err)
	}
	res, err := a.db.Exec(`INSERT INTO plans (name, ports, price_fen, sort, active, traffic_gb) VALUES ('包月', 10, 3000, 40, 1, 1024)`)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	planID := int(pid)
	if err := a.store.loadDB(ctx); err != nil {
		t.Fatal(err)
	}
	bob := &authUser{User: a.store.Get().UserByEmail("bob@x.test")}
	admin := &authUser{User: a.store.Get().UserByEmail("admin@x.test"), Admin: true}

	now := time.Now().UTC().Truncate(time.Second)
	order := func(id string, age time.Duration, usdtMicro int64) {
		t.Helper()
		created := now.Add(-age)
		if _, err := a.db.Exec(`INSERT INTO orders (id, user_id, plan_id, months, amount_fen, status, pay_type, created_at, usdt_chain, usdt_micro, usdt_expires)
			VALUES (?,?,?,1,3000,'pending',?,?,?,?,?)`, id, bob.ID, planID, map[bool]string{true: "usdt_bsc", false: "alipay"}[usdtMicro > 0], created,
			map[bool]string{true: "bsc", false: ""}[usdtMicro > 0], usdtMicro, created.Add(orderPayWindow)); err != nil {
			t.Fatal(err)
		}
	}
	status := func(id string) (st, trade string) {
		a.db.QueryRow(`SELECT status, trade_no FROM orders WHERE id=?`, id).Scan(&st, &trade)
		return
	}
	const (
		old    = "RP20261207000000aaaaaaa1"
		fresh  = "RP20261207000000aaaaaaa2"
		oldUSD = "RP20261207000000aaaaaaa3"
	)
	order(old, 11*time.Minute, 0)
	order(fresh, 2*time.Minute, 0)
	order(oldUSD, 11*time.Minute, 11000100)

	if n := a.cancelOrdersOnce(ctx); n != 2 {
		t.Fatalf("cancelled %d orders, want 2", n)
	}
	if st, _ := status(old); st != "cancelled" {
		t.Fatalf("old order %s", st)
	}
	if st, _ := status(fresh); st != "pending" {
		t.Fatalf("fresh order %s", st)
	}

	// A cancelled order cannot be paid again from the panel...
	r := httptest.NewRequest("POST", "/api/orders/"+old+"/qrcode", bytes.NewReader([]byte(`{"pay_type":"alipay"}`)))
	r.SetPathValue("id", old)
	w := httptest.NewRecorder()
	a.handleOrderQR(w, r, bob)
	if w.Code != 410 {
		t.Fatalf("qrcode for a cancelled order: %d %s", w.Code, w.Body.String())
	}
	// ...nor a pending one past its deadline.
	if _, err := a.startCheckout(r, nil, fresh, "x", 3000, "alipay", now.Add(-time.Second)); err != errOrderCancelled {
		t.Fatalf("checkout past the deadline: %v", err)
	}

	// The gateway's late notice still pays it.
	if err := a.creditOrder(ctx, old, "T123", 3000, true); err != nil {
		t.Fatal(err)
	}
	if st, _ := status(old); st != "paid" {
		t.Fatalf("late notice: %s", st)
	}
	if u := a.store.Get().Users[bob.ID]; u.PlanID != planID || u.PlanExpires == nil {
		t.Fatalf("plan not given: %+v", u)
	}

	// A late USDT payment still finds its cancelled order.
	c := usdtChainByKey("bsc")
	id, err := a.usdtMatch(ctx, c, usdtPayment{Chain: "bsc", TxHash: "0xabc", Micro: 11000100, Time: now.Add(-11*time.Minute + 15*time.Minute)})
	if err != nil || id != oldUSD {
		t.Fatalf("usdt match: %q %v", id, err)
	}

	// Marking paid by hand.
	paid := func(id string) (int, map[string]any) {
		r := httptest.NewRequest("POST", "/api/admin/orders/"+id+"/paid", nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		a.handleAdminOrderPaid(w, r, admin)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, out := paid(fresh); code != 200 || out["status"] != "paid" || out["trade_no"] != "manual:admin@x.test" || out["tx_url"] != nil {
		t.Fatalf("mark paid: %d %v", code, out)
	}
	if code, _ := paid(fresh); code != 409 {
		t.Fatalf("marked twice: %d", code)
	}
	if code, out := paid(oldUSD); code != 200 || out["status"] != "paid" || out["tx_url"] != nil {
		t.Fatalf("mark a cancelled USDT order paid: %d %v", code, out)
	}
	if code, _ := paid("RP20261207000000ffffffff"); code != 404 {
		t.Fatalf("unknown order: %d", code)
	}
	if code, _ := paid("nope"); code != 404 {
		t.Fatalf("bad id: %d", code)
	}
	// Three paid months now: the late notice and both manual ones stack.
	if u := a.store.Get().Users[bob.ID]; u.PlanExpires == nil || u.PlanExpires.Before(now.Add(50*24*time.Hour)) {
		t.Fatalf("plan expiry after three payments: %v", u.PlanExpires)
	}
}
