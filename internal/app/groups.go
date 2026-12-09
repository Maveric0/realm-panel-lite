package app

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// User groups.
//
// Every user, server and entry domain is in one group; group 1 is the
// default group, which new users and servers join. A rule runs only on the
// servers of its owner's group, and an entry domain resolves only to the
// servers of its group (and region). Users see the servers of their own
// group on the monitor page; they are never told the group's name.
//
// Moving a user to another group moves the rules with them at once. The old
// group's servers keep forwarding them for moveGrace more, so the user has
// time to switch to the new entry addresses. A port is unique within a
// group: a moved rule whose port is taken there waits (port_conflict) until
// the owner picks another port or the port is free again.

const defaultGroup = 1

// moveGrace: how long the old group's servers keep a moved rule.
const moveGrace = 2 * time.Hour

type Group struct {
	ID        int       `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// groupID: g, or the default group for 0 (none set) and for a group that
// does not exist.
func (s *Snapshot) groupID(g int) int {
	if g <= 0 || (len(s.Groups) > 0 && s.Groups[g] == nil) {
		return defaultGroup
	}
	return g
}

func (s *Snapshot) userGroup(uid int64) int {
	if u := s.Users[uid]; u != nil {
		return s.groupID(u.Group)
	}
	return defaultGroup
}

func (s *Snapshot) serverGroup(id string) int { return s.groupID(s.ServerGroups[id]) }

func (s *Snapshot) groupName(g int) string {
	if x := s.Groups[s.groupID(g)]; x != nil {
		return x.Name
	}
	return "默认组"
}

// groupIDs: every group, the default one first.
func (s *Snapshot) groupIDs() []int {
	out := []int{defaultGroup}
	for id := range s.Groups {
		if id != defaultGroup {
			out = append(out, id)
		}
	}
	sort.Ints(out[1:])
	return out
}

// serverBefore: the order server lists are shown in (monitor page, admin
// server list): by group, the default one first and then by ID (as
// groupIDs); then by region, in regionList order; then by name.
func serverBefore(g1 int, r1, n1 string, g2 int, r2, n2 string) bool {
	if g1 != g2 {
		if g1 == defaultGroup || g2 == defaultGroup {
			return g1 == defaultGroup
		}
		return g1 < g2
	}
	if x, y := regionRank(r1), regionRank(r2); x != y {
		return x < y
	}
	if r1 != r2 {
		return r1 < r2
	}
	return n1 < n2
}

// place: the servers of one group in one region. Rule sets and entry names
// are per place.
func place(g int, region string) string { return strconv.Itoa(g) + ":" + region }

func (a *App) placeName(pl string) string {
	g, region, _ := strings.Cut(pl, ":")
	n, _ := strconv.Atoi(g)
	name := "默认组"
	if s := a.store.Get(); s != nil {
		name = s.groupName(n)
	}
	return name + " · " + regionName(region)
}

func (h *Hub) groupOf(id string) int {
	if s := h.a.store.Get(); s != nil {
		return s.serverGroup(id)
	}
	return defaultGroup
}

// placeOf: where a server forwards: its group and region.
func (h *Hub) placeOf(id, reported string) string {
	return place(h.groupOf(id), h.regionOf(id, reported))
}

// domainRegionsIn: the regions of group g that have an entry domain; its
// users can put rules there.
func domainRegionsIn(s *Snapshot, g int) []string {
	want := map[string]bool{}
	for _, d := range s.Domains {
		if s.groupID(d.Group) == g {
			want[d.Region] = true
		}
	}
	return orderRegions(want)
}

// groupServers: the servers of group g the panel knows now (online or
// not, removed ones aside).
func (h *Hub) groupServers(g int) []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if !seen[id] && !h.isRemoved(id) && h.groupOf(id) == g {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, s := range h.servers() {
		add(s.ID)
	}
	for _, r := range h.online() {
		add(r.ServerID)
	}
	sort.Strings(out)
	return out
}

// ---------------- rule moves and port conflicts ----------------

// movedRegions: where a rule runs after moving to a group that offers
// these regions: the ones it had that are offered there, else all offered.
func movedRegions(have, offered []string) []string {
	if len(offered) == 0 {
		return have
	}
	var keep []string
	for _, c := range have {
		if hasRegion(offered, c) {
			keep = append(keep, c)
		}
	}
	if len(keep) == 0 {
		return offered
	}
	return keep
}

type movedConflict struct {
	UserID int64  `json:"user_id"`
	Email  string `json:"email"`
	RuleID int64  `json:"rule_id"`
	Port   int    `json:"port"`
}

// moveUsers puts users in group g, with their rules. Runs in tx.
func (a *App) moveUsers(ctx context.Context, tx *sql.Tx, ids []int64, g int) (moved, rules int, conflicts []movedConflict, err error) {
	s := a.store.Get()
	offered := domainRegionsIn(s, g)
	for _, uid := range ids {
		var cur int
		if err := tx.QueryRowContext(ctx, `SELECT grp FROM users WHERE id=? FOR UPDATE`, uid).Scan(&cur); err == sql.ErrNoRows {
			continue
		} else if err != nil {
			return 0, 0, nil, errDB
		}
		if cur == g {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET grp=? WHERE id=?`, g, uid); err != nil {
			return 0, 0, nil, errDB
		}
		moved++
		type row struct {
			id       int64
			port     int
			grp      int
			regions  string
			conflict bool
		}
		var rs []row
		q, err := tx.QueryContext(ctx, `SELECT id, port, grp, regions, port_conflict FROM rules WHERE user_id=? ORDER BY id FOR UPDATE`, uid)
		if err != nil {
			return 0, 0, nil, errDB
		}
		for q.Next() {
			var x row
			if err := q.Scan(&x.id, &x.port, &x.grp, &x.regions, &x.conflict); err != nil {
				q.Close()
				return 0, 0, nil, errDB
			}
			rs = append(rs, x)
		}
		q.Close()
		for _, x := range rs {
			if x.grp == g {
				continue
			}
			regions := parseRegions(x.regions)
			if len(regions) == 0 {
				regions = []string{a.cfg.DefaultRegion}
			}
			next := strings.Join(movedRegions(regions, offered), ",")
			// The old group keeps it for a while, if it was running there.
			prevGrp, prevRegions := 0, ""
			var prevUntil any
			if !x.conflict {
				prevGrp, prevRegions, prevUntil = x.grp, strings.Join(regions, ","), time.Now().UTC().Add(moveGrace)
			}
			var taken int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM rules WHERE grp=? AND port_slot=? AND id<>?`, g, x.port, x.id).Scan(&taken); err != nil {
				return 0, 0, nil, errDB
			}
			update := func(conflict bool) error {
				_, err := tx.ExecContext(ctx, `UPDATE rules SET grp=?, regions=?, port_conflict=?, prev_grp=?, prev_regions=?, prev_until=?, updated_at=UTC_TIMESTAMP() WHERE id=?`,
					g, next, conflict, prevGrp, prevRegions, prevUntil, x.id)
				return err
			}
			conflict := taken > 0
			err := update(conflict)
			if isDuplicate(err) && !conflict {
				conflict = true // taken in the meantime
				err = update(true)
			}
			if err != nil {
				return 0, 0, nil, errDB
			}
			rules++
			if conflict {
				email := ""
				if u := s.Users[uid]; u != nil {
					email = u.Email
				}
				conflicts = append(conflicts, movedConflict{UserID: uid, Email: email, RuleID: x.id, Port: x.port})
			}
		}
	}
	return moved, rules, conflicts, nil
}

// resolveConflicts lets waiting rules run once their port is free in their
// group (the oldest rule first).
func (a *App) resolveConflicts(ctx context.Context) {
	s := a.store.Get()
	if s == nil {
		return
	}
	var waiting []*Rule
	taken := map[string]bool{}
	for _, r := range s.Rules {
		if r.PortConflict {
			waiting = append(waiting, r)
		} else {
			taken[strconv.Itoa(s.groupID(r.Group))+"/"+strconv.Itoa(r.Port)] = true
		}
	}
	if len(waiting) == 0 {
		return
	}
	sort.Slice(waiting, func(i, j int) bool { return waiting[i].ID < waiting[j].ID })
	var free []*Rule
	for _, r := range waiting {
		k := strconv.Itoa(s.groupID(r.Group)) + "/" + strconv.Itoa(r.Port)
		if !taken[k] {
			taken[k] = true
			free = append(free, r)
		}
	}
	if len(free) == 0 {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err := a.writeTx(cctx, func(tx *sql.Tx) error {
		for _, r := range free {
			if _, err := tx.ExecContext(cctx, `UPDATE rules SET port_conflict=0, updated_at=UTC_TIMESTAMP() WHERE id=? AND port_conflict=1`, r.ID); err != nil && !isDuplicate(err) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("port conflicts: %v", err)
		return
	}
	for _, r := range free {
		log.Printf("rule %d: port %d is free in its group now; running", r.ID, r.Port)
	}
}

// ---------------- HTTP: /api/admin/groups, user and server moves ----------------

func validGroupName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if n := len([]rune(s)); n < 1 || n > 32 {
		return "", userErr(400, "组名要 1–32 个字")
	}
	return s, nil
}

// handleAdminGroups: GET /api/admin/groups, every group with its counts.
func (a *App) handleAdminGroups(w http.ResponseWriter, r *http.Request, u *authUser) {
	s := a.store.Get()
	type row struct {
		*Group
		Default bool `json:"default"`
		Users   int  `json:"users"`
		Servers int  `json:"servers"`
		Domains int  `json:"domains"`
	}
	users := map[int]int{}
	for _, x := range s.Users {
		users[s.groupID(x.Group)]++
	}
	domains := map[int]int{}
	for _, d := range s.Domains {
		domains[s.groupID(d.Group)]++
	}
	out := []row{}
	for _, id := range s.groupIDs() {
		g := s.Groups[id]
		if g == nil {
			g = &Group{ID: id, Name: s.groupName(id)}
		}
		out = append(out, row{Group: g, Default: id == defaultGroup, Users: users[id], Servers: len(a.hub.groupServers(id)), Domains: domains[id]})
	}
	writeJSON(w, 200, out)
}

// handleAdminGroupSave: POST /api/admin/groups {name} adds a group;
// PUT /api/admin/groups/{id} {name} renames one.
func (a *App) handleAdminGroupSave(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	name, err := validGroupName(req.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx := r.Context()
	idStr := r.PathValue("id")
	err = a.writeTx(ctx, func(tx *sql.Tx) error {
		var res sql.Result
		var err error
		if idStr == "" {
			res, err = tx.ExecContext(ctx, `INSERT INTO user_groups (name, created_at) VALUES (?, UTC_TIMESTAMP())`, name)
		} else {
			id, _ := strconv.Atoi(idStr)
			res, err = tx.ExecContext(ctx, `UPDATE user_groups SET name=? WHERE id=?`, name, id)
			if err == nil {
				if n, _ := res.RowsAffected(); n == 0 {
					var one int
					if tx.QueryRowContext(ctx, `SELECT 1 FROM user_groups WHERE id=?`, id).Scan(&one) != nil {
						return userErr(404, "分组不存在")
					}
				}
			}
		}
		if isDuplicate(err) {
			return userErr(409, "已经有叫这个名字的组了")
		}
		if err != nil {
			return errDB
		}
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleAdminGroupDelete: DELETE /api/admin/groups/{id}. Only an empty
// group: no users, no servers, no entry domains.
func (a *App) handleAdminGroupDelete(w http.ResponseWriter, r *http.Request, u *authUser) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	s := a.store.Get()
	if id == defaultGroup {
		writeErr(w, userErr(400, "默认组不能删除"))
		return
	}
	if s.Groups[id] == nil {
		writeErr(w, userErr(404, "分组不存在"))
		return
	}
	if n := len(a.hub.groupServers(id)); n > 0 {
		writeErr(w, userErr(409, "组里还有 "+strconv.Itoa(n)+" 台服务器，请先把它们移到其他组"))
		return
	}
	for _, m := range s.ServerMoves {
		if m.To == id {
			writeErr(w, userErr(409, "有服务器正在迁入这个组，请先在「服务器」里取消迁移"))
			return
		}
	}
	if id != defaultGroup && newUserGroup(s) == id {
		writeErr(w, userErr(409, "新用户现在会进入这个组，请先在「设置」里换一个新用户分组"))
		return
	}
	ctx := r.Context()
	err := a.writeTx(ctx, func(tx *sql.Tx) error {
		var users, domains int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE grp=? FOR UPDATE`, id).Scan(&users); err != nil {
			return errDB
		}
		if users > 0 {
			return userErr(409, "组里还有 "+strconv.Itoa(users)+" 个用户，请先把他们调到其他组")
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM domains WHERE grp=?`, id).Scan(&domains); err != nil {
			return errDB
		}
		if domains > 0 {
			return userErr(409, "组里还有 "+strconv.Itoa(domains)+" 个入口域名，请先删除或移到其他组")
		}
		for _, q := range []string{
			`DELETE FROM user_groups WHERE id=?`,
			`DELETE FROM server_groups WHERE grp=?`,                         // rows of servers the panel does not list
			`UPDATE rules SET prev_grp=0, prev_until=NULL WHERE prev_grp=?`, // rules that just left it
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
	a.hub.kick()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleAdminUsersGroup: POST /api/admin/users/group {ids, group} moves
// users (and their rules) to a group that has servers and an entry domain.
func (a *App) handleAdminUsersGroup(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		IDs   []int64 `json:"ids"`
		Group int     `json:"group"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 2000 {
		writeErr(w, userErr(400, "请选择 1–2000 个用户"))
		return
	}
	s := a.store.Get()
	g := s.Groups[req.Group]
	if g == nil {
		writeErr(w, userErr(404, "分组不存在"))
		return
	}
	if len(a.hub.groupServers(g.ID)) == 0 {
		writeErr(w, userErr(409, "「"+g.Name+"」还没有服务器，不能把用户调进来。请先在「服务器」里把服务器分到这个组"))
		return
	}
	if len(domainRegionsIn(s, g.ID)) == 0 {
		writeErr(w, userErr(409, "「"+g.Name+"」还没有入口域名，调进来的用户没有地址可连。请先在「入口域名」里给这个组加一个"))
		return
	}
	var moved, rules int
	var conflicts []movedConflict
	ctx := r.Context()
	err := a.writeTx(ctx, func(tx *sql.Tx) error {
		var err error
		moved, rules, conflicts, err = a.moveUsers(ctx, tx, req.IDs, g.ID)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	if moved > 0 {
		log.Printf("moved %d users (%d rules) to group %s; %d rules wait for their port", moved, rules, g.Name, len(conflicts))
		a.dns.kick()
	}
	if conflicts == nil {
		conflicts = []movedConflict{}
	}
	writeJSON(w, 200, map[string]any{"moved": moved, "rules": rules, "conflicts": conflicts})
}

// handleAdminServerGroup: PUT /api/admin/servers/{id}/group {group}.
func (a *App) handleAdminServerGroup(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Group int `json:"group"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	id := r.PathValue("id")
	s := a.store.Get()
	if !agentIDRe.MatchString(id) || s.Groups[req.Group] == nil {
		writeErr(w, userErr(400, "分组不存在"))
		return
	}
	from := s.serverGroup(id)
	if m := s.ServerMoves[id]; m != nil && req.Group == from {
		// Back to where it is: the move is off.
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
		writeJSON(w, 200, map[string]any{"ok": true, "cancelled": true})
		return
	}
	if from == req.Group {
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	// A group with users keeps at least one server (not counting servers
	// already on their way out).
	stay := 0
	for _, x := range a.hub.groupServers(from) {
		if x != id && s.ServerMoves[x] == nil {
			stay++
		}
	}
	if stay == 0 {
		users := 0
		for _, x := range s.Users {
			if s.groupID(x.Group) == from {
				users++
			}
		}
		if users > 0 {
			writeErr(w, userErr(409, "这是「"+s.groupName(from)+"」唯一的服务器，组里还有 "+strconv.Itoa(users)+" 个用户，移走后他们的规则就没有服务器运行了"))
			return
		}
	}
	// Step one (servermove.go): off the old group's entry domain now, the
	// new group in serverMoveWait. A move already under way keeps its time.
	at := time.Now().UTC().Add(serverMoveWait).Truncate(time.Second)
	if m := s.ServerMoves[id]; m != nil {
		at = m.SwitchAt
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(r.Context(), `INSERT INTO server_moves (server_id, from_grp, to_grp, switch_at, created_at) VALUES (?,?,?,?,UTC_TIMESTAMP())
			ON DUPLICATE KEY UPDATE to_grp=VALUES(to_grp)`, id, from, req.Group, at)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	log.Printf("server %s: moving %s → %s; off %s's entry domain now, switches at %s", a.hub.nameOf(id), s.groupName(from), s.groupName(req.Group), s.groupName(from), at.Format(time.RFC3339))
	a.dns.kick()
	writeJSON(w, 200, map[string]any{"ok": true, "switch_at": at})
}
