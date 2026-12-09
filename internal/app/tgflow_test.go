package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// fakeTG stands in for the Bot API: it records what the bot sends.
type fakeTG struct {
	mu      sync.Mutex
	sent    []map[string]any // sendMessage and editMessageText calls, with "method"
	answers []string         // answerCallbackQuery texts
	deleted [][2]int64       // deleteMessage calls: chat, message
	nextID  int64
}

func (f *fakeTG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	var p map[string]any
	json.NewDecoder(r.Body).Decode(&p)
	switch method {
	case "getMe":
		w.Write([]byte(`{"ok":true,"result":{"id":42,"is_bot":true,"first_name":"Panel","username":"panel_bot"}}`))
		return
	case "answerCallbackQuery":
		s, _ := p["text"].(string)
		f.mu.Lock()
		f.answers = append(f.answers, s)
		f.mu.Unlock()
	case "deleteMessage":
		c, _ := p["chat_id"].(float64)
		m, _ := p["message_id"].(float64)
		f.mu.Lock()
		f.deleted = append(f.deleted, [2]int64{int64(c), int64(m)})
		f.mu.Unlock()
	case "sendMessage", "editMessageText":
		p["method"] = method
		f.mu.Lock()
		f.sent = append(f.sent, p)
		f.nextID++
		id := 1000 + f.nextID
		f.mu.Unlock()
		if method == "sendMessage" {
			fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"chat":{"id":%v}}}`, id, p["chat_id"])
			return
		}
	}
	w.Write([]byte(`{"ok":true,"result":true}`))
}

func (f *fakeTG) last(t *testing.T) (text string, callbacks []string) {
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
				callbacks = append(callbacks, b.(map[string]any)["callback_data"].(string))
			}
		}
	}
	return
}

// TestTGFlowMySQL runs binding and logging in end to end against a real
// MySQL. It needs a throwaway database: REALM_TEST_MYSQL=127.0.0.1:port
// (user root, no password) and REALM_TEST_DB=name.
func TestTGFlowMySQL(t *testing.T) {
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
	if err := migrate(ctx, a.db); err != nil { // twice: must be idempotent
		t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM sessions`, `DELETE FROM tg_auth`, `DELETE FROM users`, `DELETE FROM settings WHERE k LIKE 'tg_%'`, `DELETE FROM leases WHERE name='tgbot'`} {
		if _, err := a.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []string{"alice@x.test", "admin@x.test"} {
		if _, err := a.db.Exec(`INSERT INTO users (email, pass_hash, created_at) VALUES (?, 'x', UTC_TIMESTAMP())`, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.store.loadDB(ctx); err != nil {
		t.Fatal(err)
	}
	alice := &authUser{User: a.store.Get().UserByEmail("alice@x.test")}
	admin := &authUser{User: a.store.Get().UserByEmail("admin@x.test"), Admin: true}

	fake := &fakeTG{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	defer func(old string) { tgAPI = old }(tgAPI)
	tgAPI = srv.URL
	token := "123456789:" + strings.Repeat("T", 35)

	do := func(h func(http.ResponseWriter, *http.Request), method, path, body string, mod ...func(*http.Request)) (*httptest.ResponseRecorder, map[string]any) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "203.0.113.9:5000"
		r.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/131.0 Safari/537.36")
		for _, m := range mod {
			m(r)
		}
		w := httptest.NewRecorder()
		h(w, r)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w, out
	}
	as := func(u *authUser, h func(http.ResponseWriter, *http.Request, *authUser)) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, u) }
	}
	poll := func(code, secret string) (*httptest.ResponseRecorder, map[string]any) {
		b, _ := json.Marshal(map[string]string{"code": code, "secret": secret})
		return do(a.handleTGPoll, "POST", "/api/tg/poll", string(b))
	}
	msg := func(from int64, text string) {
		a.tgHandle(ctx, token, tgUpdate{Message: &tgMessage{MessageID: 1, From: &tgUser{ID: from, Username: "alice_tg"}, Chat: tgChat{ID: from, Type: "private"}, Text: text}})
	}
	press := func(from int64, data string) {
		a.tgHandle(ctx, token, tgUpdate{Callback: &tgCallback{ID: "cb", From: tgUser{ID: from, Username: "alice_tg"}, Message: &tgMessage{MessageID: 2, Chat: tgChat{ID: from, Type: "private"}}, Data: data}})
	}

	// Without a bot nothing is offered.
	if a.tgEnabled() {
		t.Fatal("enabled without a bot")
	}
	if w, _ := do(a.handleTGLogin, "POST", "/api/tg/login", ""); w.Code != 404 {
		t.Fatalf("login without a bot: %d", w.Code)
	}

	// The administrator sets the bot; the token is stored sealed.
	if w, out := do(as(admin, a.handleAdminTG), "PUT", "/api/admin/tg", `{"token":"`+token+`"}`); w.Code != 200 || out["bot"] != "panel_bot" {
		t.Fatalf("set bot: %d %v", w.Code, out)
	}
	var stored string
	a.db.QueryRow(`SELECT v FROM settings WHERE k='tg_bot_token'`).Scan(&stored)
	if stored == "" || strings.Contains(stored, token) || a.tgToken() != token || !a.tgEnabled() {
		t.Fatalf("token not stored sealed (enabled %v)", a.tgEnabled())
	}
	if v := a.tgAdminView(); v["bot"] != "panel_bot" || v["token_set"] != true {
		t.Fatalf("admin view %v", v)
	}
	if b, _ := json.Marshal(a.tgAdminView()); strings.Contains(string(b), token) {
		t.Fatal("admin view shows the token")
	}

	// Binding.
	_, st := do(as(alice, a.handleTGBind), "POST", "/api/tg/bind", "")
	code, secret := st["code"].(string), st["secret"].(string)
	if !strings.HasSuffix(st["link"].(string), "t.me/panel_bot?start=b_"+code) || !strings.HasPrefix(st["qr"].(string), "data:image/png;base64,") {
		t.Fatalf("bind start %v", st)
	}
	if _, out := poll(code, secret); out["status"] != "wait" || out["asked"] != false {
		t.Fatalf("before /start: %v", out)
	}
	msg(555, "/start l_"+code) // a bind code used as a login code: refused
	if text, _ := fake.last(t); !strings.Contains(text, "失效") {
		t.Fatalf("wrong kind accepted: %q", text)
	}
	msg(555, "/start b_"+code)
	text, cbs := fake.last(t)
	if !strings.Contains(text, "alice@x.test") || len(cbs) != 2 || cbs[0] != "b:"+code {
		t.Fatalf("bind question %q %v", text, cbs)
	}
	if _, out := poll(code, secret); out["status"] != "wait" || out["asked"] != true {
		t.Fatalf("after /start: %v", out)
	}
	press(666, "b:"+code) // someone else's button press
	if _, out := poll(code, secret); out["status"] != "wait" {
		t.Fatalf("a stranger confirmed: %v", out)
	}
	press(555, "b:"+code)
	if _, out := poll(code, secret); out["status"] != "ok" || out["name"] != "@alice_tg" {
		t.Fatalf("bind result %v", out)
	}
	if u := a.store.Get().Users[alice.ID]; u.TGID != 555 || u.TGName != "@alice_tg" {
		t.Fatalf("user after bind %+v", u)
	}
	alice.User = a.store.Get().Users[alice.ID]
	if w, _ := do(as(alice, a.handleTGBind), "POST", "/api/tg/bind", ""); w.Code != 409 {
		t.Fatalf("bound twice: %d", w.Code)
	}

	// The same Telegram account cannot bind a second panel account.
	_, st = do(as(admin, a.handleTGBind), "POST", "/api/tg/bind", "")
	msg(555, "/start b_"+st["code"].(string))
	if _, out := poll(st["code"].(string), st["secret"].(string)); out["status"] != "taken" {
		t.Fatalf("second bind: %v", out)
	}

	// Logging in.
	_, st = do(a.handleTGLogin, "POST", "/api/tg/login", "")
	code, secret = st["code"].(string), st["secret"].(string)
	if _, out := poll(code, strings.Repeat("0", 64)); out["status"] != "expired" {
		t.Fatalf("wrong secret: %v", out)
	}
	msg(555, "/start l_"+code)
	text, cbs = fake.last(t)
	if !strings.Contains(text, "alice@x.test") || !strings.Contains(text, "203.0.113.9") || !strings.Contains(text, "Chrome · macOS") || cbs[0] != "l:"+code || cbs[1] != "x:"+code {
		t.Fatalf("login question %q %v", text, cbs)
	}
	msg(555, "/start l_"+code) // a second /start: the code is used up
	if text, _ := fake.last(t); !strings.Contains(text, "失效") {
		t.Fatalf("second /start: %q", text)
	}
	press(666, "l:"+code)
	if _, out := poll(code, secret); out["status"] != "wait" {
		t.Fatalf("a stranger confirmed the login: %v", out)
	}
	press(555, "l:"+code)
	w, out := poll(code, secret)
	if out["status"] != "ok" || !strings.Contains(w.Header().Get("Set-Cookie"), sessionCookie+"=") {
		t.Fatalf("login: %v cookie %q", out, w.Header().Get("Set-Cookie"))
	}
	var n int
	a.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id=?`, alice.ID).Scan(&n)
	if n != 1 {
		t.Fatalf("%d sessions", n)
	}
	if w, out := poll(code, secret); out["status"] != "expired" || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("login used twice: %v", out)
	}

	// Refused in Telegram.
	_, st = do(a.handleTGLogin, "POST", "/api/tg/login", "")
	msg(555, "/start l_"+st["code"].(string))
	press(555, "x:"+st["code"].(string))
	if _, out := poll(st["code"].(string), st["secret"].(string)); out["status"] != "denied" {
		t.Fatalf("refused: %v", out)
	}

	// An unbound Telegram account.
	_, st = do(a.handleTGLogin, "POST", "/api/tg/login", "")
	msg(777, "/start l_"+st["code"].(string))
	if _, out := poll(st["code"].(string), st["secret"].(string)); out["status"] != "nouser" {
		t.Fatalf("unbound: %v", out)
	}

	// A disabled account cannot log in.
	a.db.Exec(`UPDATE users SET disabled=1 WHERE id=?`, alice.ID)
	a.store.reloadNow()
	_, st = do(a.handleTGLogin, "POST", "/api/tg/login", "")
	msg(555, "/start l_"+st["code"].(string))
	if _, out := poll(st["code"].(string), st["secret"].(string)); out["status"] != "denied" {
		t.Fatalf("disabled: %v", out)
	}
	a.db.Exec(`UPDATE users SET disabled=0 WHERE id=?`, alice.ID)

	// Only one panel reads the bot's messages.
	if !a.tgLease(ctx, "panel-a") || a.tgLease(ctx, "panel-b") || !a.tgLease(ctx, "panel-a") {
		t.Fatal("lease not exclusive")
	}
	a.db.Exec(`UPDATE leases SET since = UTC_TIMESTAMP() - INTERVAL 5 MINUTE WHERE name='tgbot'`)
	if !a.tgLease(ctx, "panel-b") || a.tgLease(ctx, "panel-a") {
		t.Fatal("a stale lease is not taken over")
	}

	// Unbinding; then the bot can be removed.
	if w, _ := do(as(alice, a.handleTGUnbind), "DELETE", "/api/tg/bind", ""); w.Code != 200 || a.store.Get().Users[alice.ID].TGID != 0 {
		t.Fatalf("unbind: %d", w.Code)
	}
	if w, _ := do(as(admin, a.handleAdminTG), "PUT", "/api/admin/tg", `{"clear":true}`); w.Code != 200 || a.tgEnabled() {
		t.Fatalf("clear: %d", w.Code)
	}
	if w, _ := do(as(admin, a.handleAdminTG), "PUT", "/api/admin/tg", `{"token":"nope"}`); w.Code != 400 {
		t.Fatalf("bad token accepted: %d", w.Code)
	}
}
