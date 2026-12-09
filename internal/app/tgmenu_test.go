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

func TestTGMenuCommand(t *testing.T) {
	for in, want := range map[string]string{
		"/start": "menu", "/start b_x": "", "/menu": "menu", "/help": "menu", "/traffic": "traffic",
		"/servers@panel_bot": "servers", "/buy now": "buy", "hello": "", "/other": "", "": "",
	} {
		if got := tgMenuCommand(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestTGGroupCommand(t *testing.T) {
	for in, want := range map[string]string{
		"/servers": "servers", "/servers@panel_bot": "servers", "/servers@Panel_Bot": "servers", "/servers@other_bot": "",
		"/traffic": "traffic", "/start": "menu", "/start@other_bot": "", "hello": "", "": "",
	} {
		if got := tgGroupCommand(in, "panel_bot"); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestServerHealth(t *testing.T) {
	on := monitorServer{Online: true, CapacityMbps: 500}
	if h := serverHealth(on, 100e6); h != "🟢 正常" {
		t.Fatal(h)
	}
	if h := serverHealth(on, 400e6); h != "🟡 繁忙" {
		t.Fatal(h)
	}
	busyCPU := on
	busyCPU.Load = &sysLoad{CPUPct: 95}
	if h := serverHealth(busyCPU, 10e6); h != "🟡 CPU 繁忙" {
		t.Fatal(h)
	}
	if h := serverHealth(monitorServer{}, 0); h != "🔴 离线" {
		t.Fatal(h)
	}
}

// sentTexts: what the fake Bot API got, newest last, with the buttons
// (callback data or url) of each.
func (f *fakeTG) lastMsg(t *testing.T) (chat any, text string, buttons []string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 {
		t.Fatal("the bot sent nothing")
	}
	m := f.sent[len(f.sent)-1]
	text, _ = m["text"].(string)
	if rm, ok := m["reply_markup"].(map[string]any); ok {
		for _, row := range rm["inline_keyboard"].([]any) {
			for _, b := range row.([]any) {
				bm := b.(map[string]any)
				if d, ok := bm["callback_data"].(string); ok {
					buttons = append(buttons, d)
				} else {
					buttons = append(buttons, "url:"+bm["url"].(string))
				}
			}
		}
	}
	return m["chat_id"], text, buttons
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// TestTGMenuMySQL: a bound user asks the bot for traffic and server load and
// orders with each pay method; an unbound one gets the help. Needs
// REALM_TEST_MYSQL / REALM_TEST_DB like TestTGFlowMySQL.
func TestTGMenuMySQL(t *testing.T) {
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
	for _, q := range []string{`DELETE FROM orders`, `DELETE FROM tg_deletes`, `DELETE FROM users`, `DELETE FROM bw_history`, `DELETE FROM traffic_lots`, `DELETE FROM traffic`,
		`DELETE FROM settings WHERE k LIKE 'tg_%' OR k LIKE 'epay_%' OR k LIKE 'usdt_%' OR k LIKE 'traffic_%'`, `DELETE FROM plans WHERE name IN ('带宽 30M','包月')`} {
		if _, err := a.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	token := "123456789:" + strings.Repeat("T", 35)
	sealedTok, _ := a.seal([]byte(token))
	sealedKey, _ := a.seal([]byte("merchant-key"))
	for k, v := range map[string]string{
		"tg_bot_token": sealedTok, "tg_bot_name": "panel_bot",
		"epay_gateway": "https://pay.example.test", "epay_pid": "1001", "epay_key": sealedKey, "epay_types": "alipay,wxpay",
		"usdt_trx_addr": "TEdvoHEatmDKvTh3o9vBRB9Vdtbhn4QFhy", "usdt_bsc_addr": "0x1111111111111111111111111111111111111111", "usdt_pol_addr": "0x2222222222222222222222222222222222222222", "usdt_rate_fallback": "7.2",
		"traffic_reset_fen_per_tb": "1500", "traffic_tiers": "10:1200,30:1000",
	} {
		if _, err := a.db.Exec(`INSERT INTO settings (k, v) VALUES (?,?) ON DUPLICATE KEY UPDATE v=VALUES(v)`, k, v); err != nil {
			t.Fatal(err)
		}
	}
	a.db.Exec(`INSERT INTO plans (name, ports, price_fen, sort, active, traffic_gb, metered, rate_cap_mbps) VALUES ('带宽 30M', 20, 15000, 60, 1, 0, 0, 30)`)
	a.db.Exec(`INSERT INTO plans (name, ports, price_fen, sort, active, traffic_gb, metered, rate_cap_mbps) VALUES ('包月', 10, 3000, 40, 1, 4096, 0, 0)`)
	a.db.Exec(`UPDATE plans SET active=1, ports=100 WHERE metered=1`)
	exp := time.Now().UTC().Add(20 * 24 * time.Hour).Truncate(time.Second)
	var monthlyID int
	a.db.QueryRow(`SELECT id FROM plans WHERE name='包月'`).Scan(&monthlyID)
	a.db.Exec(`INSERT INTO users (email, pass_hash, created_at, tg_id, tg_name, plan_id, plan_expires) VALUES ('bob@x.test', 'x', UTC_TIMESTAMP(), 555, '@bob', ?, ?)`, monthlyID, exp)
	a.db.Exec(`INSERT INTO users (email, pass_hash, created_at) VALUES ('carol@x.test', 'x', UTC_TIMESTAMP())`)
	if err := a.store.loadDB(ctx); err != nil {
		t.Fatal(err)
	}
	bob := a.store.Get().UserByEmail("bob@x.test")
	// 1 TB used this month.
	a.db.Exec(`INSERT INTO rules (user_id, port, target_host, target_port, targets, rate_mbps, enabled, created_at, updated_at) VALUES (?, 20001, '1.2.3.4', 80, '1.2.3.4:80', 5000, 1, UTC_TIMESTAMP(), UTC_TIMESTAMP())`, bob.ID)
	var ruleID int64
	a.db.QueryRow(`SELECT id FROM rules WHERE user_id=?`, bob.ID).Scan(&ruleID)
	a.db.Exec(`INSERT INTO traffic (rule_id, user_id, month, in_bytes, out_bytes) VALUES (?,?,?,?,?)`, ruleID, bob.ID, monthKey(time.Now()), 512*gib, 512*gib)
	a.traffic.refresh(ctx)

	// One server of bob's group online, with an hour of history at 100 and
	// 12 hours at 45 Mbps on average (12 windows at 100, 132 at 40).
	a.hub.liveMu.Lock()
	a.hub.live["srv-a"] = &agentLive{rep: agentReport{ServerID: "srv-a", Name: "hk-a", CapacityMbps: 500, RxBps: 120e6, TxBps: 130e6}, at: time.Now()}
	a.hub.live["srv-b"] = &agentLive{rep: agentReport{ServerID: "srv-b", Name: "hk-b", CapacityMbps: 500, RxBps: 470e6, TxBps: 455e6}, at: time.Now()}
	a.hub.liveMu.Unlock()
	now := time.Now().UTC().Truncate(5 * time.Minute)
	// srv-b: busy in the evening, quiet before.
	for i := 0; i < 144; i++ {
		var bps int64
		switch h := i / 12; {
		case h == 0:
			bps = 430e6
		case h < 4:
			bps = int64(380e6 - float64(h)*60e6)
		default:
			bps = int64(40e6 + float64(h)*8e6)
		}
		a.db.Exec(`INSERT INTO bw_history (server_id, ts, rx_bps, tx_bps) VALUES ('srv-b', ?, ?, ?)`, now.Add(-time.Duration(i)*5*time.Minute), bps, bps/2)
	}
	for i := 0; i < 144; i++ { // 12 hours of 5-minute windows
		bps := int64(40e6)
		if i < 12 {
			bps = 100e6
		}
		a.db.Exec(`INSERT INTO bw_history (server_id, ts, rx_bps, tx_bps) VALUES ('srv-a', ?, ?, ?)`, now.Add(-time.Duration(i)*5*time.Minute), bps, bps/2)
	}

	fake := &fakeTG{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	defer func(old string) { tgAPI = old }(tgAPI)
	tgAPI = srv.URL

	msg := func(from int64, text string) (string, []string) {
		t.Helper()
		a.tgHandle(ctx, token, tgUpdate{Message: &tgMessage{MessageID: 1, From: &tgUser{ID: from, FirstName: "x"}, Chat: tgChat{ID: from, Type: "private"}, Text: text}})
		_, txt, b := fake.lastMsg(t)
		return txt, b
	}
	press := func(from int64, data string) (string, []string) {
		t.Helper()
		a.tgHandle(ctx, token, tgUpdate{Callback: &tgCallback{ID: "c", From: tgUser{ID: from}, Data: data, Message: &tgMessage{MessageID: 9, Chat: tgChat{ID: from, Type: "private"}}}})
		_, txt, b := fake.lastMsg(t)
		return txt, b
	}

	// Not bound: the help.
	if txt, _ := msg(777, "/traffic"); !strings.Contains(txt, "绑定 Telegram") {
		t.Fatalf("unbound: %s", txt)
	}
	// Menu.
	if txt, b := msg(555, "/start"); !strings.Contains(txt, "bob@x.test") || !has(b, "m:traffic") || !has(b, "m:buy") {
		t.Fatalf("menu: %s %v", txt, b)
	}
	// Traffic: 4 TB a month, 1 TB used.
	if txt, _ := press(555, "m:traffic"); !strings.Contains(txt, "本月剩余：<b>3.00 TB</b>") || !strings.Contains(txt, "已用 1.00 TB / 4.00 TB") {
		t.Fatalf("traffic: %s", txt)
	}
	// Servers.
	txt, _ := press(555, "m:servers")
	t.Log("servers message:\n" + txt)
	for _, want := range []string{"（1 台正常 · 1 台繁忙）", "🟢 正常 <b>hk-a</b> · 带宽 500M", "当前   ███░░░░░░░  130M  26%", "1小时  ██░░░░░░░░  100M  20%",
		"12小时 █░░░░░░░░░   45M   9%", "走势   ▁▁▁▁▁▁▁▁▁▁▁▂", "平均 100M"} {
		if !strings.Contains(txt, want) {
			t.Errorf("servers text lacks %q:\n%s", want, txt)
		}
	}

	// In a group: /servers for whoever asked, as a reply, without the email;
	// other commands point to a private chat; chatter is ignored.
	sent := func() int { fake.mu.Lock(); defer fake.mu.Unlock(); return len(fake.sent) }
	inGroup := func(from int64, text string) (map[string]any, string, []string) {
		t.Helper()
		before := sent()
		a.tgHandle(ctx, token, tgUpdate{Message: &tgMessage{MessageID: 42, From: &tgUser{ID: from, FirstName: "x"}, Chat: tgChat{ID: -100, Type: "supergroup"}, Text: text}})
		if sent() == before {
			return nil, "", nil
		}
		_, txt, b := fake.lastMsg(t)
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.sent[len(fake.sent)-1], txt, b
	}
	raw, gtxt, gbtn := inGroup(555, "/servers@panel_bot")
	if raw == nil || raw["chat_id"] != float64(-100) || !strings.Contains(gtxt, "🟡 繁忙 <b>hk-b</b>") || strings.Contains(gtxt, "bob@x.test") || !has(gbtn, "g:s:555") {
		t.Fatalf("group servers: %v %s %v", raw, gtxt, gbtn)
	}
	if rp, _ := raw["reply_parameters"].(map[string]any); rp == nil || rp["message_id"] != float64(42) {
		t.Fatalf("group servers is not a reply: %v", raw)
	}
	for _, cmd := range []string{"/traffic", "/buy", "/menu"} {
		if _, txt, b := inGroup(555, cmd); !strings.Contains(txt, "私聊") || !has(b, "url:https://t.me/panel_bot") || strings.Contains(txt, "bob@x.test") {
			t.Fatalf("group %s: %s %v", cmd, txt, b)
		}
	}
	if raw, _, _ := inGroup(555, "hello everyone"); raw != nil {
		t.Fatal("answered chatter in a group")
	}
	if raw, _, _ := inGroup(555, "/servers@other_bot"); raw != nil {
		t.Fatal("answered a command for another bot")
	}
	if _, txt, b := inGroup(777, "/servers"); !strings.Contains(txt, "还没有绑定") || !has(b, "url:https://t.me/panel_bot") {
		t.Fatalf("unbound in group: %s %v", txt, b)
	}
	// Refresh: only the one who asked; private menu buttons do nothing there.
	pressGroup := func(from int64, data string) string {
		t.Helper()
		a.tgHandle(ctx, token, tgUpdate{Callback: &tgCallback{ID: "g", From: tgUser{ID: from}, Data: data, Message: &tgMessage{MessageID: 43, Chat: tgChat{ID: -100, Type: "supergroup"}}}})
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.answers[len(fake.answers)-1]
	}
	before := sent()
	if ans := pressGroup(777, "g:s:555"); !strings.Contains(ans, "只有发命令的人") || sent() != before {
		t.Fatalf("someone else refreshed: %q", ans)
	}
	if ans := pressGroup(555, "m:traffic"); !strings.Contains(ans, "只能看服务器负载") || sent() != before {
		t.Fatalf("menu button in a group: %q", ans)
	}
	if pressGroup(555, "g:s:555"); sent() != before+1 {
		t.Fatal("refresh by the one who asked did nothing")
	}
	if chat, txt, _ := fake.lastMsg(t); chat != float64(-100) || !strings.Contains(txt, "服务器负载") || !strings.Contains(txt, "5 分钟后自动删除") {
		t.Fatalf("refreshed: %v %s", chat, txt)
	}

	// Group messages go 5 minutes later: the commands, the replies, and the
	// refreshed message; private chats keep theirs.
	var due, early int
	a.db.QueryRow(`SELECT COUNT(*), SUM(due > UTC_TIMESTAMP() + INTERVAL 290 SECOND) FROM tg_deletes WHERE chat_id=-100`).Scan(&due, &early)
	var cmdQueued, refreshQueued, privQueued int
	a.db.QueryRow(`SELECT COUNT(*) FROM tg_deletes WHERE chat_id=-100 AND message_id=42`).Scan(&cmdQueued)
	a.db.QueryRow(`SELECT COUNT(*) FROM tg_deletes WHERE chat_id=-100 AND message_id=43`).Scan(&refreshQueued)
	a.db.QueryRow(`SELECT COUNT(*) FROM tg_deletes WHERE chat_id>0`).Scan(&privQueued)
	// 5 replies (servers, 3 pointers, unbound) + the command (42, one row) + the refreshed message (43).
	if due != 7 || early != 7 || cmdQueued != 1 || refreshQueued != 1 || privQueued != 0 {
		t.Fatalf("queued %d (%d at +5 min), command %d, refreshed %d, private %d", due, early, cmdQueued, refreshQueued, privQueued)
	}
	a.tgSweep(ctx, token)
	if fake.mu.Lock(); len(fake.deleted) != 0 {
		fake.mu.Unlock()
		t.Fatal("deleted before the time")
	}
	fake.mu.Unlock()
	a.db.Exec(`UPDATE tg_deletes SET due = UTC_TIMESTAMP() - INTERVAL 1 SECOND`)
	a.tgSweep(ctx, token)
	fake.mu.Lock()
	gone := len(fake.deleted)
	fake.mu.Unlock()
	a.db.QueryRow(`SELECT COUNT(*) FROM tg_deletes`).Scan(&due)
	if gone != 7 || due != 0 {
		t.Fatalf("deleted %d, %d left", gone, due)
	}

	// Ordering: the three kinds, traffic amounts with the bulk price.
	if _, b := press(555, "m:buy"); !has(b, "m:buy:t") || !has(b, "m:buy:p") || !has(b, "m:buy:w") {
		t.Fatalf("buy kinds %v", b)
	}
	if txt, b := press(555, "m:buy:t"); !has(b, "m:t:512") || !strings.Contains(txt, "10 TB 起每 TB ¥12") {
		t.Fatalf("traffic amounts: %s %v", txt, b)
	}
	txt, b := press(555, "m:t:512")
	if !strings.Contains(txt, "应付 <b>¥7.50</b>") {
		t.Fatalf("half TB price: %s", txt)
	}
	for _, p := range []string{"alipay", "wxpay", "usdt_trx", "usdt_bsc", "usdt_pol"} {
		if !has(b, "m:y:t:512:"+p) {
			t.Fatalf("pay method %s missing: %v", p, b)
		}
	}
	// Alipay: a link to the gateway.
	txt, b = press(555, "m:y:t:512:alipay")
	if !strings.Contains(txt, "订单已创建") || len(b) == 0 || !strings.HasPrefix(b[0], "url:https://pay.example.test/submit.php?") {
		t.Fatalf("alipay order: %s %v", txt, b)
	}
	var n, fen, gb int
	a.db.QueryRow(`SELECT COUNT(*), MAX(amount_fen), MAX(gb) FROM orders WHERE user_id=? AND kind='traffic' AND pay_type='alipay'`, bob.ID).Scan(&n, &fen, &gb)
	if n != 1 || fen != 750 || gb != 512 {
		t.Fatalf("order row: %d %d %d", n, fen, gb)
	}
	// USDT on each chain: address and exact amount.
	txt, _ = press(555, "m:y:t:512:usdt_bsc")
	if !strings.Contains(txt, "0x1111111111111111111111111111111111111111") || !strings.Contains(txt, "BNB Smart Chain") || !strings.Contains(txt, " USDT") {
		t.Fatalf("usdt bsc: %s", txt)
	}
	txt, _ = press(555, "m:y:t:512:usdt_trx")
	if !strings.Contains(txt, "TEdvoHEatmDKvTh3o9vBRB9Vdtbhn4QFhy") || !strings.Contains(txt, "TRON (TRC20)") || strings.Contains(txt, "0x3333") {
		t.Fatalf("usdt trx: %s", txt)
	}
	txt, _ = press(555, "m:y:t:512:usdt_pol")
	if !strings.Contains(txt, "0x2222222222222222222222222222222222222222") || !strings.Contains(txt, "Polygon") {
		t.Fatalf("usdt pol: %s", txt)
	}
	// Bob has pressed 20 buttons this minute, the bot's limit; start over.
	a.limits.mu.Lock()
	clear(a.limits.m)
	a.limits.mu.Unlock()
	// A plan: months with prices, then WeChat Pay.
	var bwID int
	a.db.QueryRow(`SELECT id FROM plans WHERE name='带宽 30M'`).Scan(&bwID)
	if _, b := press(555, "m:buy:w"); !has(b, "m:p:"+strconv.Itoa(bwID)) {
		t.Fatalf("bandwidth plans %v", b)
	}
	if _, b := press(555, "m:p:"+strconv.Itoa(bwID)); !has(b, "m:p:"+strconv.Itoa(bwID)+":3") {
		t.Fatalf("months %v", b)
	}
	if txt, _ := press(555, "m:p:"+strconv.Itoa(bwID)+":3"); !strings.Contains(txt, "应付 <b>¥450</b>") || !strings.Contains(txt, "换套餐") {
		t.Fatalf("plan quote: %s", txt)
	}
	txt, b = press(555, "m:y:p:"+strconv.Itoa(bwID)+":3:wxpay")
	if !strings.Contains(txt, "带宽 30M · 3 个月") || !strings.HasPrefix(b[0], "url:https://pay.example.test/submit.php?") || !strings.Contains(b[0], "type=wxpay") {
		t.Fatalf("plan order: %s %v", txt, b)
	}
	// A pay method that is not offered, and someone else's button.
	if txt, _ := press(555, "m:y:t:512:paypal"); !strings.Contains(txt, "不支持这种支付方式") {
		t.Fatalf("bad pay type: %s", txt)
	}
	if txt, _ := press(777, "m:y:t:512:alipay"); !strings.Contains(txt, "绑定 Telegram") {
		t.Fatalf("unbound user pressed an order button: %s", txt)
	}

	// Paying an order tells bob in Telegram.
	var oid string
	a.db.QueryRow(`SELECT id FROM orders WHERE user_id=? AND pay_type='alipay'`, bob.ID).Scan(&oid)
	fake.mu.Lock()
	before = len(fake.sent)
	fake.mu.Unlock()
	if err := a.creditOrder(ctx, oid, "T1", 750, true); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		fake.mu.Lock()
		got := len(fake.sent)
		fake.mu.Unlock()
		if got > before {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no paid notice")
		}
		time.Sleep(50 * time.Millisecond)
	}
	chat, txt, _ := fake.lastMsg(t)
	if chat != float64(555) || !strings.Contains(txt, "已收到付款") || !strings.Contains(txt, oid) || !strings.Contains(txt, "0.5 TB") {
		t.Fatalf("paid notice to %v: %s", chat, txt)
	}
	// A repeated notice does not message again.
	count := func() int { fake.mu.Lock(); defer fake.mu.Unlock(); return len(fake.sent) }
	before = count()
	a.creditOrder(ctx, oid, "T1", 750, true)
	time.Sleep(300 * time.Millisecond)
	if count() != before {
		t.Fatal("second notice for the same order")
	}
}
