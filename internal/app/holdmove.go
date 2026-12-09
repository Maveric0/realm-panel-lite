package app

import (
	"context"
	"database/sql"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Held moves. A user moved to another group whose rule waits there for its
// port (port_conflict) stays on the old group: their own entry names keep
// pointing at the old group's domain and every rule of theirs moved from it
// keeps running there, however long that takes, so their clients never
// reach whoever has the port in the new group. Once nothing waits any more
// the names switch to the new group and the old group keeps the rules for
// moveGrace more, while resolvers still have the old answer.
//
// The old group's copies stay by moving prev_until forward (holdMoved).
// Without the old group, or without a domain there, there is nothing to
// hold on to and the user moves at once.

// heldUsers: user → the group they are held in.
func heldUsers(s *Snapshot) map[int64]int {
	out := map[int64]int{}
	latest := map[int64]time.Time{}
	for _, r := range s.Rules {
		if !r.PortConflict || r.PrevGroup <= 0 || r.PrevUntil == nil {
			continue
		}
		g := r.PrevGroup
		if (len(s.Groups) > 0 && s.Groups[g] == nil) || len(groupDomains(s, g)) == 0 {
			continue
		}
		if u := s.Users[r.UserID]; u == nil || s.groupID(u.Group) == g {
			continue
		}
		if t, ok := latest[r.UserID]; !ok || r.PrevUntil.After(t) {
			out[r.UserID], latest[r.UserID] = g, *r.PrevUntil
		}
	}
	return out
}

// entryGroup: the group whose entry domain u's names point at now.
func entryGroup(s *Snapshot, u *User) int {
	if g, ok := heldUsers(s)[u.ID]; ok {
		return g
	}
	return s.groupID(u.Group)
}

// holdMoved keeps the old group's copies of held users' rules (run with the
// hub loop, every 30 seconds), and switches the users' names as soon as
// the set of held users changes.
func (a *App) holdMoved(ctx context.Context) {
	s := a.store.Get()
	if s == nil {
		return
	}
	held := heldUsers(s)
	now := time.Now()
	type hold struct {
		uid int64
		g   int
	}
	var need []hold
	for uid, g := range held {
		for _, r := range s.UserRules(uid) {
			if r.PrevGroup == g && r.PrevUntil != nil && r.PrevUntil.Before(now.Add(moveGrace-10*time.Minute)) {
				need = append(need, hold{uid, g})
				break
			}
		}
	}
	if len(need) > 0 && a.db != nil {
		until := now.UTC().Add(moveGrace)
		err := a.writeTx(ctx, func(tx *sql.Tx) error {
			for _, h := range need {
				if _, err := tx.ExecContext(ctx, `UPDATE rules SET prev_until=? WHERE user_id=? AND prev_grp=? AND prev_until IS NOT NULL`, until, h.uid, h.g); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			log.Printf("held moves: %v", err)
		}
	}
	ids := make([]string, 0, len(held))
	for uid, g := range held {
		ids = append(ids, strconv.FormatInt(uid, 10)+":"+strconv.Itoa(g))
	}
	sort.Strings(ids)
	key := strings.Join(ids, ",")
	a.hub.holdMu.Lock()
	changed := key != a.hub.held
	a.hub.held = key
	a.hub.holdMu.Unlock()
	if changed {
		log.Printf("held moves now: [%s]", key)
		if a.dns != nil {
			a.dns.kick()
		}
	}
}
