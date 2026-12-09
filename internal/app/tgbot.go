package app

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"
)

// Telegram login.
//
// The administrator gives the panel one bot (its token, stored sealed). A
// user binds their Telegram account on the account page, and from then on
// can log in by confirming in Telegram instead of typing the password (the
// password keeps working).
//
// Both binding and logging in go the same way:
//
//  1. The page asks for a request and gets a code and a secret. The code goes
//     into a t.me link (and its QR code); the secret stays in the page.
//  2. The user opens the link; Telegram sends "/start <code>" to the bot,
//     which tells us who they are. The bot asks them to confirm, with the
//     account and (for logging in) the IP and browser that asked.
//  3. They press the button. The page, which polls with code and secret,
//     sees it: a login gets its session there, once.
//
// Seeing the link or the QR code is not enough to log in: the session goes
// only to the page holding the secret.
//
// Telegram allows one reader per bot token. The panel runs on one machine;
// the lease in the leases table (tgLease) keeps a panel started on another
// machine against the same database, for example while the panel moves to
// a new machine, from reading the bot's messages at the same time.

var tgAPI = "https://api.telegram.org" // tests point it elsewhere

const (
	tgBindTTL   = 10 * time.Minute
	tgLoginTTL  = 3 * time.Minute
	tgLeaseName = "tgbot"
	tgLeaseHold = 90 // seconds without renewal before another holder takes over
)

var (
	tgTokenRe   = regexp.MustCompile(`^[0-9]{5,16}:[A-Za-z0-9_-]{30,64}$`)
	tgPayloadRe = regexp.MustCompile(`^([bl])_([0-9a-f]{32})$`)
	tgCbRe      = regexp.MustCompile(`^([blx]):([0-9a-f]{32})$`)
	tgZone      = time.FixedZone("UTC+8", 8*3600)
)

type tgState struct {
	http *http.Client

	mu      sync.Mutex
	polling bool // the panel holds the lease and reads the bot's messages
	err     string
	errAt   time.Time
}

func newTGState() *tgState {
	return &tgState{http: &http.Client{Timeout: 45 * time.Second}}
}

func (t *tgState) ok() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != "" {
		log.Printf("telegram: reading the bot's messages again")
	}
	t.polling, t.err = true, ""
}

func (t *tgState) idle() {
	t.mu.Lock()
	t.polling = false
	t.mu.Unlock()
}

func (t *tgState) fail(msg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != msg {
		log.Printf("telegram: %s", msg)
		t.err, t.errAt = msg, time.Now()
	}
	t.polling = false
}

// ---------------- Telegram Bot API ----------------

type tgError struct {
	Code int
	Desc string
}

func (e *tgError) Error() string { return fmt.Sprintf("%d %s", e.Code, e.Desc) }

type tgUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

func (u tgUser) display() string {
	if u.Username != "" {
		return "@" + u.Username
	}
	n := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if n == "" {
		n = strconv.FormatInt(u.ID, 10)
	}
	if r := []rune(n); len(r) > 60 {
		n = string(r[:60])
	}
	return n
}

type tgChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type tgMessage struct {
	MessageID int64   `json:"message_id"`
	From      *tgUser `json:"from"`
	Chat      tgChat  `json:"chat"`
	Text      string  `json:"text"`
}

type tgCallback struct {
	ID      string     `json:"id"`
	From    tgUser     `json:"from"`
	Message *tgMessage `json:"message"`
	Data    string     `json:"data"`
}

type tgUpdate struct {
	UpdateID int64       `json:"update_id"`
	Message  *tgMessage  `json:"message"`
	Callback *tgCallback `json:"callback_query"`
}

// call: one Bot API method. Errors never carry the token (it is in the URL).
func (t *tgState) call(ctx context.Context, token, method string, params, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tgAPI+"/bot"+token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return tgScrub(err, token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.http.Do(req)
	if err != nil {
		return tgScrub(err, token)
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&r); err != nil {
		return fmt.Errorf("%s: HTTP %d", method, resp.StatusCode)
	}
	if !r.OK {
		return &tgError{Code: r.ErrorCode, Desc: r.Description}
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

func tgScrub(err error, token string) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := err.Error()
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "…")
	}
	return errors.New(msg)
}

// tgProblem: what to tell the administrator about a failed call.
func tgProblem(err error) string {
	var te *tgError
	if errors.As(err, &te) {
		switch {
		case te.Code == 401 || te.Code == 404:
			return "Telegram 不认这个 token（可能已在 BotFather 里重新生成），请重新填写"
		case strings.Contains(te.Desc, "webhook"):
			return "这个机器人设置了 webhook，面板收不到它的消息。请换一个专门给面板用的机器人"
		case te.Code == 409:
			return "这个机器人的 token 还在别的程序里收消息，请换一个专门给面板用的机器人"
		}
		return "Telegram 返回错误：" + te.Desc
	}
	return "连不上 Telegram：" + err.Error()
}

func (a *App) tgSend(ctx context.Context, token string, chat int64, text string, buttons [][2]string) {
	p := map[string]any{"chat_id": chat, "text": text, "disable_web_page_preview": true}
	if len(buttons) > 0 {
		row := []map[string]string{}
		for _, b := range buttons {
			row = append(row, map[string]string{"text": b[0], "callback_data": b[1]})
		}
		p["reply_markup"] = map[string]any{"inline_keyboard": [][]map[string]string{row}}
	}
	if err := a.tg.call(ctx, token, "sendMessage", p, nil); err != nil {
		log.Printf("telegram: send: %v", err)
	}
}

// tgDone replaces the message with the buttons by text (the buttons go).
func (a *App) tgDone(ctx context.Context, token string, c *tgCallback, text string) {
	a.tg.call(ctx, token, "answerCallbackQuery", map[string]any{"callback_query_id": c.ID}, nil)
	if c.Message != nil {
		a.tg.call(ctx, token, "editMessageText", map[string]any{"chat_id": c.Message.Chat.ID, "message_id": c.Message.MessageID, "text": text}, nil)
	}
}

// ---------------- settings ----------------

func (a *App) tgToken() string {
	s := a.store.Get()
	if s == nil || s.Settings["tg_bot_token"] == "" {
		return ""
	}
	b, err := a.open(s.Settings["tg_bot_token"])
	if err != nil {
		return ""
	}
	return string(b)
}

func (a *App) tgBotName() string {
	s := a.store.Get()
	if s == nil {
		return ""
	}
	return s.Settings["tg_bot_name"]
}

func (a *App) tgEnabled() bool { return a.tgBotName() != "" && a.tgToken() != "" }

type tgMe struct {
	Available bool   `json:"available"` // the panel has a bot
	Bound     bool   `json:"bound"`
	Name      string `json:"name,omitempty"`
}

func (a *App) tgAdminView() map[string]any {
	a.tg.mu.Lock()
	defer a.tg.mu.Unlock()
	v := map[string]any{"bot": a.tgBotName(), "token_set": a.tgToken() != "", "polling": a.tg.polling}
	if a.tg.err != "" {
		v["error"], v["error_at"] = a.tg.err, a.tg.errAt
	}
	return v
}

// handleAdminTG: set the bot (checked with Telegram first) or remove it.
// The token is write-only.
func (a *App) handleAdminTG(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Token string `json:"token"`
		Clear bool   `json:"clear"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	vals := map[string]string{"tg_bot_token": "", "tg_bot_name": ""}
	if !req.Clear {
		token := strings.TrimSpace(req.Token)
		if !tgTokenRe.MatchString(token) {
			writeErr(w, userErr(400, "token 格式不对：应该像 123456789:AA… 这样，从 @BotFather 复制完整"))
			return
		}
		if !a.limits.allow("tgset:"+u.Email, 10, 10*time.Minute) {
			writeErr(w, userErr(429, "尝试次数太多，请稍后再试"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		var me tgUser
		if err := a.tg.call(ctx, token, "getMe", map[string]any{}, &me); err != nil {
			writeErr(w, userErr(400, tgProblem(err)))
			return
		}
		if !me.IsBot || me.Username == "" {
			writeErr(w, userErr(400, "这个 token 不是机器人的"))
			return
		}
		sealed, err := a.seal([]byte(token))
		if err != nil {
			writeErr(w, err)
			return
		}
		vals = map[string]string{"tg_bot_token": sealed, "tg_bot_name": me.Username}
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		for k, v := range vals {
			if _, err := tx.ExecContext(r.Context(), `INSERT INTO settings (k, v) VALUES (?,?) ON DUPLICATE KEY UPDATE v=VALUES(v)`, k, v); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	if req.Clear {
		a.tg.mu.Lock()
		a.tg.err = ""
		a.tg.mu.Unlock()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "bot": vals["tg_bot_name"]})
}

// ---------------- the bot ----------------

func (a *App) tgRun(ctx context.Context) {
	me := machineID()
	if len(me) > 64 {
		me = me[:64]
	}
	var offset int64
	last, cmds := "", ""
	wait := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	for ctx.Err() == nil {
		token := a.tgToken()
		if token == "" {
			a.tg.idle()
			if !wait(15 * time.Second) {
				return
			}
			continue
		}
		if token != last {
			offset, last = 0, token
		}
		if !a.tgLease(ctx, me) {
			a.tg.idle()
			if !wait(30 * time.Second) {
				return
			}
			continue
		}
		var ups []tgUpdate
		pctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		err := a.tg.call(pctx, token, "getUpdates", map[string]any{"offset": offset, "timeout": 25, "allowed_updates": []string{"message", "callback_query"}}, &ups)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			a.tg.fail(tgProblem(err))
			if !wait(10 * time.Second) {
				return
			}
			continue
		}
		a.tg.ok()
		if cmds != token {
			cmds = token
			a.tg.call(ctx, token, "setMyCommands", map[string]any{"commands": []map[string]string{
				{"command": "menu", "description": "菜单"},
				{"command": "traffic", "description": "剩余流量"},
				{"command": "servers", "description": "服务器负载"},
				{"command": "buy", "description": "下单"},
			}}, nil)
			a.tg.call(ctx, token, "setMyCommands", map[string]any{"scope": map[string]string{"type": "all_group_chats"}, "commands": []map[string]string{
				{"command": "servers", "description": "服务器负载"},
			}}, nil)
		}
		for _, u := range ups {
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			a.tgHandle(hctx, token, u)
			cancel()
		}
		a.tgSweep(ctx, token)
	}
}

// tgLease: true while this panel (machine id me) is the one reading the
// bot's messages.
func (a *App) tgLease(ctx context.Context, me string) bool {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Assignments run left to right: since moves only if holder is ours now.
	if _, err := a.db.ExecContext(cctx, `INSERT INTO leases (name, holder, since) VALUES (?, ?, UTC_TIMESTAMP())
		ON DUPLICATE KEY UPDATE
		holder = IF(holder = VALUES(holder) OR since < UTC_TIMESTAMP() - INTERVAL `+strconv.Itoa(tgLeaseHold)+` SECOND, VALUES(holder), holder),
		since = IF(holder = VALUES(holder), VALUES(since), since)`, tgLeaseName, me); err != nil {
		return false
	}
	var holder string
	if err := a.db.QueryRowContext(cctx, `SELECT holder FROM leases WHERE name=?`, tgLeaseName).Scan(&holder); err != nil {
		return false
	}
	return holder == me
}

type tgRequest struct {
	hash    string
	kind    string // "bind" or "login"
	userID  int64
	browser string
	status  string // new, asked, ok, used, denied, nouser, taken, disabled
	tgID    int64
	ip, ua  string
	created time.Time
	expires time.Time
}

func (a *App) tgLoad(ctx context.Context, code string) (*tgRequest, error) {
	q := &tgRequest{hash: sha256Hex(code)}
	err := a.db.QueryRowContext(ctx, `SELECT kind, user_id, browser_hash, status, tg_id, ip, ua, created_at, expires_at FROM tg_auth WHERE code_hash=?`, q.hash).
		Scan(&q.kind, &q.userID, &q.browser, &q.status, &q.tgID, &q.ip, &q.ua, &q.created, &q.expires)
	if err != nil {
		return nil, err
	}
	return q, nil
}

// tgMove changes a request's status if it is still in from.
func (a *App) tgMove(ctx context.Context, q *tgRequest, from, to string, set string, args ...any) bool {
	sqlText := `UPDATE tg_auth SET status=?` + set + ` WHERE code_hash=? AND status=?`
	all := append([]any{to}, args...)
	all = append(all, q.hash, from)
	res, err := a.db.ExecContext(ctx, sqlText, all...)
	if err != nil {
		log.Printf("telegram: %v", err)
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

func (a *App) tgHandle(ctx context.Context, token string, up tgUpdate) {
	if m := up.Message; m != nil && m.From != nil && !m.From.IsBot {
		switch m.Chat.Type {
		case "private":
			if !a.limits.allow("tg:"+strconv.FormatInt(m.From.ID, 10), 20, time.Minute) {
				return
			}
			a.tgOnMessage(ctx, token, m)
		case "group", "supergroup":
			a.tgOnGroupMessage(ctx, token, m)
		}
	}
	if c := up.Callback; c != nil {
		if !a.limits.allow("tg:"+strconv.FormatInt(c.From.ID, 10), 20, time.Minute) {
			a.tg.call(ctx, token, "answerCallbackQuery", map[string]any{"callback_query_id": c.ID, "text": "操作太频繁，请稍后再试"}, nil)
			return
		}
		a.tgOnCallback(ctx, token, c)
	}
}

func (a *App) tgOnMessage(ctx context.Context, token string, m *tgMessage) {
	from := *m.From
	if cmd := tgMenuCommand(m.Text); cmd != "" {
		a.tgMenu(ctx, token, m.Chat.ID, from.ID, nil, cmd)
		return
	}
	f := strings.Fields(m.Text)
	if len(f) < 2 || f[0] != "/start" {
		a.tgMenu(ctx, token, m.Chat.ID, from.ID, nil, "menu")
		return
	}
	p := tgPayloadRe.FindStringSubmatch(f[1])
	if p == nil {
		a.tgMenu(ctx, token, m.Chat.ID, from.ID, nil, "menu")
		return
	}
	q, err := a.tgLoad(ctx, p[2])
	gone := "这个链接已经失效了。请回到面板重新操作。"
	if err != nil || q.status != "new" || time.Now().After(q.expires) || (p[1] == "b") != (q.kind == "bind") {
		a.tgSend(ctx, token, m.Chat.ID, gone, nil)
		return
	}
	s := a.store.Get()
	if q.kind == "bind" {
		u := s.Users[q.userID]
		if u == nil {
			a.tgSend(ctx, token, m.Chat.ID, gone, nil)
			return
		}
		if other := s.UserByTG(from.ID); other != nil && other.ID != u.ID {
			a.tgMove(ctx, q, "new", "taken", ", tg_id=?", from.ID)
			a.tgSend(ctx, token, m.Chat.ID, "这个 Telegram 账号已经绑定了面板账号 "+other.Email+"。一个 Telegram 账号只能绑定一个面板账号，请先在那个账号的「账号」页解绑。", nil)
			return
		}
		if !a.tgMove(ctx, q, "new", "asked", ", tg_id=?", from.ID) {
			a.tgSend(ctx, token, m.Chat.ID, gone, nil)
			return
		}
		a.tgSend(ctx, token, m.Chat.ID, "要把这个 Telegram 账号绑定到面板账号 "+u.Email+" 吗？\n\n绑定后可以用 Telegram 登录这个账号。",
			[][2]string{{"✅ 确认绑定", "b:" + p[2]}, {"取消", "x:" + p[2]}})
		return
	}
	u := s.UserByTG(from.ID)
	if u == nil {
		a.store.reloadNow() // not in the cache yet?
		u = a.store.Get().UserByTG(from.ID)
	}
	if u == nil {
		a.tgMove(ctx, q, "new", "nouser", ", tg_id=?", from.ID)
		a.tgSend(ctx, token, m.Chat.ID, "这个 Telegram 账号还没有绑定面板账号。\n\n请先用密码登录面板，在「账号」页绑定 Telegram。", nil)
		return
	}
	if u.Disabled {
		a.tgMove(ctx, q, "new", "disabled", ", tg_id=?, user_id=?", from.ID, u.ID)
		a.tgSend(ctx, token, m.Chat.ID, "面板账号 "+u.Email+" 已被停用，不能登录。", nil)
		return
	}
	if !a.tgMove(ctx, q, "new", "asked", ", tg_id=?, user_id=?", from.ID, u.ID) {
		a.tgSend(ctx, token, m.Chat.ID, gone, nil)
		return
	}
	text := "登录请求\n\n账号：" + u.Email + "\nIP：" + orStr(q.ip, "未知") + "\n浏览器：" + uaSummary(q.ua) + "\n时间：" + q.created.In(tgZone).Format("2006-01-02 15:04:05") + "（UTC+8）\n\n只有你自己刚刚在浏览器里点了「用 Telegram 登录」才确认。如果这个链接是别人发给你的，点确认会让对方登录你的账号，请点「不是我」。"
	a.tgSend(ctx, token, m.Chat.ID, text, [][2]string{{"✅ 确认登录", "l:" + p[2]}, {"❌ 不是我", "x:" + p[2]}})
}

func (a *App) tgOnCallback(ctx context.Context, token string, c *tgCallback) {
	if c.Message != nil && c.Message.Chat.Type != "private" {
		a.tgGroupCallback(ctx, token, c)
		return
	}
	if strings.HasPrefix(c.Data, "m:") {
		a.tgMenuCallback(ctx, token, c)
		return
	}
	p := tgCbRe.FindStringSubmatch(c.Data)
	if p == nil {
		a.tg.call(ctx, token, "answerCallbackQuery", map[string]any{"callback_query_id": c.ID}, nil)
		return
	}
	q, err := a.tgLoad(ctx, p[2])
	if err != nil || q.tgID != c.From.ID || q.status != "asked" || time.Now().After(q.expires) {
		a.tgDone(ctx, token, c, "这个请求已经失效了。请回到面板重新操作。")
		return
	}
	s := a.store.Get()
	u := s.Users[q.userID]
	if u == nil {
		a.tgDone(ctx, token, c, "这个请求已经失效了。请回到面板重新操作。")
		return
	}
	switch {
	case p[1] == "x":
		a.tgMove(ctx, q, "asked", "denied", "")
		if q.kind == "login" {
			a.tgDone(ctx, token, c, "已拒绝这次登录（账号 "+u.Email+"，IP "+orStr(q.ip, "未知")+"），对方没有登录。")
		} else {
			a.tgDone(ctx, token, c, "已取消绑定。")
		}
	case p[1] == "l" && q.kind == "login":
		if u.Disabled || u.TGID != c.From.ID {
			a.tgMove(ctx, q, "asked", "denied", "")
			a.tgDone(ctx, token, c, "这个请求已经失效了。请回到面板重新操作。")
			return
		}
		if !a.tgMove(ctx, q, "asked", "ok", "") {
			a.tgDone(ctx, token, c, "这个请求已经失效了。请回到面板重新操作。")
			return
		}
		a.tgDone(ctx, token, c, "✅ 已确认登录 "+u.Email+"。\n\n回到浏览器就能看到已登录。")
	case p[1] == "b" && q.kind == "bind":
		name := c.From.display()
		err := a.writeTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE users SET tg_id=?, tg_name=? WHERE id=?`, c.From.ID, name, u.ID)
			return err
		})
		if err != nil {
			if isDuplicate(err) {
				a.tgMove(ctx, q, "asked", "taken", "")
				a.tgDone(ctx, token, c, "这个 Telegram 账号已经绑定了另一个面板账号。请先在那个账号的「账号」页解绑。")
				return
			}
			a.tgDone(ctx, token, c, "数据库暂时连不上，没有绑定成功。请回到面板重新操作。")
			return
		}
		a.tgMove(ctx, q, "asked", "ok", "")
		a.tgDone(ctx, token, c, "✅ 已绑定到面板账号 "+u.Email+"。\n\n以后可以在登录页选「用 Telegram 登录」。")
	default:
		a.tgDone(ctx, token, c, "这个请求已经失效了。请回到面板重新操作。")
	}
}

// orStr: s, or def when s is empty.
func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// uaSummary: "Chrome · macOS" from a User-Agent.
func uaSummary(ua string) string {
	has := func(s ...string) bool {
		for _, x := range s {
			if strings.Contains(ua, x) {
				return true
			}
		}
		return false
	}
	b := ""
	switch {
	case has("MicroMessenger"):
		b = "微信"
	case has("Edg/", "EdgA/", "EdgiOS/"):
		b = "Edge"
	case has("OPR/"):
		b = "Opera"
	case has("Firefox/", "FxiOS/"):
		b = "Firefox"
	case has("Chrome/", "CriOS/"):
		b = "Chrome"
	case has("Safari/"):
		b = "Safari"
	}
	o := ""
	switch {
	case has("iPhone", "iPad"):
		o = "iOS"
	case has("Android"):
		o = "Android"
	case has("Windows"):
		o = "Windows"
	case has("Macintosh", "Mac OS X"):
		o = "macOS"
	case has("Linux"):
		o = "Linux"
	}
	switch {
	case b != "" && o != "":
		return b + " · " + o
	case b != "" || o != "":
		return b + o
	}
	return "未知"
}

// ---------------- browser side ----------------

type tgStartResp struct {
	Code      string `json:"code"`
	Secret    string `json:"secret"`
	Link      string `json:"link"`
	QR        string `json:"qr"`
	ExpiresIn int    `json:"expires_in"`
	Bot       string `json:"bot"`
}

func (a *App) tgStart(r *http.Request, kind string, uid int64) (*tgStartResp, error) {
	bot := a.tgBotName()
	if bot == "" || a.tgToken() == "" {
		return nil, userErr(404, "面板还没有设置 Telegram 机器人")
	}
	code, secret := randomHex(16), randomHex(32)
	ttl, prefix := tgLoginTTL, "l_"
	if kind == "bind" {
		ttl, prefix = tgBindTTL, "b_"
	}
	ua := r.UserAgent()
	if len(ua) > 200 {
		ua = ua[:200]
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO tg_auth (code_hash, kind, user_id, browser_hash, ip, ua, created_at, expires_at) VALUES (?,?,?,?,?,?,?,?)`,
		sha256Hex(code), kind, uid, sha256Hex(secret), clientIP(r), strings.ToValidUTF8(ua, ""), now, now.Add(ttl)); err != nil {
		return nil, errDB
	}
	link := "https://t.me/" + bot + "?start=" + prefix + code
	png, err := qrcode.Encode(link, qrcode.Medium, 320)
	if err != nil {
		return nil, err
	}
	return &tgStartResp{Code: code, Secret: secret, Link: link, Bot: bot, ExpiresIn: int(ttl.Seconds()),
		QR: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}, nil
}

// handleTGInfo: is Telegram login offered (for the login page).
func (a *App) handleTGInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"enabled": a.tgEnabled()})
}

func (a *App) handleTGLogin(w http.ResponseWriter, r *http.Request) {
	if !a.limits.allow("tglogin:"+clientIP(r), 10, 10*time.Minute) {
		writeErr(w, userErr(429, "尝试次数太多，请 10 分钟后再试"))
		return
	}
	resp, err := a.tgStart(r, "login", 0)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, resp)
}

func (a *App) handleTGBind(w http.ResponseWriter, r *http.Request, u *authUser) {
	if u.TGID != 0 {
		writeErr(w, userErr(409, "已经绑定了 Telegram；要换一个，请先解绑"))
		return
	}
	if !a.limits.allow("tgbind:"+strconv.FormatInt(u.ID, 10), 10, 10*time.Minute) {
		writeErr(w, userErr(429, "尝试次数太多，请 10 分钟后再试"))
		return
	}
	resp, err := a.tgStart(r, "bind", u.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, resp)
}

func (a *App) handleTGUnbind(w http.ResponseWriter, r *http.Request, u *authUser) {
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(r.Context(), `UPDATE users SET tg_id=NULL, tg_name='' WHERE id=?`, u.ID)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleTGPoll: the page asks how its request is going. A confirmed login
// gets its session here, once.
func (a *App) handleTGPoll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code   string `json:"code"`
		Secret string `json:"secret"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if !a.limits.allow("tgpoll:"+clientIP(r), 120, time.Minute) {
		writeErr(w, userErr(429, "请求太频繁，请稍后再试"))
		return
	}
	reply := func(status, msg string) {
		writeJSON(w, 200, map[string]any{"status": status, "msg": msg})
	}
	q, err := a.tgLoad(r.Context(), req.Code)
	if err == sql.ErrNoRows || (err == nil && subtle.ConstantTimeCompare([]byte(q.browser), []byte(sha256Hex(req.Secret))) != 1) {
		reply("expired", "这次请求已失效，请重新发起")
		return
	}
	if err != nil {
		writeErr(w, errDB)
		return
	}
	now := time.Now()
	switch q.status {
	case "new", "asked":
		if now.After(q.expires) {
			reply("expired", "已超时，请重新发起")
			return
		}
		writeJSON(w, 200, map[string]any{"status": "wait", "asked": q.status == "asked", "expires_in": int(time.Until(q.expires).Seconds())})
	case "ok":
		if q.kind == "bind" {
			name := ""
			if u := a.store.Get().Users[q.userID]; u != nil {
				name = u.TGName
			}
			writeJSON(w, 200, map[string]any{"status": "ok", "name": name})
			return
		}
		if now.After(q.expires.Add(time.Minute)) || !a.tgMove(r.Context(), q, "ok", "used", "") {
			reply("expired", "这次登录已失效，请重新发起")
			return
		}
		u := a.store.Get().Users[q.userID]
		if u == nil || u.Disabled || u.TGID != q.tgID {
			reply("denied", "这个账号现在不能登录")
			return
		}
		if err := a.startSession(w, r, u.ID); err != nil {
			writeErr(w, err)
			return
		}
		reply("ok", "")
	case "nouser":
		reply("nouser", "这个 Telegram 账号还没有绑定面板账号。请先用密码登录，在「账号」页绑定 Telegram。")
	case "taken":
		reply("taken", "这个 Telegram 账号已经绑定了另一个面板账号，请先在那个账号里解绑。")
	case "disabled":
		reply("denied", "账号已被停用")
	case "denied":
		if q.kind == "bind" {
			reply("denied", "已在 Telegram 里取消绑定")
		} else {
			reply("denied", "已在 Telegram 里拒绝这次登录")
		}
	default:
		reply("expired", "这次请求已失效，请重新发起")
	}
}
