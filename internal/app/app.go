package app

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// App is the panel: website, accounts, billing, rules, DNS. Forwarding
// happens on the agents (see agent.go).
type App struct {
	cfg     *Config
	db      *sql.DB
	store   *Store
	hub     *Hub
	dns     *DNSManager
	mon     *Monitor
	traffic *TrafficGuard
	tests   *ruleTests
	limits  *rateLimiter
	ips     pubIPs
	shed    *shedTracker  // servers running hot come off the entry names
	streams streamLimiter // open monitor streams
	usdt    *usdtState
	tg      *tgState
	probe   *probeState // the probe page (probe.go)
	dlSum   selfSum     // checksum of this program, for /dl (dl.go)

	cutMu  sync.Mutex // cutOffLog (cutoff.go)
	cutWhy string
	cutAt  time.Time

	liveWant atomic.Int64 // when someone last looked at per-rule speeds (unix ns; livebw.go)
}

// apiError is shown to the user as is.
type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string { return e.Msg }

func userErr(status int, msg string) error { return &apiError{status, msg} }

var errDB = userErr(503, "数据库暂时连不上，这次没有保存，请稍后再试")

func New(cfg *Config) (*App, error) {
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return nil, err
	}
	db, err := openDB(cfg)
	if err != nil {
		return nil, err
	}
	a := &App{cfg: cfg, db: db, limits: newRateLimiter()}
	a.store = newStore(a)
	a.hub = newHub(a)
	a.dns = newDNSManager(a)
	a.mon = newMonitor(a)
	a.traffic = newTrafficGuard(a)
	a.tests = newRuleTests()
	a.shed = newShedTracker(a)
	a.usdt = newUSDTState()
	a.tg = newTGState()
	a.probe = newProbeState()
	return a, nil
}

func machineID() string {
	for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if b, err := os.ReadFile(p); err == nil {
			if s := strings.TrimSpace(string(b)); s != "" {
				return s
			}
		}
	}
	h, _ := os.Hostname()
	return "host-" + h
}

// Run starts everything. The disk cache lets agents get their rules even
// before the database answers.
func (a *App) Run(ctx context.Context) error {
	a.store.OnApply(func(s *Snapshot) { a.hub.kick() })
	a.store.OnApply(func(s *Snapshot) { a.dns.kick() })
	a.store.OnApply(func(s *Snapshot) { a.traffic.recheck() })

	go a.store.run(ctx) // started early so writes never wait on it
	if a.store.loadDisk() {
		log.Printf("restored cached rules (version %d)", a.store.Get().Version)
	}

	go func() {
		for i := 0; ; i++ {
			mctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			err := migrate(mctx, a.db)
			cancel()
			if err == nil {
				break
			}
			log.Printf("database not ready: %v", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(min(i+1, 6)) * 10 * time.Second):
			}
		}
		for a.store.loadDB(ctx) != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
		}
		log.Printf("database cache loaded (version %d)", a.store.Get().Version)
		go a.housekeeping(ctx)
		go a.traffic.run(ctx) // after migrate: it reads the traffic tables
		go a.usdtRun(ctx)
		go a.tgRun(ctx)
		go a.cancelOrders(ctx)
	}()

	go a.ips.watch(ctx, a.cfg, func() { a.hub.kick() })
	go a.hub.run(ctx)
	go a.probeTrack(ctx)
	if !a.cfg.NoDNS {
		go a.dns.run(ctx)
		go a.shed.run(ctx)
	}
	return a.serve(ctx)
}

// housekeeping: drop rules of plans that ended more than 7 days ago and old
// sessions/history. The deletes are idempotent.
func (a *App) housekeeping(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		a.purgeExpired(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *App) purgeExpired(ctx context.Context) {
	s := a.store.Get()
	if s == nil {
		return
	}
	now := time.Now()
	var victims []int64
	for _, u := range s.Users {
		if a.cfg.IsAdmin(u.Email) || len(s.UserRules(u.ID)) == 0 {
			continue
		}
		if s.PlanOf(u, now) != nil {
			continue
		}
		ended := u.CreatedAt
		if u.PlanExpires != nil {
			ended = *u.PlanExpires
		}
		if now.Sub(ended) > 7*24*time.Hour {
			victims = append(victims, u.ID)
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if len(victims) > 0 {
		err := a.writeTx(cctx, func(tx *sql.Tx) error {
			for _, id := range victims {
				if _, err := tx.ExecContext(cctx, `DELETE FROM rules WHERE user_id=? AND user_id NOT IN (SELECT id FROM users WHERE plan_expires > UTC_TIMESTAMP() - INTERVAL 7 DAY)`, id); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			log.Printf("purge expired rules: %v", err)
		} else {
			log.Printf("removed rules of %d users whose plan ended over 7 days ago", len(victims))
		}
	}
	a.db.ExecContext(cctx, `DELETE FROM sessions WHERE expires_at < UTC_TIMESTAMP()`)
	a.db.ExecContext(cctx, `DELETE FROM bw_history WHERE ts < UTC_TIMESTAMP() - INTERVAL 7 DAY`)
	a.db.ExecContext(cctx, `DELETE FROM traffic_hourly WHERE hour < UTC_TIMESTAMP() - INTERVAL 2 DAY`)
	a.db.ExecContext(cctx, `DELETE FROM orders WHERE status IN ('pending','cancelled') AND created_at < UTC_TIMESTAMP() - INTERVAL 30 DAY`)
	a.db.ExecContext(cctx, `DELETE FROM tg_auth WHERE expires_at < UTC_TIMESTAMP() - INTERVAL 1 DAY`)
}

// EffectiveRules are the rules that should be forwarding right now: enabled,
// owner not disabled, within the owner's plan (oldest rules first).
func (a *App) EffectiveRules(s *Snapshot, now time.Time) []*Rule {
	if s == nil {
		return nil
	}
	var out []*Rule
	for _, u := range s.Users {
		if u.Disabled {
			continue
		}
		allowed := 0
		if a.cfg.IsAdmin(u.Email) {
			allowed = 1 << 30
		} else if p := s.PlanOf(u, now); p != nil && !a.overQuota(s, u, now) {
			allowed = portsFor(u, p)
		}
		for _, r := range s.UserRules(u.ID) {
			if allowed <= 0 {
				break
			}
			allowed--
			if r.Enabled {
				out = append(out, r)
			}
		}
	}
	return out
}

func isAPIError(err error) (*apiError, bool) {
	var e *apiError
	ok := errors.As(err, &e)
	return e, ok
}
