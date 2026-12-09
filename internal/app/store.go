package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Plan struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Ports    int    `json:"ports"`
	PriceFen int    `json:"price_fen"`
	Sort     int    `json:"sort"`
	Active   bool   `json:"active"`
	// TrafficGB is the monthly quota (upload + download); 0 means no limit.
	TrafficGB int `json:"traffic_gb"`
	// Metered: no monthly fee and no plan expiry. Users buy traffic in TB;
	// each purchase is valid for trafficValidDays, and the rules pause when
	// none is left.
	Metered bool `json:"metered"`
	// RateCapMbps: the most all of a user's rules together may carry on
	// each server (0 = no cap; each rule keeps its own limit).
	RateCapMbps int `json:"rate_cap_mbps"`
	// ResetFen: price of a traffic reset; 0 = quota TB (rounded up) × the
	// per-TB price.
	ResetFen int `json:"reset_fen"`
}

type User struct {
	ID          int64      `json:"id"`
	Email       string     `json:"email"`
	PassHash    string     `json:"pass_hash"`
	PlanID      int        `json:"plan_id"`
	PlanExpires *time.Time `json:"plan_expires"`
	Disabled    bool       `json:"disabled"`
	CreatedAt   time.Time  `json:"created_at"`
	// Traffic already used in TrafficMonth when the user last bought a reset;
	// it is subtracted from that month's total.
	TrafficBase    uint64     `json:"traffic_base"`
	TrafficMonth   string     `json:"traffic_month"`
	TrafficResetAt *time.Time `json:"traffic_reset_at"`
	// Metered traffic: MeterBought is everything ever bought (0 = the user
	// never bought any), MeterLeft what remains (may dip below 0 by the few
	// minutes counters lag), MeterMark the user's all-time traffic already
	// accounted for, MeterAt when traffic was last added.
	MeterBought uint64     `json:"meter_bought"`
	MeterLeft   int64      `json:"meter_left"`
	MeterMark   uint64     `json:"meter_mark"`
	MeterAt     *time.Time `json:"meter_at"`
	// PortsOverride: set by an administrator, replaces the plan's port
	// count while the user has a plan. nil = the plan's.
	PortsOverride *int `json:"ports_override"`
	// RateCapOverride: set by an administrator instead of the plan's speed
	// cap (Mbps; 0 = no cap). nil follows the plan.
	RateCapOverride *int `json:"rate_cap_override"`
	Group           int  `json:"grp"` // 0: the default group
	// EntryLabel: the user's own entry name is EntryLabel.<suffix>, a CNAME
	// of their group's entry domain (userdns.go). "" until assigned.
	EntryLabel string `json:"entry_label"`
	// EntryExtra: the v4-<label> (IPv4 only) and v6-<label> (IPv6 only)
	// names the user asked for, per region: "v4:sg,v6:hk" (see entryHas).
	EntryExtra string `json:"entry_extra"`
	// TGID, TGName: the Telegram account bound for logging in (0: none) and
	// its @username or name, for showing.
	TGID   int64  `json:"tg_id,omitempty"`
	TGName string `json:"tg_name,omitempty"`
}

// entryHas: u has their kind ("v4" / "v6") name for region's domain.
func (u *User) entryHas(kind, region string) bool {
	if u == nil {
		return false
	}
	return hasEntryExtra(u.EntryExtra, kind, region)
}

func hasEntryExtra(list, kind, region string) bool {
	for _, t := range strings.Split(list, ",") {
		if t == kind+":"+region {
			return true
		}
	}
	return false
}

type Rule struct {
	ID         int64    `json:"id"`
	UserID     int64    `json:"user_id"`
	Port       int      `json:"port"`
	TargetHost string   `json:"target_host"`
	TargetPort int      `json:"target_port"`
	RateMbps   int      `json:"rate_mbps"`
	Enabled    bool     `json:"enabled"`
	Remark     string   `json:"remark"`
	Regions    []string `json:"regions"` // where it runs: region codes, at least one
	// Targets: every target in order; the first is also in TargetHost and
	// TargetPort. Balance: how a new connection picks one. ProxyProtocol:
	// the PROXY header sent to the target (see targets.go).
	Targets       []Target  `json:"targets"`
	Balance       string    `json:"balance"`
	ProxyProtocol int       `json:"proxy_protocol"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	// Group: where it runs (its owner's group). After a move it also runs
	// in PrevGroup, in PrevRegions, until PrevUntil. PortConflict: the
	// port is taken in Group, so it does not run there yet.
	Group        int        `json:"grp"`
	PrevGroup    int        `json:"prev_grp"`
	PrevRegions  []string   `json:"prev_regions"`
	PrevUntil    *time.Time `json:"prev_until"`
	PortConflict bool       `json:"port_conflict"`
}

type Domain struct {
	ID        int       `json:"id"`
	Name      string    `json:"name"`
	Region    string    `json:"region"`
	Group     int       `json:"grp"`
	CreatedAt time.Time `json:"created_at"`
}

type Session struct {
	UserID  int64     `json:"user_id"`
	Expires time.Time `json:"expires"`
}

// Snapshot is everything read through the one-day cache. It is replaced as a
// whole; readers never see a half-updated view.
type Snapshot struct {
	Version  int64               `json:"version"`
	LoadedAt time.Time           `json:"loaded_at"`
	Plans    map[int]*Plan       `json:"plans"`
	Users    map[int64]*User     `json:"users"`
	Rules    map[int64]*Rule     `json:"rules"`
	Domains  []*Domain           `json:"domains"`
	Sessions map[string]*Session `json:"sessions"`
	Settings map[string]string   `json:"settings"`
	// ServerRegions: regions set by an admin, by server ID.
	ServerRegions map[string]string      `json:"server_regions"`
	Groups        map[int]*Group         `json:"groups"`
	ServerGroups  map[string]int         `json:"server_groups"`  // set by an admin; the rest are in the default group
	ServerMoves   map[string]*ServerMove `json:"server_moves"`   // servers on their way to another group
	ServerDNSOff  map[string]bool        `json:"server_dns_off"` // kept off the entry names by an admin (still forwarding)
	emails        map[string]int64
}

func (s *Snapshot) index() {
	s.emails = make(map[string]int64, len(s.Users))
	for _, u := range s.Users {
		s.emails[strings.ToLower(u.Email)] = u.ID
	}
}

// UserByTG: the user who bound this Telegram account, or nil.
func (s *Snapshot) UserByTG(tgID int64) *User {
	if tgID == 0 {
		return nil
	}
	for _, u := range s.Users {
		if u.TGID == tgID {
			return u
		}
	}
	return nil
}

func (s *Snapshot) UserByEmail(email string) *User {
	if id, ok := s.emails[strings.ToLower(email)]; ok {
		return s.Users[id]
	}
	return nil
}

// PlanOf returns the user's active plan, or nil when on the free tier.
// PlanOf: the plan in effect. A paid monthly plan comes first; while it
// runs, bought traffic is kept untouched. Otherwise a user who ever bought
// traffic is on the metered plan, even with none left (the rules pause but
// are kept).
func (s *Snapshot) PlanOf(u *User, now time.Time) *Plan {
	if u == nil {
		return nil
	}
	if p := s.TimedPlanOf(u, now); p != nil {
		return p
	}
	if u.MeterBought > 0 {
		return s.MeteredPlan()
	}
	return nil
}

// RateCap: the speed cap for all of u's rules together now, in Mbps; 0 =
// none. An administrator's setting for the user wins over the plan's;
// administrator accounts have no plan cap.
func (s *Snapshot) RateCap(u *User, now time.Time, admin bool) int {
	if u == nil {
		return 0
	}
	if u.RateCapOverride != nil {
		return *u.RateCapOverride
	}
	if admin {
		return 0
	}
	if p := s.PlanOf(u, now); p != nil && p.RateCapMbps > 0 {
		return p.RateCapMbps
	}
	return 0
}

// portsFor: how many rules u may run on plan p (0 without a plan).
func portsFor(u *User, p *Plan) int {
	if p == nil {
		return 0
	}
	if u != nil && u.PortsOverride != nil {
		return *u.PortsOverride
	}
	return p.Ports
}

// TimedPlanOf: the monthly plan, if one is paid up.
func (s *Snapshot) TimedPlanOf(u *User, now time.Time) *Plan {
	if u == nil || u.PlanID == 0 || u.PlanExpires == nil || !u.PlanExpires.After(now) {
		return nil
	}
	if p := s.Plans[u.PlanID]; p != nil && !p.Metered {
		return p
	}
	return nil
}

// MeteredPlan: the pay-per-traffic plan (at most one exists).
func (s *Snapshot) MeteredPlan() *Plan {
	var out *Plan
	for _, p := range s.Plans {
		if p.Metered && (out == nil || p.ID < out.ID) {
			out = p
		}
	}
	return out
}

func (s *Snapshot) UserRules(uid int64) []*Rule {
	var out []*Rule
	for _, r := range s.Rules {
		if r.UserID == uid {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

type Store struct {
	a       *App
	mu      sync.RWMutex
	snap    *Snapshot
	reload  chan chan error
	onApply []func(*Snapshot)
}

func newStore(a *App) *Store {
	return &Store{a: a, reload: make(chan chan error)}
}

func (st *Store) Get() *Snapshot {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.snap
}

func (st *Store) cachePath() string { return filepath.Join(st.a.cfg.StateDir, "cache.json") }

// loadDisk restores the last snapshot so forwarding keeps working while the
// database is unreachable (e.g. right after a reboot).
func (st *Store) loadDisk() bool {
	raw, err := os.ReadFile(st.cachePath())
	if err != nil {
		return false
	}
	s := &Snapshot{}
	if err := json.Unmarshal(raw, s); err != nil {
		log.Printf("cache file unreadable: %v", err)
		return false
	}
	s.index()
	st.set(s)
	return true
}

func (st *Store) saveDisk(s *Snapshot) {
	raw, err := json.Marshal(s)
	if err != nil {
		return
	}
	tmp := st.cachePath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		os.Rename(tmp, st.cachePath())
	}
}

func (st *Store) set(s *Snapshot) {
	st.mu.Lock()
	st.snap = s
	hooks := st.onApply
	st.mu.Unlock()
	for _, h := range hooks {
		h(s)
	}
}

func (st *Store) OnApply(f func(*Snapshot)) {
	st.mu.Lock()
	st.onApply = append(st.onApply, f)
	st.mu.Unlock()
}

// reloadNow reloads synchronously (used right after the panel's own writes).
func (st *Store) reloadNow() {
	done := make(chan error, 1)
	select {
	case st.reload <- done:
		<-done
	case <-time.After(30 * time.Second):
	}
}

// run keeps the cache fresh: a full reload when the version in the database
// moves, or at the latest after one day. The version check is one tiny query a
// minute.
func (st *Store) run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	var waiters []chan error
	for {
		need := false
		select {
		case <-ctx.Done():
			return
		case w := <-st.reload:
			waiters = append(waiters, w)
			need = true
		case <-tick.C:
			cur := st.Get()
			if cur == nil || time.Since(cur.LoadedAt) > 24*time.Hour {
				need = true
			} else {
				var v int64
				qctx, cancel := context.WithTimeout(ctx, 15*time.Second)
				err := st.a.db.QueryRowContext(qctx, `SELECT v FROM meta WHERE k='version'`).Scan(&v)
				cancel()
				need = err == nil && v != cur.Version
			}
		}
		if !need {
			continue
		}
		err := st.loadDB(ctx)
		if err != nil {
			log.Printf("cache reload failed: %v", err)
		}
		for _, w := range waiters {
			w <- err
		}
		waiters = nil
	}
}

// loadDB reads the version first, then all tables in parallel. A change that
// lands mid-load leaves the version behind, so the next check reloads again.
func (st *Store) loadDB(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	db := st.a.db
	s := &Snapshot{LoadedAt: time.Now(), Plans: map[int]*Plan{}, Users: map[int64]*User{}, Rules: map[int64]*Rule{}, Sessions: map[string]*Session{}, Settings: map[string]string{}, ServerRegions: map[string]string{}, Groups: map[int]*Group{}, ServerGroups: map[string]int{}, ServerMoves: map[string]*ServerMove{}, ServerDNSOff: map[string]bool{}}
	if err := db.QueryRowContext(ctx, `SELECT v FROM meta WHERE k='version'`).Scan(&s.Version); err != nil {
		return err
	}
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	run := func(f func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f(); err != nil {
				errs <- err
			}
		}()
	}
	query := func(q string, scan func(*sql.Rows) error) func() error {
		return func() error {
			rows, err := db.QueryContext(ctx, q)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				if err := scan(rows); err != nil {
					return err
				}
			}
			return rows.Err()
		}
	}
	run(query(`SELECT id, name, ports, price_fen, sort, active, traffic_gb, metered, rate_cap_mbps, reset_fen FROM plans`, func(r *sql.Rows) error {
		p := &Plan{}
		if err := r.Scan(&p.ID, &p.Name, &p.Ports, &p.PriceFen, &p.Sort, &p.Active, &p.TrafficGB, &p.Metered, &p.RateCapMbps, &p.ResetFen); err != nil {
			return err
		}
		s.Plans[p.ID] = p
		return nil
	}))
	run(query(`SELECT id, email, pass_hash, COALESCE(plan_id,0), plan_expires, disabled, created_at, traffic_base, traffic_month, traffic_reset_at, meter_bought, meter_left, meter_mark, meter_at, ports_override, rate_cap_override, grp, COALESCE(entry_label,''), entry_extra, COALESCE(tg_id,0), tg_name FROM users`, func(r *sql.Rows) error {
		u := &User{}
		var exp, reset, meterAt sql.NullTime
		var ports, rateCap sql.NullInt64
		if err := r.Scan(&u.ID, &u.Email, &u.PassHash, &u.PlanID, &exp, &u.Disabled, &u.CreatedAt, &u.TrafficBase, &u.TrafficMonth, &reset, &u.MeterBought, &u.MeterLeft, &u.MeterMark, &meterAt, &ports, &rateCap, &u.Group, &u.EntryLabel, &u.EntryExtra, &u.TGID, &u.TGName); err != nil {
			return err
		}
		if ports.Valid {
			n := int(ports.Int64)
			u.PortsOverride = &n
		}
		if rateCap.Valid {
			n := int(rateCap.Int64)
			u.RateCapOverride = &n
		}
		if meterAt.Valid {
			t := meterAt.Time
			u.MeterAt = &t
		}
		if exp.Valid {
			t := exp.Time
			u.PlanExpires = &t
		}
		if reset.Valid {
			t := reset.Time
			u.TrafficResetAt = &t
		}
		s.Users[u.ID] = u
		return nil
	}))
	run(query(`SELECT id, user_id, port, target_host, target_port, rate_mbps, enabled, remark, regions, targets, balance, proxy_protocol, created_at, updated_at, grp, prev_grp, prev_regions, prev_until, port_conflict FROM rules`, func(r *sql.Rows) error {
		x := &Rule{}
		var regions, targets, prevRegions string
		var prevUntil sql.NullTime
		if err := r.Scan(&x.ID, &x.UserID, &x.Port, &x.TargetHost, &x.TargetPort, &x.RateMbps, &x.Enabled, &x.Remark, &regions, &targets, &x.Balance, &x.ProxyProtocol, &x.CreatedAt, &x.UpdatedAt,
			&x.Group, &x.PrevGroup, &prevRegions, &prevUntil, &x.PortConflict); err != nil {
			return err
		}
		if prevUntil.Valid && x.PrevGroup > 0 {
			t := prevUntil.Time
			x.PrevUntil = &t
			x.PrevRegions = parseRegions(prevRegions)
		} else {
			x.PrevGroup = 0
		}
		x.Targets = splitTargets(targets)
		if !validBalance(x.Balance) {
			x.Balance = balanceRandom
		}
		x.Regions = parseRegions(regions)
		s.Rules[x.ID] = x
		return nil
	}))
	run(query(`SELECT id, name, region, grp, created_at FROM domains ORDER BY id`, func(r *sql.Rows) error {
		d := &Domain{}
		if err := r.Scan(&d.ID, &d.Name, &d.Region, &d.Group, &d.CreatedAt); err != nil {
			return err
		}
		s.Domains = append(s.Domains, d)
		return nil
	}))
	run(query(`SELECT id, name, created_at FROM user_groups`, func(r *sql.Rows) error {
		g := &Group{}
		if err := r.Scan(&g.ID, &g.Name, &g.CreatedAt); err != nil {
			return err
		}
		s.Groups[g.ID] = g
		return nil
	}))
	run(query(`SELECT server_id, grp FROM server_groups`, func(r *sql.Rows) error {
		var id string
		var g int
		if err := r.Scan(&id, &g); err != nil {
			return err
		}
		s.ServerGroups[id] = g
		return nil
	}))
	run(query(`SELECT server_id FROM server_dns_off`, func(r *sql.Rows) error {
		var id string
		if err := r.Scan(&id); err != nil {
			return err
		}
		s.ServerDNSOff[id] = true
		return nil
	}))
	run(query(`SELECT server_id, from_grp, to_grp, switch_at FROM server_moves`, func(r *sql.Rows) error {
		var id string
		m := &ServerMove{}
		if err := r.Scan(&id, &m.From, &m.To, &m.SwitchAt); err != nil {
			return err
		}
		m.SwitchAt = m.SwitchAt.UTC()
		s.ServerMoves[id] = m
		return nil
	}))
	run(query(`SELECT server_id, region FROM server_regions`, func(r *sql.Rows) error {
		var id, region string
		if err := r.Scan(&id, &region); err != nil {
			return err
		}
		s.ServerRegions[id] = region
		return nil
	}))
	run(query(`SELECT token_hash, user_id, expires_at FROM sessions WHERE expires_at > UTC_TIMESTAMP()`, func(r *sql.Rows) error {
		var h string
		x := &Session{}
		if err := r.Scan(&h, &x.UserID, &x.Expires); err != nil {
			return err
		}
		s.Sessions[h] = x
		return nil
	}))
	run(query(`SELECT k, v FROM settings`, func(r *sql.Rows) error {
		var k, v string
		if err := r.Scan(&k, &v); err != nil {
			return err
		}
		s.Settings[k] = v
		return nil
	}))
	wg.Wait()
	close(errs)
	if err := <-errs; err != nil {
		return err
	}
	sort.Slice(s.Domains, func(i, j int) bool { return s.Domains[i].ID < s.Domains[j].ID })
	s.index()
	st.set(s)
	st.saveDisk(s)
	return nil
}

// addSession puts a session the panel just wrote (or found in the
// database) into the live cache without a full reload.
func (st *Store) addSession(hash string, sess *Session) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.snap == nil {
		return
	}
	cp := *st.snap
	cp.Sessions = make(map[string]*Session, len(st.snap.Sessions)+1)
	for k, v := range st.snap.Sessions {
		cp.Sessions[k] = v
	}
	cp.Sessions[hash] = sess
	st.snap = &cp
}
