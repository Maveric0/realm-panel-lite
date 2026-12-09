package app

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Monthly traffic quotas.
//
// Each paid plan includes TrafficGB of traffic per calendar month (Hong Kong
// time), counting upload and download together across all of the user's
// rules on all servers. When it runs out the user's rules stop until the 1st
// of next month, or until the user buys a traffic reset, which sets this
// month's usage back to zero. A reset costs the plan's own reset price, or
// else its quota in TB (rounded up) times the per-TB price setting.
//
// The metered plan has no month: the user buys traffic in TB at the same
// per-TB price, less when the amount reaches a bulk price (traffic_tiers). Each purchase is valid for trafficValidDays; purchases add
// up, and every byte the user's rules carry is taken off the one that
// expires first. At zero (used up or expired) the rules pause until more is
// bought. While a monthly plan is paid up, bought traffic is not used (but
// still expires).
//
// The per-TB price has no default: until the administrator sets one in
// 管理 → 设置 → 流量价格, metered traffic is not sold and a plan without
// its own reset price has no reset.

var hkZone = time.FixedZone("HKT", 8*3600)

const gib = uint64(1) << 30

// trafficValidDays: how long bought (metered) traffic can be used.
const trafficValidDays = 30

func monthKey(t time.Time) string { return t.In(hkZone).Format("2006-01") }

// nextMonthStart: when this month's quota starts over.
func nextMonthStart(t time.Time) time.Time {
	h := t.In(hkZone)
	return time.Date(h.Year(), h.Month()+1, 1, 0, 0, 0, 0, hkZone)
}

func quotaBytes(p *Plan) uint64 {
	if p == nil || p.TrafficGB <= 0 {
		return 0
	}
	return uint64(p.TrafficGB) * gib
}

// TrafficGuard keeps every user's traffic for the current month, read from
// the database every two minutes (the panel writes the agents' traffic there
// as their reports arrive). Rules of users over their quota are left out of
// EffectiveRules, so the agents stop forwarding them.
type TrafficGuard struct {
	a     *App
	mu    sync.RWMutex
	month string
	sums  map[int64]uint64
	ok    bool
	over  string // the over-quota set last time, to notice changes

	left    map[int64]int64 // metered balance, read after each deduction
	meterAt time.Time       // when left was read
}

func newTrafficGuard(a *App) *TrafficGuard { return &TrafficGuard{a: a, sums: map[int64]uint64{}} }

func (g *TrafficGuard) run(ctx context.Context) {
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	for {
		g.refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (g *TrafficGuard) refresh(ctx context.Context) {
	month := monthKey(time.Now())
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := g.a.db.QueryContext(cctx, `SELECT user_id, SUM(in_bytes)+SUM(out_bytes) FROM traffic WHERE month=? GROUP BY user_id`, month)
	if err != nil {
		log.Printf("traffic guard: %v", err)
		return // keep the last known numbers
	}
	sums := map[int64]uint64{}
	for rows.Next() {
		var id int64
		var n uint64
		if rows.Scan(&id, &n) == nil {
			sums[id] = n
		}
	}
	rows.Close()
	g.mu.Lock()
	g.month, g.sums, g.ok = month, sums, true
	g.mu.Unlock()
	g.meter(cctx)
	g.recheck()
}

// meter takes the traffic counted since the last run off the balance of
// every metered user. Each user's all-time total is compared with the mark
// stored with the balance, so a missed run loses nothing; traffic counted
// while a monthly plan is paid up only moves the mark.
func (g *TrafficGuard) meter(ctx context.Context) {
	s := g.a.store.Get()
	if s == nil {
		return
	}
	now := time.Now()
	rows, err := g.a.db.QueryContext(ctx, `SELECT u.id, u.meter_mark, COALESCE((SELECT SUM(t.in_bytes)+SUM(t.out_bytes) FROM traffic t WHERE t.user_id=u.id),0) FROM users u WHERE u.meter_bought>0`)
	if err != nil {
		log.Printf("traffic meter: %v", err)
		return
	}
	type mark struct {
		id          int64
		mark, total uint64
	}
	var marks []mark
	for rows.Next() {
		var m mark
		if rows.Scan(&m.id, &m.mark, &m.total) == nil && m.total != m.mark {
			marks = append(marks, m)
		}
	}
	rows.Close()
	for _, m := range marks {
		var take uint64
		if u := s.Users[m.id]; u != nil && m.total > m.mark && g.a.metered(s, u, now) {
			take = m.total - m.mark
		}
		// The mark check makes a run that overlapped another one do nothing;
		// the next run catches up. Traffic beyond what is left is not owed:
		// the rules pause at zero, a few minutes late at most.
		err := g.a.writeTx(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `UPDATE users SET meter_mark=? WHERE id=? AND meter_mark=?`, m.total, m.id, m.mark)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 || take == 0 {
				return nil
			}
			return takeTraffic(ctx, tx, m.id, take)
		})
		if err != nil {
			log.Printf("traffic meter user %d: %v", m.id, err)
		}
	}
	// What is left: the purchases not expired yet. Recomputed for everyone
	// each run, so expiry takes effect within a run.
	if _, err := g.a.db.ExecContext(ctx, `UPDATE users u SET meter_left=(SELECT COALESCE(SUM(l.left_bytes),0) FROM traffic_lots l WHERE l.user_id=u.id AND l.expires_at>UTC_TIMESTAMP()) WHERE u.meter_bought>0`); err != nil {
		log.Printf("traffic meter: %v", err)
		return
	}
	left := map[int64]int64{}
	at := time.Now()
	rows, err = g.a.db.QueryContext(ctx, `SELECT id, meter_left FROM users WHERE meter_bought>0`)
	if err != nil {
		log.Printf("traffic meter: %v", err)
		return
	}
	for rows.Next() {
		var id, n int64
		if rows.Scan(&id, &n) == nil {
			left[id] = n
		}
	}
	rows.Close()
	g.mu.Lock()
	g.left, g.meterAt = left, at
	g.mu.Unlock()
}

// metered: u is on the metered plan right now (admins never are).
func (a *App) metered(s *Snapshot, u *User, now time.Time) bool {
	if a.cfg.IsAdmin(u.Email) {
		return false
	}
	p := s.PlanOf(u, now)
	return p != nil && p.Metered
}

// meterLeft: u's remaining bought traffic in bytes. The guard's figure is
// the latest unless traffic was bought after it was read.
func (a *App) meterLeft(u *User) int64 {
	if g := a.traffic; g != nil {
		g.mu.RLock()
		n, ok := g.left[u.ID]
		at := g.meterAt
		g.mu.RUnlock()
		if ok && (u.MeterAt == nil || u.MeterAt.Before(at.Add(-2*time.Second))) {
			return n
		}
	}
	return u.MeterLeft
}

// recheck tells gost to reconcile when the set of over-quota users changed.
func (g *TrafficGuard) recheck() {
	s := g.a.store.Get()
	if s == nil {
		return
	}
	now := time.Now()
	var ids []string
	for _, u := range s.Users {
		if g.a.overQuota(s, u, now) {
			ids = append(ids, strconv.FormatInt(u.ID, 10))
		}
	}
	sort.Strings(ids)
	key := strings.Join(ids, ",")
	g.mu.Lock()
	changed := key != g.over
	g.over = key
	g.mu.Unlock()
	if changed {
		if key != "" {
			log.Printf("traffic: over quota now: %s", key)
		}
		g.a.hub.kick()
	}
}

// used: this month's traffic of u, minus what a reset bought back.
func (g *TrafficGuard) used(u *User, now time.Time) uint64 {
	if g == nil || u == nil {
		return 0
	}
	month := monthKey(now)
	g.mu.RLock()
	var n uint64
	if g.month == month {
		n = g.sums[u.ID]
	}
	g.mu.RUnlock()
	if u.TrafficMonth == month {
		if u.TrafficBase >= n {
			return 0
		}
		n -= u.TrafficBase
	}
	return n
}

func (a *App) overQuota(s *Snapshot, u *User, now time.Time) bool {
	if a.traffic == nil || a.cfg.IsAdmin(u.Email) {
		return false
	}
	p := s.PlanOf(u, now)
	if p != nil && p.Metered {
		return a.meterLeft(u) <= 0
	}
	q := quotaBytes(p)
	return q > 0 && a.traffic.used(u, now) >= q
}

// resetFenPerTB: the per-TB price in fen; 0 until the administrator sets it.
func (a *App) resetFenPerTB(s *Snapshot) int {
	if s != nil {
		if v, err := strconv.Atoi(s.Settings["traffic_reset_fen_per_tb"]); err == nil && v > 0 {
			return v
		}
	}
	return 0
}

// resetPrice: what a traffic reset costs this user now, or why there is none.
func (a *App) resetPrice(s *Snapshot, u *User, now time.Time) (int, *Plan, error) {
	if a.cfg.IsAdmin(u.Email) {
		return 0, nil, userErr(400, "管理员账号不限流量")
	}
	p := s.PlanOf(u, now)
	if p == nil {
		return 0, nil, userErr(400, "套餐生效中才能购买流量重置")
	}
	if p.Metered {
		return 0, nil, userErr(400, "按流量套餐没有月度额度，用完再买流量就行")
	}
	if p.TrafficGB <= 0 {
		return 0, nil, userErr(400, "你的套餐不限流量")
	}
	fen := a.planResetFen(s, p)
	if fen <= 0 {
		return 0, nil, userErr(400, "你的套餐暂时不能购买流量重置，请联系管理员")
	}
	return fen, p, nil
}

// planResetFen: the plan's own reset price, else its quota in TB (rounded
// up) times the per-TB price; 0 while neither is set.
func (a *App) planResetFen(s *Snapshot, p *Plan) int {
	if p.ResetFen > 0 {
		return p.ResetFen
	}
	return (p.TrafficGB + 1023) / 1024 * a.resetFenPerTB(s)
}

// trafficTier: buying at least MinTB at once costs FenPerTB per TB.
type trafficTier struct {
	MinTB    int `json:"min_tb"`
	FenPerTB int `json:"fen_per_tb"`
}

const maxTrafficTiers = 8

// trafficTiers: the bulk prices from the settings ("<min TB>:<fen per TB>,…"),
// smallest amount first. Unreadable entries are skipped.
func trafficTiers(s *Snapshot) []trafficTier {
	out := []trafficTier{}
	if s == nil {
		return out
	}
	for _, part := range strings.Split(s.Settings["traffic_tiers"], ",") {
		a, b, ok := strings.Cut(strings.TrimSpace(part), ":")
		if !ok {
			continue
		}
		n, err1 := strconv.Atoi(a)
		f, err2 := strconv.Atoi(b)
		if err1 != nil || err2 != nil || n < 2 || n > maxTrafficTB || f < 1 {
			continue
		}
		out = append(out, trafficTier{n, f})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MinTB < out[j].MinTB })
	return out
}

// encodeTiers checks bulk prices from the administrator and writes them
// the way the settings keep them.
func encodeTiers(tiers []trafficTier) (string, error) {
	if len(tiers) > maxTrafficTiers {
		return "", userErr(400, fmt.Sprintf("批量价最多 %d 档", maxTrafficTiers))
	}
	sort.Slice(tiers, func(i, j int) bool { return tiers[i].MinTB < tiers[j].MinTB })
	parts := make([]string, 0, len(tiers))
	for i, t := range tiers {
		if t.MinTB < 2 || t.MinTB > maxTrafficTB {
			return "", userErr(400, fmt.Sprintf("批量价的起买数量要在 2–%d TB 之间", maxTrafficTB))
		}
		if t.FenPerTB < 1 || t.FenPerTB > 10000000 {
			return "", userErr(400, "批量价的每 TB 价格不对")
		}
		if i > 0 && t.MinTB == tiers[i-1].MinTB {
			return "", userErr(400, fmt.Sprintf("批量价里 %d TB 出现了两次", t.MinTB))
		}
		parts = append(parts, strconv.Itoa(t.MinTB)+":"+strconv.Itoa(t.FenPerTB))
	}
	return strings.Join(parts, ","), nil
}

// trafficFenPerTB: the per-TB price for buying gb GiB at once: the cheapest
// bulk price it reaches, never above the normal price.
func (a *App) trafficFenPerTB(s *Snapshot, gb int) int {
	per := a.resetFenPerTB(s)
	for _, t := range trafficTiers(s) {
		if gb >= t.MinTB*1024 && t.FenPerTB < per {
			per = t.FenPerTB
		}
	}
	return per
}

// trafficFen: what gb GiB of traffic costs, rounded up to the fen.
func (a *App) trafficFen(s *Snapshot, gb int) int {
	return (gb*a.trafficFenPerTB(s, gb) + 1023) / 1024
}

// trafficStepGB: traffic is sold in steps of half a TB.
const trafficStepGB = 512

// tbLabel: "0.5 TB", "3 TB", "2.5 TB".
func tbLabel(gb int) string {
	return strconv.FormatFloat(float64(gb)/1024, 'f', -1, 64) + " TB"
}

// trafficInfo goes into /api/me.
type trafficInfo struct {
	Month    string    `json:"month"`
	Used     uint64    `json:"used"`
	Quota    uint64    `json:"quota"` // 0 = no limit
	Over     bool      `json:"over"`
	ResetsAt time.Time `json:"resets_at"`
	ResetFen int       `json:"reset_fen"`  // 0 when a reset can't be bought
	FenPerTB int       `json:"fen_per_tb"` // 0 while the administrator has not set it
	// Tiers: bulk prices for bought traffic (cheaper per TB from MinTB).
	Tiers []trafficTier `json:"tiers"`
	// RateCap: the plan's speed cap for all rules together, Mbps; 0 = none.
	RateCap     int  `json:"rate_cap"`
	CountedSome bool `json:"counted"` // false until the first database read

	// Bought traffic (metered plan). Metered: it is in use now; Left can
	// be below 0 by a little. Bought > 0 with Metered false: kept for when
	// the monthly plan ends.
	Metered bool   `json:"metered"`
	Left    int64  `json:"left"`
	Bought  uint64 `json:"bought"`
	// Lots: the unexpired purchases with traffic left, the one that expires
	// first first (only on /api/me).
	Lots      []trafficLot `json:"lots,omitempty"`
	ValidDays int          `json:"valid_days"`
}

func (a *App) trafficOf(s *Snapshot, u *User, now time.Time) trafficInfo {
	t := trafficInfo{Month: monthKey(now), ResetsAt: nextMonthStart(now), FenPerTB: a.resetFenPerTB(s), Tiers: trafficTiers(s), ValidDays: trafficValidDays}
	t.RateCap = s.RateCap(u, now, a.cfg.IsAdmin(u.Email))
	if a.traffic != nil {
		t.Used = a.traffic.used(u, now)
		a.traffic.mu.RLock()
		t.CountedSome = a.traffic.ok
		a.traffic.mu.RUnlock()
	}
	if !a.cfg.IsAdmin(u.Email) {
		if p := s.PlanOf(u, now); p != nil && !p.Metered {
			t.Quota = quotaBytes(p)
		}
	}
	t.Over = t.Quota > 0 && t.Used >= t.Quota
	if u.MeterBought > 0 {
		t.Bought, t.Left = u.MeterBought, a.meterLeft(u)
	}
	if a.metered(s, u, now) {
		t.Metered = true
		t.Over = t.Left <= 0
	}
	if fen, _, err := a.resetPrice(s, u, now); err == nil {
		t.ResetFen = fen
	}
	return t
}

// handleResetOrder: buy a traffic reset for the current plan.
func (a *App) handleResetOrder(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		PayType string `json:"pay_type"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	cfg, types := a.payMethods()
	if len(types) == 0 {
		writeErr(w, userErr(503, "支付还没有配置好，请联系管理员"))
		return
	}
	if !slices.Contains(types, req.PayType) {
		writeErr(w, userErr(400, "不支持这种支付方式"))
		return
	}
	if !a.limits.allow("order:"+strconv.FormatInt(u.ID, 10), 20, time.Hour) {
		writeErr(w, userErr(429, "下单太频繁，请稍后再试"))
		return
	}
	s := a.store.Get()
	fen, p, err := a.resetPrice(s, u.User, time.Now())
	if err != nil {
		writeErr(w, err)
		return
	}
	id := "RP" + time.Now().UTC().Format("20060102150405") + randomHex(4)
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO orders (id, user_id, plan_id, months, amount_fen, status, pay_type, created_at, kind) VALUES (?,?,?,0,?,'pending',?,UTC_TIMESTAMP(),'reset')`,
		id, u.ID, p.ID, fen, req.PayType); err != nil {
		writeErr(w, errDB)
		return
	}
	co, err := a.startCheckout(r, cfg, id, orderTitle("reset", p.Name, 0), fen, req.PayType, time.Now().Add(orderPayWindow))
	if err != nil {
		writeErr(w, err)
		return
	}
	co.OrderID = id
	writeJSON(w, 200, co)
}

// Traffic is sold 1 to maxTrafficTB at a time; 1 TB = 1024 GiB, as quotas.
const maxTrafficTB = 100

const tib = 1024 * gib

// handleTrafficOrder: buy traffic for the metered plan.
func (a *App) handleTrafficOrder(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		GB      int    `json:"gb"` // a multiple of trafficStepGB
		PayType string `json:"pay_type"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	co, err := a.createTrafficOrder(r.Context(), u, req.GB, req.PayType)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, co)
}

// trafficCheck: u may buy gb of metered traffic now.
func (a *App) trafficCheck(s *Snapshot, u *authUser, gb int) (*Plan, error) {
	if u.Admin {
		return nil, userErr(400, "管理员账号不限流量")
	}
	if gb < trafficStepGB || gb > maxTrafficTB*1024 || gb%trafficStepGB != 0 {
		return nil, userErr(400, fmt.Sprintf("一次可以买 0.5 到 %d TB，按 0.5 TB 递增", maxTrafficTB))
	}
	p := s.MeteredPlan()
	if p == nil || !p.Active || a.resetFenPerTB(s) <= 0 {
		return nil, userErr(400, "按流量套餐暂停销售")
	}
	if timed := s.TimedPlanOf(u.User, time.Now()); timed == nil {
		if n, ports := len(s.UserRules(u.ID)), portsFor(u.User, p); n > ports {
			return nil, userErr(400, fmt.Sprintf("你现在有 %d 条规则，按流量套餐只有 %d 个端口，请先删掉多出来的规则", n, ports))
		}
	}
	return p, nil
}

// createTrafficOrder: an order for gb of metered traffic and its payment
// (the buy page and the Telegram bot).
func (a *App) createTrafficOrder(ctx context.Context, u *authUser, gb int, payType string) (*checkoutResp, error) {
	s := a.store.Get()
	p, err := a.trafficCheck(s, u, gb)
	if err != nil {
		return nil, err
	}
	cfg, err := a.payCheck(u, payType)
	if err != nil {
		return nil, err
	}
	fen := a.trafficFen(s, gb)
	id := newOrderID()
	if _, err := a.db.ExecContext(ctx, `INSERT INTO orders (id, user_id, plan_id, months, amount_fen, status, pay_type, created_at, kind, gb) VALUES (?,?,?,0,?,'pending',?,UTC_TIMESTAMP(),'traffic',?)`,
		id, u.ID, p.ID, fen, payType, gb); err != nil {
		return nil, errDB
	}
	co, err := a.checkoutFor(ctx, cfg, id, orderTitle("traffic", p.Name, gb), fen, payType, time.Now().Add(orderPayWindow))
	if err != nil {
		return nil, err
	}
	co.OrderID = id
	return co, nil
}

// orderTitle: gb is the traffic of a traffic order.
func orderTitle(kind, planName string, gb int) string {
	switch kind {
	case "reset":
		return "流量重置 " + planName
	case "traffic":
		return "转发流量 " + tbLabel(gb)
	}
	return "转发套餐 " + planName
}

// addTraffic runs inside a transaction: gb more traffic for the user,
// valid for trafficValidDays (less when negative, taken from what expires
// first; only an administrator does that). On the first purchase the mark
// starts at the user's all-time traffic so nothing before counts.
func addTraffic(ctx context.Context, tx *sql.Tx, userID int64, gb int) error {
	var bought uint64
	if err := tx.QueryRowContext(ctx, `SELECT meter_bought FROM users WHERE id=? FOR UPDATE`, userID).Scan(&bought); err != nil {
		return err
	}
	delta := int64(gb) * int64(gib)
	if bought == 0 {
		if delta <= 0 {
			return userErr(400, "这个用户还没有买过流量")
		}
		var total uint64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(in_bytes)+SUM(out_bytes),0) FROM traffic WHERE user_id=?`, userID).Scan(&total); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET meter_mark=? WHERE id=?`, total, userID); err != nil {
			return err
		}
	}
	var err error
	if delta > 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO traffic_lots (user_id, bytes, left_bytes, expires_at, created_at) VALUES (?,?,?,UTC_TIMESTAMP() + INTERVAL `+strconv.Itoa(trafficValidDays)+` DAY,UTC_TIMESTAMP())`, userID, delta, delta); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE users SET meter_bought=meter_bought+?, meter_at=UTC_TIMESTAMP() WHERE id=?`, delta, userID)
	} else {
		if err = takeTraffic(ctx, tx, userID, uint64(-delta)); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE users SET meter_at=UTC_TIMESTAMP() WHERE id=?`, userID)
	}
	if err != nil {
		return err
	}
	if err = syncMeterLeft(ctx, tx, userID); err == nil {
		log.Printf("traffic for user %d: %+d GB", userID, gb)
	}
	return err
}

// takeTraffic takes n bytes off the user's unexpired purchases, the one
// that expires first first, and updates meter_left. What is not there is
// not taken.
func takeTraffic(ctx context.Context, tx *sql.Tx, userID int64, n uint64) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, left_bytes FROM traffic_lots WHERE user_id=? AND left_bytes>0 AND expires_at>UTC_TIMESTAMP() ORDER BY expires_at, id FOR UPDATE`, userID)
	if err != nil {
		return err
	}
	type lot struct {
		id   int64
		left uint64
	}
	var lots []lot
	for rows.Next() {
		var l lot
		if err := rows.Scan(&l.id, &l.left); err != nil {
			rows.Close()
			return err
		}
		lots = append(lots, l)
	}
	rows.Close()
	for _, l := range lots {
		if n == 0 {
			break
		}
		d := min(l.left, n)
		if _, err := tx.ExecContext(ctx, `UPDATE traffic_lots SET left_bytes=left_bytes-? WHERE id=?`, d, l.id); err != nil {
			return err
		}
		n -= d
	}
	return syncMeterLeft(ctx, tx, userID)
}

// syncMeterLeft: meter_left is what the user's unexpired purchases have left.
func syncMeterLeft(ctx context.Context, tx *sql.Tx, userID int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE users SET meter_left=(SELECT COALESCE(SUM(left_bytes),0) FROM traffic_lots WHERE user_id=? AND expires_at>UTC_TIMESTAMP()) WHERE id=?`, userID, userID)
	return err
}

// trafficLot: an unexpired purchase with something left, for display.
type trafficLot struct {
	Left      uint64    `json:"left"`
	Bytes     uint64    `json:"bytes"`
	ExpiresAt time.Time `json:"expires_at"`
}

// trafficLots: the user's unexpired purchases with traffic left, the one
// that expires first first.
func (a *App) trafficLots(ctx context.Context, userID int64) []trafficLot {
	out := []trafficLot{}
	if a.db == nil {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, `SELECT left_bytes, bytes, expires_at FROM traffic_lots WHERE user_id=? AND left_bytes>0 AND expires_at>UTC_TIMESTAMP() ORDER BY expires_at, id LIMIT 50`, userID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var l trafficLot
		if rows.Scan(&l.Left, &l.Bytes, &l.ExpiresAt) == nil {
			l.ExpiresAt = l.ExpiresAt.UTC()
			out = append(out, l)
		}
	}
	return out
}

// creditReset runs inside creditOrder's transaction: this month's usage so
// far becomes the user's new baseline.
func creditReset(ctx context.Context, tx *sql.Tx, userID int64) error {
	month := monthKey(time.Now())
	var used uint64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(in_bytes)+SUM(out_bytes),0) FROM traffic WHERE user_id=? AND month=?`, userID, month).Scan(&used); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET traffic_base=?, traffic_month=?, traffic_reset_at=UTC_TIMESTAMP() WHERE id=?`, used, month, userID); err != nil {
		return err
	}
	log.Printf("traffic reset for user %d: %s base %s", userID, month, fmt.Sprint(used))
	return nil
}

// handleAdminTrafficToday: GET /api/admin/traffic-today: all rules' traffic
// since 00:00 today (UTC+8), from the hourly totals. The hours are UTC, and
// UTC+8 midnight is an hour boundary, so the sum is exact.
func (a *App) handleAdminTrafficToday(w http.ResponseWriter, r *http.Request, u *authUser) {
	t := time.Now().In(hkZone)
	since := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, hkZone)
	var in, out uint64
	err := a.db.QueryRowContext(r.Context(), `SELECT CAST(COALESCE(SUM(in_bytes),0) AS UNSIGNED), CAST(COALESCE(SUM(out_bytes),0) AS UNSIGNED)
		FROM traffic_hourly WHERE hour >= ?`, since.UTC()).Scan(&in, &out)
	if err != nil {
		writeErr(w, errDB)
		return
	}
	writeJSON(w, 200, map[string]any{"in_bytes": in, "out_bytes": out, "since": since.Unix()})
}
