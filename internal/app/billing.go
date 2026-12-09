package app

import (
	"context"
	"crypto/md5"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var allowedMonths = []int{1, 3, 6, 12}
var payTypes = []string{"alipay", "wxpay"}

func (a *App) handlePlans(w http.ResponseWriter, r *http.Request) {
	s := a.store.Get()
	if s == nil {
		writeErr(w, errDB)
		return
	}
	// Unlisted plans are shown only to the users who are on them, so they
	// can renew. The metered plan is on sale only with a per-TB price.
	cur := 0
	if u := a.currentUser(r); u != nil {
		cur = u.PlanID
	}
	perTB := a.resetFenPerTB(s)
	out := []*Plan{}
	for _, p := range s.Plans {
		if p.Metered && perTB <= 0 {
			continue
		}
		if p.Active || (cur != 0 && p.ID == cur) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Sort < out[j].Sort || (out[i].Sort == out[j].Sort && out[i].ID < out[j].ID)
	})
	writeJSON(w, 200, map[string]any{"plans": out, "months": allowedMonths})
}

// ---- Epay merchant settings (stored in the database; key encrypted) ----

type epayConfig struct {
	Gateway string
	PID     string
	Key     string
	Types   []string
}

func (a *App) epay() (*epayConfig, bool) {
	s := a.store.Get()
	if s == nil {
		return nil, false
	}
	c := &epayConfig{Gateway: s.Settings["epay_gateway"], PID: s.Settings["epay_pid"]}
	if k := s.Settings["epay_key"]; k != "" {
		if b, err := a.open(k); err == nil {
			c.Key = string(b)
		}
	}
	for _, t := range strings.Split(s.Settings["epay_types"], ",") {
		if t = strings.TrimSpace(t); slices.Contains(payTypes, t) {
			c.Types = append(c.Types, t)
		}
	}
	if len(c.Types) == 0 {
		c.Types = payTypes
	}
	return c, c.Gateway != "" && c.PID != "" && c.Key != ""
}

// payMethods: the pay types orders can use now; cfg is nil without Epay.
func (a *App) payMethods() (*epayConfig, []string) {
	var types []string
	cfg, ok := a.epay()
	if ok {
		types = append(types, cfg.Types...)
	} else {
		cfg = nil
	}
	return cfg, append(types, a.usdtTypes()...)
}

// An order not paid within orderPayWindow of being placed is cancelled
// (cancelOrders). Money that still arrives for it later is credited all the
// same: the gateway's notice and the USDT watcher accept cancelled orders.
const orderPayWindow = 10 * time.Minute

var errOrderCancelled = userErr(410, "订单超过 10 分钟没有支付，已自动取消，请重新下单")

// cancelOrders cancels unpaid orders every 20 seconds; the update is
// idempotent.
func (a *App) cancelOrders(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		if n := a.cancelOrdersOnce(ctx); n > 0 {
			log.Printf("cancelled %d unpaid orders older than %s", n, orderPayWindow)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *App) cancelOrdersOnce(ctx context.Context) int64 {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := a.db.ExecContext(cctx, `UPDATE orders SET status='cancelled' WHERE status='pending' AND created_at < UTC_TIMESTAMP() - INTERVAL ? SECOND`, int(orderPayWindow.Seconds()))
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

// startCheckout: the payment for an order just inserted (or shown again);
// deadline is when the order is cancelled.
func (a *App) startCheckout(r *http.Request, cfg *epayConfig, id, title string, fen int, payType string, deadline time.Time) (*checkoutResp, error) {
	return a.checkoutFor(r.Context(), cfg, id, title, fen, payType, deadline)
}

// checkoutFor: startCheckout for callers without a browser request (the
// Telegram bot).
func (a *App) checkoutFor(ctx context.Context, cfg *epayConfig, id, title string, fen int, payType string, deadline time.Time) (*checkoutResp, error) {
	if time.Until(deadline) <= 0 {
		return nil, errOrderCancelled
	}
	if c := usdtChainByPay(payType); c != nil {
		return a.usdtCheckout(ctx, id, fen, c, deadline)
	}
	if cfg == nil {
		return nil, userErr(400, "不支持这种支付方式")
	}
	co, err := a.checkout(ctx, cfg, id, title, fen, payType, "")
	if co != nil {
		co.ExpiresIn = int(time.Until(deadline).Seconds())
	}
	return co, err
}

func (a *App) handlePayTypes(w http.ResponseWriter, r *http.Request, u *authUser) {
	_, types := a.payMethods()
	out := map[string]any{"types": append([]string{}, types...), "ready": len(types) > 0}
	if rate, _ := a.usdtRate(); rate > 0 && len(a.usdtTypes()) > 0 {
		out["usdt_rate"] = math.Round(rate*10000) / 10000
	}
	writeJSON(w, 200, out)
}

func epaySign(values url.Values, key string) string {
	keys := make([]string, 0, len(values))
	for k, v := range values {
		if k != "sign" && k != "sign_type" && len(v) > 0 && v[0] != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	fields := make([]string, 0, len(keys))
	for _, k := range keys {
		fields = append(fields, k+"="+values.Get(k))
	}
	sum := md5.Sum([]byte(strings.Join(fields, "&") + key))
	return hex.EncodeToString(sum[:])
}

func epayVerify(values url.Values, key string) bool {
	if t := values.Get("sign_type"); t != "" && t != "MD5" {
		return false
	}
	for _, v := range values {
		if len(v) != 1 {
			return false
		}
	}
	return subtle.ConstantTimeCompare([]byte(epaySign(values, key)), []byte(strings.ToLower(values.Get("sign")))) == 1
}

func money(fen int) string { return fmt.Sprintf("%d.%02d", fen/100, fen%100) }

// parseMoney parses "12.30" exactly into fen.
func parseMoney(s string) (int, bool) {
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(frac) > 2 || strings.Trim(whole, "0123456789") != "" || strings.Trim(frac, "0123456789") != "" {
		return 0, false
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, err1 := strconv.Atoi(whole)
	f, err2 := strconv.Atoi(frac)
	if err1 != nil || err2 != nil || w > 10000000 {
		return 0, false
	}
	return w*100 + f, true
}

// ---- Plan change arithmetic ----

type planState struct {
	PlanID   int
	Expires  *time.Time
	OldPrice int // current price of the old plan, fen per month
}

// newExpiry: same plan → extend; different plan while active → the old
// plan's remaining value is converted into time on the new plan.
func newExpiry(st planState, plan *Plan, months int, now time.Time) (time.Time, time.Duration) {
	base := now
	var credit time.Duration
	if st.Expires != nil && st.Expires.After(now) && st.PlanID != 0 {
		remaining := st.Expires.Sub(now)
		if st.PlanID == plan.ID {
			base = *st.Expires
			credit = remaining
		} else if st.OldPrice > 0 && plan.PriceFen > 0 {
			credit = time.Duration(math.Floor(float64(remaining) * float64(st.OldPrice) / float64(plan.PriceFen)))
			base = now.Add(credit)
		}
	}
	return base.AddDate(0, months, 0), credit
}

type quoteReq struct {
	PlanID  int    `json:"plan_id"`
	Months  int    `json:"months"`
	PayType string `json:"pay_type,omitempty"`
}

type quote struct {
	Plan       *Plan     `json:"plan"`
	Months     int       `json:"months"`
	AmountFen  int       `json:"amount_fen"`
	CreditDays float64   `json:"credit_days"`
	Expires    time.Time `json:"expires"`
	Change     bool      `json:"change"`
	// KeepsTraffic: the user has bought traffic left; it waits until the
	// monthly plan ends.
	KeepsTraffic bool `json:"keeps_traffic"`
}

func (a *App) makeQuote(u *authUser, req quoteReq) (*quote, error) {
	s := a.store.Get()
	p := s.Plans[req.PlanID]
	if p == nil || p.PriceFen <= 0 || (!p.Active && p.ID != u.PlanID) {
		return nil, userErr(400, "这个套餐不能购买")
	}
	if !slices.Contains(allowedMonths, req.Months) {
		return nil, userErr(400, "购买月数不对")
	}
	if !u.Admin {
		if n, ports := len(s.UserRules(u.ID)), portsFor(u.User, p); n > ports {
			return nil, userErr(400, fmt.Sprintf("你现在有 %d 条规则，这个套餐只有 %d 个端口，请先删掉多出来的规则", n, ports))
		}
	}
	st := planState{PlanID: u.PlanID, Expires: u.PlanExpires}
	if old := s.Plans[u.PlanID]; old != nil {
		st.OldPrice = old.PriceFen
	}
	now := time.Now()
	exp, credit := newExpiry(st, p, req.Months, now)
	q := &quote{Plan: p, Months: req.Months, AmountFen: p.PriceFen * req.Months, Expires: exp,
		CreditDays: math.Round(credit.Hours()/24*10) / 10, Change: s.PlanOf(u.User, now) != nil && u.PlanID != p.ID}
	q.KeepsTraffic = u.MeterBought > 0 && a.meterLeft(u.User) > 0
	return q, nil
}

func (a *App) handleQuote(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req quoteReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	q, err := a.makeQuote(u, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, q)
}

// ---- Orders ----

type Order struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"` // "plan", "reset" (traffic reset) or "traffic" (metered traffic)
	UserID    int64      `json:"user_id,omitempty"`
	Email     string     `json:"email,omitempty"`
	PlanID    int        `json:"plan_id"`
	PlanName  string     `json:"plan_name"`
	Months    int        `json:"months"`
	GB        int        `json:"gb"` // traffic orders: GiB bought
	AmountFen int        `json:"amount_fen"`
	Status    string     `json:"status"`
	PayType   string     `json:"pay_type"`
	TradeNo   string     `json:"trade_no"`
	CreatedAt time.Time  `json:"created_at"`
	PaidAt    *time.Time `json:"paid_at"`
	// USDT orders
	USDTChain  string `json:"usdt_chain,omitempty"`
	USDTMicro  int64  `json:"usdt_micro,omitempty"`
	USDTAmount string `json:"usdt_amount,omitempty"`
	TxURL      string `json:"tx_url,omitempty"`
}

const orderCols = `o.kind, o.user_id, o.plan_id, COALESCE(p.name,''), o.months, o.gb, o.amount_fen, o.status, o.pay_type, o.trade_no, o.created_at, o.paid_at, o.usdt_chain, o.usdt_micro`

func (o *Order) scanDest(paid *sql.NullTime) []any {
	return []any{&o.Kind, &o.UserID, &o.PlanID, &o.PlanName, &o.Months, &o.GB, &o.AmountFen, &o.Status, &o.PayType, &o.TradeNo, &o.CreatedAt, paid, &o.USDTChain, &o.USDTMicro}
}

func (o *Order) finish(paid sql.NullTime) {
	if paid.Valid {
		o.PaidAt = &paid.Time
	}
	if o.USDTMicro > 0 {
		o.USDTAmount = fmtUSDT(o.USDTMicro)
	}
	if c := usdtChainByKey(o.USDTChain); c != nil && o.Status == "paid" && len(o.TradeNo) == 64 && !strings.HasPrefix(o.TradeNo, manualTrade) {
		o.TxURL = c.txLink(o.TradeNo)
	}
}

var orderIDRe = regexp.MustCompile(`^RP[0-9]{14}[0-9a-f]{8}$`)
var tradeRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func (a *App) handleOrderCreate(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req quoteReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	co, err := a.createPlanOrder(r.Context(), u, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, co)
}

// payCheck: the pay type can be used now, and u has not ordered too often.
func (a *App) payCheck(u *authUser, payType string) (*epayConfig, error) {
	cfg, types := a.payMethods()
	if len(types) == 0 {
		return nil, userErr(503, "支付还没有配置好，请联系管理员")
	}
	if !slices.Contains(types, payType) {
		return nil, userErr(400, "不支持这种支付方式")
	}
	if !a.limits.allow("order:"+strconv.FormatInt(u.ID, 10), 20, time.Hour) {
		return nil, userErr(429, "下单太频繁，请稍后再试")
	}
	return cfg, nil
}

func newOrderID() string { return "RP" + time.Now().UTC().Format("20060102150405") + randomHex(4) }

// createPlanOrder: a monthly-plan order and its payment (the buy page and
// the Telegram bot).
func (a *App) createPlanOrder(ctx context.Context, u *authUser, req quoteReq) (*checkoutResp, error) {
	cfg, err := a.payCheck(u, req.PayType)
	if err != nil {
		return nil, err
	}
	q, err := a.makeQuote(u, req)
	if err != nil {
		return nil, err
	}
	id := newOrderID()
	if _, err := a.db.ExecContext(ctx, `INSERT INTO orders (id, user_id, plan_id, months, amount_fen, status, pay_type, created_at) VALUES (?,?,?,?,?,'pending',?,UTC_TIMESTAMP())`,
		id, u.ID, q.Plan.ID, q.Months, q.AmountFen, req.PayType); err != nil {
		return nil, errDB
	}
	co, err := a.checkoutFor(ctx, cfg, id, orderTitle("plan", q.Plan.Name, 0), q.AmountFen, req.PayType, time.Now().Add(orderPayWindow))
	if err != nil {
		return nil, err
	}
	co.OrderID = id
	return co, nil
}

func (a *App) handleOrderQR(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		PayType string `json:"pay_type"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	o, err := a.loadOrder(r.Context(), r.PathValue("id"), u)
	if err != nil {
		writeErr(w, err)
		return
	}
	if o.Status == "paid" {
		writeErr(w, userErr(409, "订单已支付"))
		return
	}
	if o.Status != "pending" {
		writeErr(w, errOrderCancelled)
		return
	}
	// The gateway ties an order number to the pay type it was first sent
	// with, so an order keeps its pay type; pick another by placing a new order.
	if req.PayType != "" && o.PayType != "" && req.PayType != o.PayType {
		writeErr(w, userErr(400, "订单创建后不能更换支付方式，请重新下单"))
		return
	}
	payType := o.PayType
	if payType == "" {
		payType = req.PayType
	}
	// A USDT order keeps the amount it was given while that is reserved,
	// even if new orders cannot be paid in USDT right now.
	cfg, types := a.payMethods()
	if !isUSDTPay(payType) && !slices.Contains(types, payType) {
		writeErr(w, userErr(400, "不支持这种支付方式"))
		return
	}
	co, err := a.startCheckout(r, cfg, o.ID, orderTitle(o.Kind, o.PlanName, o.GB), o.AmountFen, payType, o.CreatedAt.Add(orderPayWindow))
	if err != nil {
		writeErr(w, err)
		return
	}
	co.OrderID = o.ID
	writeJSON(w, 200, co)
}

type checkoutResp struct {
	OrderID   string    `json:"order_id"`
	AmountFen int       `json:"amount_fen"`
	PayType   string    `json:"pay_type"`
	QRImage   string    `json:"qr_image"` // data: URI
	PayURL    string    `json:"pay_url"`  // set when the gateway only offers a page
	Cashier   string    `json:"cashier"`  // fallback: the gateway's submit.php page
	ExpiresIn int       `json:"expires_in"`
	USDT      *usdtInfo `json:"usdt,omitempty"`
}

// checkout: the gateway's own cashier page (submit.php), the usual Epay
// flow: the browser goes there, the user pays on the gateway's page and is
// sent back to /pay/return. The order is paid when /pay/notify says so.
// The link is the same every time for the same order and channel.
func (a *App) checkout(_ context.Context, cfg *epayConfig, orderID, title string, fen int, kind, _ string) (*checkoutResp, error) {
	base := "https://" + a.cfg.Domain
	values := url.Values{
		"pid": {cfg.PID}, "type": {kind}, "out_trade_no": {orderID},
		"notify_url": {base + "/pay/notify"}, "return_url": {base + "/pay/return"},
		"name": {title}, "money": {money(fen)},
	}
	values.Set("sign", epaySign(values, cfg.Key))
	values.Set("sign_type", "MD5")
	return &checkoutResp{AmountFen: fen, PayType: kind, Cashier: cfg.Gateway + "/submit.php?" + values.Encode(), ExpiresIn: 600}, nil
}

func cleanMsg(msg string) string {
	msg = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, msg)
	if r := []rune(msg); len(r) > 120 {
		msg = string(r[:120])
	}
	return msg
}

// handleNotify: the gateway's asynchronous payment notice. It is written
// straight to the database; the order is credited once.
func (a *App) handleNotify(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "fail", 400)
		return
	}
	values := r.Form
	cfg, ok := a.epay()
	id, trade := values.Get("out_trade_no"), values.Get("trade_no")
	if !ok || !orderIDRe.MatchString(id) || !tradeRe.MatchString(trade) || values.Get("trade_status") != "TRADE_SUCCESS" ||
		values.Get("pid") != cfg.PID || !epayVerify(values, cfg.Key) {
		log.Printf("epay notify rejected for %q", id)
		http.Error(w, "fail", 400)
		return
	}
	received, okMoney := parseMoney(values.Get("money"))
	err := a.creditOrder(r.Context(), id, trade, received, okMoney)
	if err != nil {
		log.Printf("epay notify %s: %v", id, err)
		http.Error(w, "fail", 500)
		return
	}
	w.Write([]byte("success"))
}

func (a *App) creditOrder(ctx context.Context, id, trade string, received int, okMoney bool) error {
	was := ""
	err := a.writeTx(ctx, func(tx *sql.Tx) error {
		tx.QueryRowContext(ctx, `SELECT status FROM orders WHERE id=?`, id).Scan(&was)
		return a.creditOrderTx(ctx, tx, id, trade, received, okMoney)
	})
	if err == nil && was != "" && was != "paid" {
		a.tgPaidNotice(id)
	}
	return err
}

// creditOrderTx pays the order inside tx; a paid order is left alone.
func (a *App) creditOrderTx(ctx context.Context, tx *sql.Tx, id, trade string, received int, okMoney bool) error {
	{
		var o Order
		err := tx.QueryRowContext(ctx, `SELECT user_id, plan_id, months, amount_fen, status, kind, gb FROM orders WHERE id=? FOR UPDATE`, id).Scan(&o.UserID, &o.PlanID, &o.Months, &o.AmountFen, &o.Status, &o.Kind, &o.GB)
		if err != nil {
			return fmt.Errorf("order lookup: %w", err)
		}
		if o.Status == "paid" {
			return nil // repeated notice
		}
		if o.Status == "cancelled" {
			log.Printf("order %s: paid after it was cancelled; crediting it", id)
		}
		if !okMoney || received != o.AmountFen {
			return fmt.Errorf("amount mismatch: got %d want %d", received, o.AmountFen)
		}
		if o.Kind == "reset" || o.Kind == "traffic" {
			var err error
			if o.Kind == "reset" {
				err = creditReset(ctx, tx, o.UserID)
			} else {
				err = addTraffic(ctx, tx, o.UserID, o.GB)
			}
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE orders SET status='paid', trade_no=?, paid_at=UTC_TIMESTAMP() WHERE id=?`, trade, id)
			return err
		}
		var st planState
		var planID sql.NullInt64
		var exp sql.NullTime
		if err := tx.QueryRowContext(ctx, `SELECT plan_id, plan_expires FROM users WHERE id=? FOR UPDATE`, o.UserID).Scan(&planID, &exp); err != nil {
			return err
		}
		if planID.Valid {
			st.PlanID = int(planID.Int64)
			tx.QueryRowContext(ctx, `SELECT price_fen FROM plans WHERE id=?`, planID.Int64).Scan(&st.OldPrice)
		}
		if exp.Valid {
			t := exp.Time
			st.Expires = &t
		}
		p := &Plan{ID: o.PlanID}
		if err := tx.QueryRowContext(ctx, `SELECT name, ports, price_fen FROM plans WHERE id=?`, o.PlanID).Scan(&p.Name, &p.Ports, &p.PriceFen); err != nil {
			return err
		}
		until, _ := newExpiry(st, p, o.Months, time.Now().UTC())
		if _, err := tx.ExecContext(ctx, `UPDATE users SET plan_id=?, plan_expires=? WHERE id=?`, p.ID, until.Truncate(time.Second), o.UserID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE orders SET status='paid', trade_no=?, paid_at=UTC_TIMESTAMP() WHERE id=?`, trade, id)
		if err == nil {
			log.Printf("order %s paid: user %d plan %d until %s", id, o.UserID, p.ID, until.Format(time.RFC3339))
		}
		return err
	}
}

// manualTrade starts the trade number of an order an administrator marked
// paid; the administrator's account follows.
const manualTrade = "manual:"

// handleAdminOrderPaid: POST /api/admin/orders/{id}/paid. The administrator
// got the money some other way; the order is credited as if paid (pending or
// cancelled orders; a paid one is left alone).
func (a *App) handleAdminOrderPaid(w http.ResponseWriter, r *http.Request, u *authUser) {
	id := r.PathValue("id")
	if !orderIDRe.MatchString(id) {
		writeErr(w, userErr(404, "订单不存在"))
		return
	}
	var status string
	var fen int
	err := a.db.QueryRowContext(r.Context(), `SELECT status, amount_fen FROM orders WHERE id=?`, id).Scan(&status, &fen)
	if err == sql.ErrNoRows {
		writeErr(w, userErr(404, "订单不存在"))
		return
	}
	if err != nil {
		writeErr(w, errDB)
		return
	}
	if status == "paid" {
		writeErr(w, userErr(409, "这个订单已经是已支付"))
		return
	}
	trade := manualTrade + u.Email
	if len(trade) > 64 {
		trade = trade[:64]
	}
	if err := a.creditOrder(r.Context(), id, trade, fen, true); err != nil {
		writeErr(w, err)
		return
	}
	log.Printf("order %s marked paid by %s (was %s)", id, u.Email, status)
	o, err := a.loadOrder(r.Context(), id, u)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, o)
}

func (a *App) loadOrder(ctx context.Context, id string, u *authUser) (*Order, error) {
	if !orderIDRe.MatchString(id) {
		return nil, userErr(404, "订单不存在")
	}
	o := &Order{ID: id}
	var paid sql.NullTime
	err := a.db.QueryRowContext(ctx, `SELECT `+orderCols+` FROM orders o LEFT JOIN plans p ON p.id=o.plan_id WHERE o.id=?`, id).Scan(o.scanDest(&paid)...)
	if err == sql.ErrNoRows || (err == nil && o.UserID != u.ID && !u.Admin) {
		return nil, userErr(404, "订单不存在")
	}
	if err != nil {
		return nil, errDB
	}
	o.finish(paid)
	return o, nil
}

// handleOrder is polled by the payment dialog; it reads the database
// directly because payment state must never come from a cache.
func (a *App) handleOrder(w http.ResponseWriter, r *http.Request, u *authUser) {
	o, err := a.loadOrder(r.Context(), r.PathValue("id"), u)
	if err != nil {
		writeErr(w, err)
		return
	}
	if o.Status == "paid" && o.UserID == u.ID {
		// Paid in the background (gateway notice, USDT watcher): reload if the
		// cache does not show the new plan or reset yet.
		cur := a.store.Get().Users[u.ID]
		stale := cur != nil && (cur.PlanID != o.PlanID || cur.PlanExpires == nil)
		if o.Kind == "reset" {
			stale = cur != nil && o.PaidAt != nil && (cur.TrafficResetAt == nil || cur.TrafficResetAt.Before(o.PaidAt.Add(-time.Second)))
		}
		if o.Kind == "traffic" {
			stale = cur != nil && o.PaidAt != nil && (cur.MeterAt == nil || cur.MeterAt.Before(o.PaidAt.Add(-time.Second)))
		}
		if stale {
			a.store.reloadNow()
		}
	}
	writeJSON(w, 200, o)
}

func (a *App) handleOrders(w http.ResponseWriter, r *http.Request, u *authUser) {
	a.listOrders(w, r, `WHERE o.user_id=?`, u.ID)
}

func (a *App) listOrders(w http.ResponseWriter, r *http.Request, where string, args ...any) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT o.id, COALESCE(u.email,''), `+orderCols+`
		FROM orders o LEFT JOIN plans p ON p.id=o.plan_id LEFT JOIN users u ON u.id=o.user_id `+where+` ORDER BY o.created_at DESC LIMIT 100`, args...)
	if err != nil {
		writeErr(w, errDB)
		return
	}
	defer rows.Close()
	out := []Order{}
	for rows.Next() {
		var o Order
		var paid sql.NullTime
		if err := rows.Scan(append([]any{&o.ID, &o.Email}, o.scanDest(&paid)...)...); err != nil {
			writeErr(w, errDB)
			return
		}
		o.finish(paid)
		out = append(out, o)
	}
	writeJSON(w, 200, out)
}
