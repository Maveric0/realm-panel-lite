package app

import (
	"context"
	"database/sql"
	"net/http"
	"net/mail"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const sessionCookie = "rp_session"
const sessionTTL = 30 * 24 * time.Hour

// rateLimiter is per server and in memory: enough to stop password guessing
// and mass registration without touching the database.
type rateLimiter struct {
	mu sync.Mutex
	m  map[string][]time.Time
}

func newRateLimiter() *rateLimiter { return &rateLimiter{m: map[string][]time.Time{}} }

func (l *rateLimiter) allow(key string, n int, per time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	kept := l.m[key][:0]
	for _, t := range l.m[key] {
		if now.Sub(t) < per {
			kept = append(kept, t)
		}
	}
	if len(kept) >= n {
		l.m[key] = kept
		return false
	}
	l.m[key] = append(kept, now)
	if len(l.m) > 100000 { // bound memory under attack
		l.m = map[string][]time.Time{}
	}
	return true
}

type authUser struct {
	*User
	Admin bool
}

func (a *App) currentUser(r *http.Request) *authUser {
	c, err := r.Cookie(sessionCookie)
	if err != nil || len(c.Value) != 64 {
		return nil
	}
	h := sha256Hex(c.Value)
	s := a.store.Get()
	if s == nil {
		return nil
	}
	sess := s.Sessions[h]
	if sess == nil {
		// Not in the cache (a cache restored from disk, say): ask the database
		// once, then keep it in the cache. Unknown tokens are rate limited.
		if !a.limits.allow("sessmiss:"+clientIP(r), 30, time.Minute) {
			return nil
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		var uid int64
		var exp time.Time
		if err := a.db.QueryRowContext(ctx, `SELECT user_id, expires_at FROM sessions WHERE token_hash=?`, h).Scan(&uid, &exp); err != nil {
			return nil
		}
		sess = &Session{UserID: uid, Expires: exp}
		a.store.addSession(h, sess)
		if s.Users[uid] == nil {
			a.store.reloadNow() // user not in the cache yet
			s = a.store.Get()
		}
	}
	if !sess.Expires.After(time.Now()) {
		return nil
	}
	u := s.Users[sess.UserID]
	if u == nil || u.Disabled {
		return nil
	}
	return &authUser{User: u, Admin: a.cfg.IsAdmin(u.Email)}
}

func (a *App) auth(h func(http.ResponseWriter, *http.Request, *authUser)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := a.currentUser(r)
		if u == nil {
			writeErr(w, userErr(401, "请先登录"))
			return
		}
		h(w, r, u)
	}
}

func (a *App) admin(h func(http.ResponseWriter, *http.Request, *authUser)) http.HandlerFunc {
	return a.auth(func(w http.ResponseWriter, r *http.Request, u *authUser) {
		if !u.Admin {
			writeErr(w, userErr(403, "需要管理员权限"))
			return
		}
		h(w, r, u)
	})
}

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func normEmail(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) > 190 {
		return "", false
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s || !strings.Contains(s[strings.LastIndex(s, "@"):], ".") {
		return "", false
	}
	return s, true
}

func validPassword(p string) error {
	if len(p) < 8 || len(p) > 72 {
		return userErr(400, "密码长度要在 8 到 72 个字符之间")
	}
	return nil
}

func (a *App) handleRegister(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if err := readJSON(r, &c); err != nil {
		writeErr(w, err)
		return
	}
	email, ok := normEmail(c.Email)
	if !ok {
		writeErr(w, userErr(400, "邮箱格式不对"))
		return
	}
	if err := validPassword(c.Password); err != nil {
		writeErr(w, err)
		return
	}
	if !registerOpen(a.store.Get()) {
		writeErr(w, userErr(403, "注册已关闭，请联系管理员开通账号"))
		return
	}
	if !a.limits.allow("reg:"+clientIP(r), 5, time.Hour) {
		writeErr(w, userErr(429, "注册太频繁，请一小时后再试"))
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(c.Password), 11)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx := r.Context()
	var uid int64
	err = a.writeTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO users (email, pass_hash, created_at, grp) VALUES (?, ?, UTC_TIMESTAMP(), ?)`, email, string(hash), newUserGroup(a.store.Get()))
		if err != nil {
			if isDuplicate(err) {
				return userErr(409, "这个邮箱已经注册过了")
			}
			return errDB
		}
		uid, _ = res.LastInsertId()
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := a.startSession(w, r, uid); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if err := readJSON(r, &c); err != nil {
		writeErr(w, err)
		return
	}
	email := normLogin(c.Email) // an email, or a user name an admin gave out
	if !a.limits.allow("login:"+clientIP(r), 10, 10*time.Minute) || !a.limits.allow("login:"+email, 10, 10*time.Minute) {
		writeErr(w, userErr(429, "尝试次数太多，请 10 分钟后再试"))
		return
	}
	s := a.store.Get()
	if s == nil {
		writeErr(w, errDB)
		return
	}
	u := s.UserByEmail(email)
	if u == nil {
		// Not in the cache yet?
		a.store.reloadNow()
		u = a.store.Get().UserByEmail(email)
	}
	if u == nil || bcrypt.CompareHashAndPassword([]byte(u.PassHash), []byte(c.Password)) != nil {
		writeErr(w, userErr(401, "账号或密码不对"))
		return
	}
	if u.Disabled {
		writeErr(w, userErr(403, "账号已被停用"))
		return
	}
	if err := a.startSession(w, r, u.ID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// startSession writes the session straight to the database and adds it to
// the cache, without bumping the cache version.
func (a *App) startSession(w http.ResponseWriter, r *http.Request, uid int64) error {
	token := randomHex(32)
	h := sha256Hex(token)
	exp := time.Now().Add(sessionTTL).UTC().Truncate(time.Second)
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO sessions (token_hash, user_id, expires_at, created_at) VALUES (?, ?, ?, UTC_TIMESTAMP())`, h, uid, exp); err != nil {
		return errDB
	}
	a.store.addSession(h, &Session{UserID: uid, Expires: exp})
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", Expires: exp, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	return nil
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && len(c.Value) == 64 {
		h := sha256Hex(c.Value)
		a.writeTx(r.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(r.Context(), `DELETE FROM sessions WHERE token_hash=?`, h)
			return err
		})
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handlePassword(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if !a.limits.allow("pw:"+u.Email, 10, 10*time.Minute) {
		writeErr(w, userErr(429, "尝试次数太多，请稍后再试"))
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PassHash), []byte(req.Old)) != nil {
		writeErr(w, userErr(400, "原密码不对"))
		return
	}
	if err := validPassword(req.New); err != nil {
		writeErr(w, err)
		return
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(req.New), 11)
	keep := ""
	if c, err := r.Cookie(sessionCookie); err == nil {
		keep = sha256Hex(c.Value)
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `UPDATE users SET pass_hash=? WHERE id=?`, string(hash), u.ID); err != nil {
			return err
		}
		// Sign out everywhere else.
		_, err := tx.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id=? AND token_hash<>?`, u.ID, keep)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

type meResponse struct {
	Email       string      `json:"email"`
	Admin       bool        `json:"admin"`
	Plan        *Plan       `json:"plan"`
	PlanExpires *time.Time  `json:"plan_expires"`
	Ports       int         `json:"ports"`
	RulesUsed   int         `json:"rules_used"`
	PortMin     int         `json:"port_min"`
	PortMax     int         `json:"port_max"`
	HealthPort  int         `json:"health_port,omitempty"` // administrators only: for the agent install command
	Domain      string      `json:"domain"`
	Traffic     trafficInfo `json:"traffic"`
	// EntriesHidden: no plan or no traffic left; /api/entries gives no
	// domains or IPs and the monitor page no server addresses.
	EntriesHidden bool `json:"entries_hidden"`
	TG            tgMe `json:"tg"`
}

func (a *App) allowedPorts(s *Snapshot, u *authUser) int {
	if u.Admin {
		return 1 << 20
	}
	return portsFor(u.User, s.PlanOf(u.User, time.Now()))
}

func (a *App) handleMe(w http.ResponseWriter, r *http.Request, u *authUser) {
	s := a.store.Get()
	resp := meResponse{Email: u.Email, Admin: u.Admin, Ports: a.allowedPorts(s, u), RulesUsed: len(s.UserRules(u.ID)),
		PortMin: a.cfg.PortMin, PortMax: a.cfg.PortMax, Domain: a.cfg.Domain, Traffic: a.trafficOf(s, u.User, time.Now()),
		EntriesHidden: !a.canSeeEntries(s, u), TG: tgMe{Available: a.tgEnabled(), Bound: u.TGID != 0, Name: u.TGName}}
	if u.Admin {
		resp.HealthPort = a.cfg.HealthPort
	}
	if u.MeterBought > 0 {
		resp.Traffic.Lots = a.trafficLots(r.Context(), u.ID)
	}
	if p := s.PlanOf(u.User, time.Now()); p != nil {
		resp.Plan = p
		if !p.Metered {
			resp.PlanExpires = u.PlanExpires
		}
	} else if u.PlanExpires != nil && u.PlanID != 0 {
		resp.PlanExpires = u.PlanExpires // expired; the page shows the grace period
	}
	writeJSON(w, 200, resp)
}
