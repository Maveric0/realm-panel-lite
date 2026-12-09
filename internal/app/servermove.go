package app

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"sort"
	"time"
)

// Moving a server to another group happens in two steps, so no client is
// sent to the wrong rule: ports are unique within a group only, and the new
// group may use a port the old one does too.
//
//  1. Its addresses come off the old group's entry domain at once, while it
//     keeps forwarding the old group's rules for clients that still have
//     the old answer (or connect by IP).
//  2. serverMoveWait later it switches: the new group's rules, and the new
//     group's entry domain.
//
// An administrator can switch at once or cancel meanwhile. Pending moves are
// in the server_moves table, so a panel restart keeps them.

const serverMoveWait = 45 * time.Minute

// ServerMove: a server on its way to another group.
type ServerMove struct {
	From     int       `json:"from"`
	To       int       `json:"to"`
	SwitchAt time.Time `json:"switch_at"`
}

// movingIPs: the addresses of servers on their way to another group. DNS
// keeps them off every entry name (the old group's: they are leaving it;
// the new group's: they do not run its rules yet).
func (h *Hub) movingIPs() map[string]bool {
	out := map[string]bool{}
	s := h.a.store.Get()
	if s == nil || len(s.ServerMoves) == 0 {
		return out
	}
	for _, r := range h.online() {
		if _, ok := s.ServerMoves[r.ServerID]; !ok {
			continue
		}
		if r.IPv4 != "" {
			out[r.IPv4] = true
		}
		if r.IPv6 != "" {
			out[r.IPv6] = true
		}
	}
	return out
}

// dnsOffIPs: the addresses of servers an admin keeps off the entry names.
// They keep forwarding; DNS just stops sending new clients there.
func (h *Hub) dnsOffIPs() map[string]bool {
	out := map[string]bool{}
	s := h.a.store.Get()
	if s == nil || len(s.ServerDNSOff) == 0 {
		return out
	}
	for _, r := range h.online() {
		if !s.ServerDNSOff[r.ServerID] {
			continue
		}
		if r.IPv4 != "" {
			out[r.IPv4] = true
		}
		if r.IPv6 != "" {
			out[r.IPv6] = true
		}
	}
	return out
}

// handleAdminServerDNS: PUT /api/admin/servers/{id}/dns {on}: whether the
// entry names resolve to this server. Off, it keeps forwarding every rule;
// only new lookups stop getting it. The last server of its group and
// region still on the names (with an IPv4 not blocked from mainland China)
// cannot be turned off.
func (a *App) handleAdminServerDNS(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		On bool `json:"on"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	id := r.PathValue("id")
	if !agentIDRe.MatchString(id) {
		writeErr(w, userErr(400, "服务器不存在"))
		return
	}
	s := a.store.Get()
	if !req.On && !s.ServerDNSOff[id] {
		var mine agentReport
		others := 0
		for _, x := range a.hub.online() {
			if x.ServerID == id {
				mine = x
			}
		}
		pl := a.hub.placeOf(id, mine.Region)
		for _, x := range a.hub.online() {
			// A server whose IPv4 is blocked from mainland China is off the A
			// names (or only left there as the last record): it does not count.
			if x.ServerID != id && !s.ServerDNSOff[x.ServerID] && s.ServerMoves[x.ServerID] == nil &&
				!x.v4Blocked() && a.hub.placeOf(x.ServerID, x.Region) == pl {
				others++
			}
		}
		if others == 0 {
			writeErr(w, userErr(409, "它是"+a.placeName(pl)+"唯一在解析、IPv4 没被墙的在线服务器，关掉后入口域名就没有可用的地址了。请先让同组同地区的另一台服务器在线、开着解析且 IPv4 没被墙"))
			return
		}
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		if req.On {
			_, err := tx.ExecContext(r.Context(), `DELETE FROM server_dns_off WHERE server_id=?`, id)
			return err
		}
		_, err := tx.ExecContext(r.Context(), `INSERT IGNORE INTO server_dns_off (server_id, created_at) VALUES (?, UTC_TIMESTAMP())`, id)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	log.Printf("server %s: DNS %s by %s", a.hub.nameOf(id), map[bool]string{true: "on", false: "off"}[req.On], u.Email)
	if a.dns != nil {
		a.dns.kick()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// setServerGroup: the server is in group g from now on (runs in tx).
func setServerGroup(ctx context.Context, tx *sql.Tx, id string, g int) error {
	if g == defaultGroup {
		_, err := tx.ExecContext(ctx, `DELETE FROM server_groups WHERE server_id=?`, id)
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO server_groups (server_id, grp) VALUES (?,?) ON DUPLICATE KEY UPDATE grp=VALUES(grp)`, id, g)
	return err
}

// finishServerMoves switches the servers whose wait is over (run with the
// hub loop, every 30 seconds).
func (a *App) finishServerMoves(ctx context.Context) {
	s := a.store.Get()
	if s == nil || a.db == nil {
		return
	}
	now := time.Now()
	var due []string
	for id, m := range s.ServerMoves {
		if !m.SwitchAt.After(now) {
			due = append(due, id)
		}
	}
	if len(due) == 0 {
		return
	}
	sort.Strings(due)
	for _, id := range due {
		if err := a.switchServer(ctx, id); err != nil {
			log.Printf("server move %s: %v", a.hub.nameOf(id), err)
		}
	}
}

// switchServer: the second step, now.
func (a *App) switchServer(ctx context.Context, id string) error {
	var m ServerMove
	err := a.writeTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT from_grp, to_grp FROM server_moves WHERE server_id=? FOR UPDATE`, id).Scan(&m.From, &m.To); err != nil {
			return err
		}
		if err := setServerGroup(ctx, tx, id, m.To); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM server_moves WHERE server_id=?`, id)
		return err
	})
	if err == sql.ErrNoRows {
		return nil // switched or cancelled meanwhile
	}
	if err != nil {
		return err
	}
	s := a.store.Get()
	log.Printf("server %s: now in group %s (was %s)", a.hub.nameOf(id), s.groupName(m.To), s.groupName(m.From))
	a.hub.kick()
	a.dns.kick()
	return nil
}

// handleAdminServerMove: POST /api/admin/servers/{id}/move {action}:
// "now" switches a pending move at once, "cancel" keeps the server where it
// is (its addresses go back on the old group's entry domain).
func (a *App) handleAdminServerMove(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Action string `json:"action"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	id := r.PathValue("id")
	if _, ok := a.store.Get().ServerMoves[id]; !ok {
		writeErr(w, userErr(404, "这台服务器没有在迁移"))
		return
	}
	switch req.Action {
	case "now":
		if err := a.switchServer(r.Context(), id); err != nil {
			writeErr(w, err)
			return
		}
	case "cancel":
		err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(r.Context(), `DELETE FROM server_moves WHERE server_id=?`, id)
			return err
		})
		if err != nil {
			writeErr(w, err)
			return
		}
		log.Printf("server %s: move cancelled", a.hub.nameOf(id))
		a.dns.kick()
	default:
		writeErr(w, userErr(400, "action 只能是 now 或 cancel"))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
