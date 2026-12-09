package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Removing a server: an administrator takes a server out of the panel.
//
//   - The panel takes the server's addresses off the entry names at once
//     (even the last record of a name), deletes its rows (list, region,
//     group, move, DNS switch, load shedding) and from then on answers its
//     agent with 410 Gone on every agent route, whatever address it reports.
//   - The agent, on that answer, stops reporting and keeps forwarding with
//     the rules it has until the deadline (removeGrace after the click), so
//     users with the old address in their DNS cache keep working while the
//     caches run out. Then it empties gost (only the health port stays) and
//     idles. Nothing is uninstalled (install-agent.sh --uninstall does
//     that on the server).
//   - The removed server stays in the admin list until an admin allows it
//     again. While removed, the agent asks the panel now and then
//     (removedCheck, backing off to removedCheckMax); once the panel answers
//     normally it clears its marker and carries on as a new server. The
//     panel answers that check (/api/agent/tests) with 503 until it has read
//     the removed servers from the database, so a panel started while the
//     database is down does not let them back.
//
// The agent keeps a marker on disk, so a restart or a reboot does not bring
// it back to the panel on its own.

const removeGrace = 10 * time.Minute

// How often a removed agent asks whether it is allowed again: first after
// removedCheck, then twice as long each time, up to removedCheckMax.
var (
	removedCheck    = time.Minute
	removedCheckMax = 10 * time.Minute
)

// removeNotice: the panel's 410 answer to a removed agent; the agent also
// keeps it on disk as its removal marker.
type removeNotice struct {
	Removed  bool  `json:"removed"`
	Deadline int64 `json:"deadline"` // unix time: removeGrace after the click; forwarding stops then
}

// ---------------- panel ----------------

type removedServer struct {
	name       string
	ipv4, ipv6 string
	deadline   time.Time
}

type removedSet struct {
	mu     sync.RWMutex
	m      map[string]removedServer
	loaded bool // read from the database at least once
}

// known: the list was read from the database; until then a server missing
// from it may still be removed.
func (d *removedSet) known() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.loaded
}

func (d *removedSet) get(id string) (removedServer, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	x, ok := d.m[id]
	return x, ok
}

func (d *removedSet) all() map[string]removedServer {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make(map[string]removedServer, len(d.m))
	for k, v := range d.m {
		out[k] = v
	}
	return out
}

func (d *removedSet) put(id string, x removedServer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.m == nil {
		d.m = map[string]removedServer{}
	}
	d.m[id] = x
}

func (d *removedSet) del(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.m, id)
}

// loadRemoved reads the removed servers from the database.
func (h *Hub) loadRemoved(ctx context.Context) {
	rows, err := h.a.db.QueryContext(ctx, `SELECT server_id, name, ipv4, ipv6, deadline FROM removed_servers`)
	if err != nil {
		return
	}
	defer rows.Close()
	m := map[string]removedServer{}
	for rows.Next() {
		var id string
		var x removedServer
		if rows.Scan(&id, &x.name, &x.ipv4, &x.ipv6, &x.deadline) == nil {
			m[id] = x
		}
	}
	if rows.Err() != nil {
		return
	}
	h.removed.mu.Lock()
	h.removed.m, h.removed.loaded = m, true
	h.removed.mu.Unlock()
}

// isRemoved: an admin removed server id.
func (h *Hub) isRemoved(id string) bool {
	_, ok := h.removed.get(id)
	return ok
}

// removedIPs: addresses of removed servers that no online server has now;
// the DNS manager removes them even when they are a name's last record.
// After a day they are left to the usual checks: nothing adds them back
// unless an online server reports them.
func (h *Hub) removedIPs() map[string]bool {
	out := map[string]bool{}
	for _, x := range h.removed.all() {
		if time.Since(x.deadline) > 24*time.Hour {
			continue
		}
		for _, ip := range []string{x.ipv4, x.ipv6} {
			if ip != "" {
				out[ip] = true
			}
		}
	}
	for _, r := range h.online() {
		delete(out, r.IPv4)
		delete(out, r.IPv6)
	}
	return out
}

// refuseRemoved answers a removed agent with 410 and its deadline; true
// when it did.
func (a *App) refuseRemoved(w http.ResponseWriter, id string) bool {
	x, ok := a.hub.removed.get(id)
	if !ok {
		return false
	}
	writeJSON(w, http.StatusGone, removeNotice{Removed: true, Deadline: x.deadline.Unix()})
	return true
}

// refuseUnsure answers 503 while the panel has not read the removed servers
// from the database yet (it started while the database was down): a normal
// answer would tell a removed agent it is allowed again. True when it did.
func (a *App) refuseUnsure(w http.ResponseWriter) bool {
	if a.hub.removed.known() {
		return false
	}
	writeErr(w, userErr(503, "panel is starting"))
	return true
}

// handleAdminServerRemove: POST /api/admin/servers/{id}/remove.
func (a *App) handleAdminServerRemove(w http.ResponseWriter, r *http.Request, u *authUser) {
	id := r.PathValue("id")
	if !agentIDRe.MatchString(id) {
		writeErr(w, userErr(404, "没有这台服务器"))
		return
	}
	errDone := userErr(409, "这台服务器已经移除了")
	if a.hub.isRemoved(id) {
		writeErr(w, errDone)
		return
	}
	h := a.hub
	name := ""
	for _, s := range h.servers() {
		if s.ID == id {
			name = s.Name
		}
	}
	h.liveMu.RLock()
	l := h.live[id]
	h.liveMu.RUnlock()
	if l != nil {
		name = l.rep.Name
	}
	if name == "" {
		writeErr(w, userErr(404, "没有这台服务器"))
		return
	}
	v4, v6 := h.addrOf(id)
	deadline := time.Now().Add(removeGrace).UTC().Truncate(time.Second)
	ctx := r.Context()
	err := a.writeTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO removed_servers (server_id, name, ipv4, ipv6, at, deadline) VALUES (?,?,?,?,UTC_TIMESTAMP(),?)`,
			id, name, v4, v6, deadline); err != nil {
			if isMySQLErr(err, 1062) {
				return errDone
			}
			return errDB
		}
		for _, q := range []string{
			`DELETE FROM servers WHERE id=?`,
			`DELETE FROM server_regions WHERE server_id=?`,
			`DELETE FROM server_groups WHERE server_id=?`,
			`DELETE FROM server_moves WHERE server_id=?`,
			`DELETE FROM server_dns_off WHERE server_id=?`,
			`DELETE FROM shed_off WHERE server_id=?`,
		} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return errDB
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	h.removed.put(id, removedServer{name: name, ipv4: v4, ipv6: v6, deadline: deadline})
	h.forget(id)
	a.shed.forget(id)
	log.Printf("remove: %s (%s %s) removed by %s; it forwards until %s, then idles", name, v4, v6, u.Email, deadline.Format(time.RFC3339))
	h.kick()
	a.dns.kick()
	writeJSON(w, 200, map[string]any{"ok": true, "deadline": deadline})
}

// handleAdminServerAllow: POST /api/admin/servers/{id}/allow lets a removed
// server back: its agent's next check gets a normal answer, and it reports
// again as a new server (default group, its configured region, DNS on).
func (a *App) handleAdminServerAllow(w http.ResponseWriter, r *http.Request, u *authUser) {
	id := r.PathValue("id")
	x, ok := a.hub.removed.get(id)
	if !agentIDRe.MatchString(id) || !ok {
		writeErr(w, userErr(404, "这台服务器没有被移除"))
		return
	}
	if _, err := a.db.ExecContext(r.Context(), `DELETE FROM removed_servers WHERE server_id=?`, id); err != nil {
		writeErr(w, errDB)
		return
	}
	a.hub.removed.del(id)
	log.Printf("remove: %s allowed again by %s", x.name, u.Email)
	a.hub.kick()
	a.dns.kick()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------------- agent ----------------

func (a *Agent) removedFile() string { return filepath.Join(a.cfg.StateDir, "removed") }

// isRemoved: the panel removed this server; nothing goes to the panel but
// the occasional check whether it is allowed again.
func (a *Agent) isRemoved() bool { return a.removedAt.Load() != 0 }

// idle: removed and past the deadline: gost runs no rules.
func (a *Agent) idle() bool {
	d := a.removedAt.Load()
	return d != 0 && time.Now().Unix() >= d
}

// removedByPanel reads a 410 answer and starts the removal.
func (a *Agent) removedByPanel(body io.Reader) {
	var n removeNotice
	if err := json.NewDecoder(io.LimitReader(body, 4096)).Decode(&n); err != nil || !n.Removed || n.Deadline <= 0 {
		return
	}
	a.startRemoved(n)
}

// resumeRemoved: a removal that began before this start (marker on disk).
func (a *Agent) resumeRemoved() {
	raw, err := os.ReadFile(a.removedFile())
	if err != nil {
		return
	}
	var n removeNotice
	if json.Unmarshal(raw, &n) != nil || n.Deadline <= 0 {
		n = removeNotice{Removed: true, Deadline: time.Now().Unix()}
	}
	a.startRemoved(n)
}

func (a *Agent) startRemoved(n removeNotice) {
	a.removeMu.Lock()
	defer a.removeMu.Unlock()
	if !a.removedAt.CompareAndSwap(0, n.Deadline) {
		return
	}
	raw, _ := json.Marshal(n)
	tmp := a.removedFile() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		os.Rename(tmp, a.removedFile())
	} else {
		log.Printf("remove: %v", err)
	}
	at := time.Unix(n.Deadline, 0)
	log.Printf("remove: removed by the panel; forwarding with the current rules until %s, then idle", at.Format(time.RFC3339))
	// At the deadline gost drops every rule (the minute tick would too).
	a.removeTimer = time.AfterFunc(time.Until(at), func() {
		if a.idle() {
			log.Printf("remove: deadline reached; forwarding stopped, waiting to be allowed again")
		}
		if a.gost != nil {
			a.gost.kick()
		}
	})
}

// allowedAgain: the panel answered normally after the removal: clear the
// marker and go back to work.
func (a *Agent) allowedAgain() {
	a.removeMu.Lock()
	defer a.removeMu.Unlock()
	if a.removedAt.Swap(0) == 0 {
		return
	}
	if a.removeTimer != nil {
		a.removeTimer.Stop()
		a.removeTimer = nil
	}
	if err := os.Remove(a.removedFile()); err != nil && !os.IsNotExist(err) {
		log.Printf("remove: %v", err)
	}
	log.Printf("remove: allowed again by the panel; back to normal")
	if a.gost != nil {
		a.gost.kick()
	}
	select {
	case a.reportNow <- struct{}{}:
	default:
	}
}
