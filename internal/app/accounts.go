package app

import (
	"crypto/rand"
	"database/sql"
	"log"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// Registration can be closed from the admin pages. Then only admins add
// accounts (handleAdminUserCreate); the register page tells people whom to
// contact instead.
const settingRegisterClosed = "register_closed"

func registerOpen(s *Snapshot) bool {
	return s == nil || s.Settings[settingRegisterClosed] != "1"
}

// handleRegisterStatus is public: the register page asks it before showing
// the form.
func (a *App) handleRegisterStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"open": registerOpen(a.store.Get())})
}

func (a *App) handleAdminRegister(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Open *bool `json:"open"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Open == nil {
		writeErr(w, userErr(400, "缺少 open"))
		return
	}
	v := "1"
	if *req.Open {
		v = "0"
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(r.Context(), `INSERT INTO settings (k, v) VALUES (?,?) ON DUPLICATE KEY UPDATE v=VALUES(v)`, settingRegisterClosed, v)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "open": *req.Open})
}

// New users (registered or added by an admin) go to this group.
const settingNewUserGroup = "new_user_group"

// newUserGroup: the group new users join; the default group when unset or
// when that group is gone.
func newUserGroup(s *Snapshot) int {
	if s == nil {
		return defaultGroup
	}
	g, _ := strconv.Atoi(s.Settings[settingNewUserGroup])
	return s.groupID(g)
}

// handleAdminNewUserGroup: PUT /api/admin/new-user-group {group}. Like moving
// users there, the group needs servers and an entry domain.
func (a *App) handleAdminNewUserGroup(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Group int `json:"group"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	s := a.store.Get()
	g := s.Groups[req.Group]
	if g == nil {
		writeErr(w, userErr(400, "分组不存在"))
		return
	}
	if len(a.hub.groupServers(g.ID)) == 0 {
		writeErr(w, userErr(409, "「"+g.Name+"」还没有服务器，新用户进去没法用。请先在「服务器」里把服务器分到这个组"))
		return
	}
	if len(domainRegionsIn(s, g.ID)) == 0 {
		writeErr(w, userErr(409, "「"+g.Name+"」还没有入口域名，新用户进去没有地址可连。请先在「入口域名」里给这个组加一个"))
		return
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(r.Context(), `INSERT INTO settings (k, v) VALUES (?,?) ON DUPLICATE KEY UPDATE v=VALUES(v)`, settingNewUserGroup, strconv.Itoa(g.ID))
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	log.Printf("new users now join group %s", g.Name)
	writeJSON(w, 200, map[string]any{"ok": true, "group": g.ID})
}

// Accounts added by an admin may use a plain user name instead of an email.
// It lives in the same column, so it logs in the same way.
var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{1,31}$`)

func normUsername(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if strings.Contains(s, "@") {
		return normEmail(s)
	}
	return s, usernameRe.MatchString(s)
}

// normLogin is what the login form's first field is looked up by: an email
// or a user name.
func normLogin(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) > 190 {
		return ""
	}
	return s
}

// Easy to read aloud and type: no 0/O, 1/l/I.
const passwordChars = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789"

func generatePassword(n int) string {
	b := make([]byte, n)
	max := big.NewInt(int64(len(passwordChars)))
	for i := range b {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic(err)
		}
		b[i] = passwordChars[k.Int64()]
	}
	return string(b)
}

// handleAdminUserCreate adds an account with a generated password. The
// password is returned once, in this response, and never stored in the clear.
func (a *App) handleAdminUserCreate(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Username string `json:"username"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	name, ok := normUsername(req.Username)
	if !ok {
		writeErr(w, userErr(400, "用户名只能用小写字母、数字和 _ . -，2 到 32 位，以字母或数字开头；也可以填邮箱"))
		return
	}
	pw := generatePassword(12)
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), 11)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx := r.Context()
	var uid int64
	err = a.writeTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO users (email, pass_hash, created_at, grp) VALUES (?, ?, UTC_TIMESTAMP(), ?)`, name, string(hash), newUserGroup(a.store.Get()))
		if err != nil {
			if isDuplicate(err) {
				return userErr(409, "用户名「"+name+"」已经有人用了")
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
	writeJSON(w, 200, map[string]any{"id": uid, "username": name, "password": pw})
}
