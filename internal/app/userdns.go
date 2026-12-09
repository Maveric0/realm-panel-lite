package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Every user who can forward gets an entry name of their own,
// <label>.<suffix>, a CNAME of their group's dual-stack entry domain. On
// request a user also gets v4-<label>.<suffix> (IPv4 only) and/or
// v6-<label>.<suffix> (IPv6 only), CNAMEs of the group's v4- and v6- names
// (asked for per region: User.EntryExtra). Moving the user to another
// group moves the CNAMEs to that group's domain; the group domains
// themselves stay as they are. The label is random and never changes.
//
// A group has one entry domain per region. The names above are for the
// default region's domain; for another region's they carry its code:
// <label>-sg.<suffix>, v4-<label>-sg.<suffix>, v6-<label>-sg.<suffix>. Those
// are made once the user has a rule running in that region (the zone has a
// record limit).

const settingUserDomainSuffix = "user_domain_suffix"

var entryLabelRe = regexp.MustCompile(`^[a-z][a-z0-9]{5}$`)

const entryLabelChars = "abcdefghijkmnpqrstuvwxyz23456789" // no 0/o, 1/l

func newEntryLabel() string {
	b := make([]byte, 6)
	for i := range b {
		set := entryLabelChars
		if i == 0 {
			set = entryLabelChars[:24] // a letter first
		}
		k, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
		if err != nil {
			panic(err)
		}
		b[i] = set[k.Int64()]
	}
	return string(b)
}

// userDomainSuffix: where the users' names live. Pinned in the settings
// the first time; until then the parent of the first entry domain
// (hk.example.com → example.com).
func userDomainSuffix(s *Snapshot) string {
	if s == nil {
		return ""
	}
	if v := s.Settings[settingUserDomainSuffix]; v != "" {
		return v
	}
	if len(s.Domains) > 0 {
		if _, p, ok := strings.Cut(s.Domains[0].Name, "."); ok && strings.Contains(p, ".") {
			return p
		}
	}
	return ""
}

// userEntryNames: all three possible names of u (whether u has the v4- and
// v6- ones or not) for the entry domains of the region tag ("" for the
// default region, see regionTag), or none (Dual "") when u has no label yet.
func userEntryNames(s *Snapshot, u *User, tag string) entryNames {
	suffix := userDomainSuffix(s)
	if u == nil || u.EntryLabel == "" || suffix == "" {
		return entryNames{}
	}
	label := u.EntryLabel
	if tag != "" {
		label += "-" + tag
	}
	return namesOf(label + "." + suffix)
}

// regionTag: what the users' names for a domain of region carry: nothing
// for the default region, else its code.
func (a *App) regionTag(region string) string {
	if region == a.cfg.DefaultRegion {
		return ""
	}
	return region
}

// userInRegion: u gets their own names for region's domain: always in the
// default region, elsewhere once one of their rules runs there.
func (a *App) userInRegion(s *Snapshot, u *User, region string) bool {
	if a.regionTag(region) == "" {
		return true
	}
	for _, r := range s.UserRules(u.ID) {
		if hasRegion(a.ruleRegions(r), region) {
			return true
		}
	}
	return false
}

// userGroupTargets: the own names u should have in group g (every domain of
// the group, see userInRegion) → their targets.
func (a *App) userGroupTargets(s *Snapshot, u *User, g int) map[string]string {
	out := map[string]string{}
	for _, d := range groupDomains(s, g) {
		if !a.userInRegion(s, u, d.Region) {
			continue
		}
		for name, target := range userNameTargets(s, u, d.Name, d.Region, a.regionTag(d.Region)) {
			out[name] = target
		}
	}
	return out
}

// userNameTargets: the names u has for group domain dom (of region, region
// tag tag) → the names of dom they are CNAMEs of.
func userNameTargets(s *Snapshot, u *User, dom, region, tag string) map[string]string {
	own := userEntryNames(s, u, tag).only(u, region)
	if own.Dual == "" || dom == "" {
		return nil
	}
	grp := namesOf(dom)
	out := map[string]string{own.Dual: grp.Dual}
	if own.V4 != "" {
		out[own.V4] = grp.V4
	}
	if own.V6 != "" {
		out[own.V6] = grp.V6
	}
	return out
}

// groupDomains: the entry domains of group g (one per region).
func groupDomains(s *Snapshot, g int) []*Domain {
	var out []*Domain
	for _, d := range s.Domains {
		if s.groupID(d.Group) == g {
			out = append(out, d)
		}
	}
	return out
}

// entryEligible: u can forward, so gets an own name (see canSeeEntries).
func (a *App) entryEligible(s *Snapshot, u *User, now time.Time) bool {
	return !u.Disabled && (a.cfg.IsAdmin(u.Email) || s.PlanOf(u, now) != nil || len(s.UserRules(u.ID)) > 0)
}

// assignEntryLabels gives the users in ids a label if they have none, and
// pins the suffix. taken: names that exist already (another record in the
// zone). Returns the store after the change.
func (a *App) assignEntryLabels(ctx context.Context, ids []int64, taken map[string]bool) (*Snapshot, error) {
	s := a.store.Get()
	suffix := userDomainSuffix(s)
	if a.db == nil || suffix == "" {
		return s, nil
	}
	var need []int64
	for _, id := range ids {
		if u := s.Users[id]; u != nil && u.EntryLabel == "" {
			need = append(need, id)
		}
	}
	pin := s.Settings[settingUserDomainSuffix] == ""
	if len(need) == 0 && !pin {
		return s, nil
	}
	used := map[string]bool{}
	for _, u := range s.Users {
		used[u.EntryLabel] = true
	}
	err := a.writeTx(ctx, func(tx *sql.Tx) error {
		if pin {
			if _, err := tx.ExecContext(ctx, `INSERT IGNORE INTO settings (k, v) VALUES (?,?)`, settingUserDomainSuffix, suffix); err != nil {
				return err
			}
		}
		for _, id := range need {
			for try := 0; ; try++ {
				l := newEntryLabel()
				if n := namesOf(l + "." + suffix); used[l] || taken[n.Dual] || taken[n.V4] || taken[n.V6] {
					continue
				}
				_, err := tx.ExecContext(ctx, `UPDATE users SET entry_label=? WHERE id=? AND entry_label IS NULL`, l, id)
				if isDuplicate(err) && try < 5 {
					continue
				}
				if err != nil {
					return err
				}
				used[l] = true
				break
			}
		}
		return nil
	})
	if err != nil {
		return s, err
	}
	if len(need) > 0 {
		log.Printf("dns: own entry names for %d users", len(need))
	}
	return a.store.Get(), nil
}

// wantedUserNames: every own name that should exist now → its target.
func (a *App) wantedUserNames(s *Snapshot, now time.Time) map[string]string {
	out := map[string]string{}
	held := heldUsers(s)
	for _, u := range s.Users {
		if u.EntryLabel == "" || !a.entryEligible(s, u, now) {
			continue
		}
		g, ok := held[u.ID]
		if !ok {
			g = s.groupID(u.Group)
		}
		for name, target := range a.userGroupTargets(s, u, g) {
			out[name] = target
		}
	}
	return out
}

// syncUserNames makes the users' CNAMEs match their groups: creates the
// missing ones, points moved users at their new group, and deletes the
// names of users that are gone. Names of users who stopped being eligible
// (plan ended) or whose group has no domain are left as they are.
func (d *DNSManager) syncUserNames(ctx context.Context) error {
	a := d.a
	s := a.store.Get()
	suffix := userDomainSuffix(s)
	if s == nil || suffix == "" || a.cfg.NoDNS {
		return nil
	}
	zid, err := d.cf.zoneFor(ctx, suffix)
	if err != nil {
		return err
	}
	recs, err := d.cf.listZone(ctx, zid)
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	cnames := map[string][]cfRecord{}
	for _, r := range recs {
		n := strings.ToLower(r.Name)
		if r.Type == "CNAME" {
			cnames[n] = append(cnames[n], r)
		} else {
			taken[n] = true
		}
	}
	now := time.Now()
	var ids []int64
	for _, u := range s.Users {
		if u.EntryLabel == "" && a.entryEligible(s, u, now) {
			ids = append(ids, u.ID)
		}
	}
	if s, err = a.assignEntryLabels(ctx, ids, taken); err != nil {
		return fmt.Errorf("labels: %w", err)
	}
	want := a.wantedUserNames(s, now)
	targets := map[string]bool{}
	for _, dom := range s.Domains {
		n := namesOf(dom.Name)
		targets[n.Dual], targets[n.V4], targets[n.V6] = true, true, true
	}
	owned := map[string]bool{}
	tags := []string{""}
	for _, r := range regionList {
		if t := a.regionTag(r.Code); t != "" {
			tags = append(tags, t)
		}
	}
	for _, u := range s.Users {
		for _, t := range tags {
			if n := userEntryNames(s, u, t); n.Dual != "" {
				owned[n.Dual], owned[n.V4], owned[n.V6] = true, true, true
			}
		}
	}
	ready := map[string]string{}
	var firstErr error
	note := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}
	for name, target := range want {
		cur := cnames[name]
		switch {
		case len(cur) == 0 && taken[name]:
			log.Printf("dns: %s: another record has this name; not adding the CNAME", name)
			continue
		case len(cur) == 0:
			if err := d.cf.create(ctx, name, "CNAME", target); err != nil {
				note(err)
				continue
			}
			log.Printf("dns: added %s CNAME %s", name, target)
		case !strings.EqualFold(strings.TrimSuffix(cur[0].Content, "."), target):
			if err := d.cf.update(ctx, name, cur[0].ID, target); err != nil {
				note(err)
				continue
			}
			log.Printf("dns: %s CNAME %s → %s (the user's group changed)", name, cur[0].Content, target)
		}
		for _, r := range cur[min(1, len(cur)):] {
			d.cf.delete(ctx, r.Name, r.ID)
		}
		ready[name] = target
	}
	// Names of users that no longer exist.
	for name, rs := range cnames {
		if _, ok := want[name]; ok || owned[name] || !strings.HasSuffix(name, "."+suffix) {
			continue
		}
		label := strings.TrimSuffix(name, "."+suffix)
		label = strings.TrimPrefix(strings.TrimPrefix(label, "v6-"), "v4-")
		if l, code, ok := strings.Cut(label, "-"); ok && validRegion(code) {
			label = l
		}
		if !entryLabelRe.MatchString(label) {
			continue
		}
		for _, r := range rs {
			if !targets[strings.ToLower(strings.TrimSuffix(r.Content, "."))] {
				continue // not one of ours
			}
			if err := d.cf.delete(ctx, r.Name, r.ID); err == nil {
				log.Printf("dns: removed %s CNAME %s (no such user now)", r.Name, r.Content)
			}
		}
	}
	d.userMu.Lock()
	d.userReady = ready
	d.userMu.Unlock()
	return firstErr
}

// userNameExists: the name is on Cloudflare (pointing anywhere).
func (d *DNSManager) userNameExists(name string) bool {
	d.userMu.Lock()
	defer d.userMu.Unlock()
	_, ok := d.userReady[name]
	return ok
}

// userNameReady: the name is on Cloudflare pointing at target.
func (d *DNSManager) userNameReady(name, target string) bool {
	d.userMu.Lock()
	defer d.userMu.Unlock()
	return d.userReady[name] == target
}

// userEntry: the names u connects to for group domain d: their own (once on
// Cloudflare), else the group's. Gives u a label and adds the names right
// away if needed, so a user who just bought a plan (asked for a v4-/v6-
// name, opened a rule in another region) sees them.
func (a *App) userEntry(ctx context.Context, s *Snapshot, u *User, d *Domain) entryNames {
	if u.EntryLabel == "" && a.entryEligible(s, u, time.Now()) {
		if s2, err := a.assignEntryLabels(ctx, []int64{u.ID}, nil); err == nil && s2.Users[u.ID] != nil {
			s, u = s2, s2.Users[u.ID]
		}
	}
	groupDom, tag := d.Name, a.regionTag(d.Region)
	grp := namesOf(groupDom).only(u, d.Region)
	own := userEntryNames(s, u, tag).only(u, d.Region)
	if own.Dual == "" || !a.userInRegion(s, u, d.Region) {
		return grp
	}
	if a.cfg.NoDNS || a.dns == nil {
		return own
	}
	want := userNameTargets(s, u, groupDom, d.Region, tag)
	ready := true
	for name, target := range want {
		ready = ready && a.dns.userNameReady(name, target)
	}
	if ready {
		return own
	}
	// Names that exist but point elsewhere (the user changed group just now)
	// are still theirs to show; they get fixed below or by the DNS round.
	shown := func() entryNames {
		out := own
		for _, p := range []*string{&out.Dual, &out.V4, &out.V6} {
			if *p != "" && !a.dns.userNameExists(*p) {
				*p = map[string]string{own.Dual: grp.Dual, own.V4: grp.V4, own.V6: grp.V6}[*p]
			}
		}
		return out
	}
	if !a.dns.mayTry(own.Dual) {
		return shown()
	}
	if err := a.dns.ensureUserNames(ctx, want); err != nil {
		log.Printf("dns: own names of user %d: %v", u.ID, err)
		return shown()
	}
	return own
}

// handleEntryNameAdd: POST /api/entry-names {kind: "v4" | "v6", region}:
// the user asks for their IPv4-only or IPv6-only name for that region's
// entry domain. It is added on Cloudflare at once.
func (a *App) handleEntryNameAdd(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Kind   string `json:"kind"`
		Region string `json:"region"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Kind != "v4" && req.Kind != "v6" {
		writeErr(w, userErr(400, "kind 只能是 v4 或 v6"))
		return
	}
	s := a.store.Get()
	if !a.canSeeEntries(s, u) {
		writeErr(w, userErr(403, "有可用的套餐和流量时才能添加专属域名"))
		return
	}
	if req.Region == "" {
		writeErr(w, userErr(400, "请指定地区"))
		return
	}
	if usr := s.Users[u.ID]; usr == nil || !hasRegion(domainRegionsIn(s, entryGroup(s, usr)), req.Region) {
		writeErr(w, userErr(400, "没有这个地区："+req.Region))
		return
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		var list string
		if err := tx.QueryRowContext(r.Context(), `SELECT entry_extra FROM users WHERE id=? FOR UPDATE`, u.ID).Scan(&list); err != nil {
			return err
		}
		if hasEntryExtra(list, req.Kind, req.Region) {
			return nil
		}
		tok := req.Kind + ":" + req.Region
		if list != "" {
			tok = list + "," + tok
		}
		if len(tok) > 255 {
			return userErr(400, "专属域名太多了")
		}
		_, err := tx.ExecContext(r.Context(), `UPDATE users SET entry_extra=? WHERE id=?`, tok, u.ID)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	log.Printf("user %d: added the %s- entry name (region %q)", u.ID, req.Kind, req.Region)
	// Add it now (the DNS round would within a minute).
	if s := a.store.Get(); a.dns != nil && !a.cfg.NoDNS {
		if usr := s.Users[u.ID]; usr != nil {
			if t := a.userGroupTargets(s, usr, entryGroup(s, usr)); len(t) > 0 {
				if err := a.dns.ensureUserNames(r.Context(), t); err != nil {
					log.Printf("dns: own names of user %d: %v", u.ID, err)
				}
			}
		}
		a.dns.kick()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// mayTry: at most one Cloudflare attempt a minute per name from page loads
// (the DNS rounds keep trying too).
func (d *DNSManager) mayTry(name string) bool {
	d.userMu.Lock()
	defer d.userMu.Unlock()
	if d.userTried == nil {
		d.userTried = map[string]time.Time{}
	}
	if time.Since(d.userTried[name]) < time.Minute {
		return false
	}
	d.userTried[name] = time.Now()
	return true
}

// ensureUserNames: these CNAMEs exist and point at their targets.
func (d *DNSManager) ensureUserNames(ctx context.Context, want map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for name, target := range want {
		recs, err := d.cf.list(ctx, name, "CNAME")
		if err != nil {
			return err
		}
		if len(recs) == 0 {
			err = d.cf.create(ctx, name, "CNAME", target)
			if err == nil {
				log.Printf("dns: added %s CNAME %s", name, target)
			}
		} else if !strings.EqualFold(strings.TrimSuffix(recs[0].Content, "."), target) {
			err = d.cf.update(ctx, name, recs[0].ID, target)
		}
		if err != nil {
			return err
		}
		d.userMu.Lock()
		if d.userReady == nil {
			d.userReady = map[string]string{}
		}
		d.userReady[name] = target
		d.userMu.Unlock()
	}
	return nil
}
