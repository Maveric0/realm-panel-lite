package app

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// Rule statistics on the rules page.
//
// "Clear statistics" only changes what the rules page shows: the month's
// counts at that moment are stored in rule_stats and taken off the rule's
// "used" figure until the month ends. Quotas and billing read the traffic
// table, which is left alone, so clearing never gives traffic back.
//
// The traffic summary (the rules page's statistics dialog) shows what was
// really used: the last 24 hours (from traffic_hourly) and this month.

type statsBase struct {
	bytes uint64
	at    time.Time
}

// ruleBaselines: this month's cleared counts of the user's rules.
func (a *App) ruleBaselines(ctx context.Context, userID int64, month string) map[int64]statsBase {
	out := map[int64]statsBase{}
	rows, err := a.db.QueryContext(ctx, `SELECT rule_id, in_bytes+out_bytes, cleared_at FROM rule_stats WHERE user_id=? AND month=?`, userID, month)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var b statsBase
		if rows.Scan(&id, &b.bytes, &b.at) == nil {
			out[id] = b
		}
	}
	return out
}

// handleRuleStatsClear: POST /api/rules/stats/clear {ids}.
func (a *App) handleRuleStatsClear(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 2000 {
		writeErr(w, userErr(400, "请选择 1–2000 条规则"))
		return
	}
	s := a.store.Get()
	var ids []any
	seen := map[int64]bool{}
	for _, id := range req.IDs {
		if x := s.Rules[id]; x != nil && !seen[id] && x.UserID == u.ID {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		writeErr(w, userErr(404, "选中的规则不存在"))
		return
	}
	month := monthKey(time.Now())
	in := "?" + strings.Repeat(",?", len(ids)-1)
	args := append([]any{month, month}, ids...)
	_, err := a.db.ExecContext(r.Context(), `INSERT INTO rule_stats (rule_id, user_id, month, in_bytes, out_bytes, cleared_at)
		SELECT r.id, r.user_id, ?, COALESCE(t.in_bytes,0), COALESCE(t.out_bytes,0), UTC_TIMESTAMP()
		FROM rules r LEFT JOIN traffic t ON t.rule_id=r.id AND t.month=?
		WHERE r.id IN (`+in+`)
		ON DUPLICATE KEY UPDATE user_id=VALUES(user_id), month=VALUES(month), in_bytes=VALUES(in_bytes), out_bytes=VALUES(out_bytes), cleared_at=VALUES(cleared_at)`, args...)
	if err != nil {
		writeErr(w, errDB)
		return
	}
	// The cached month totals may be older than the counts just stored.
	a.mon.trafMu.Lock()
	a.mon.trafAt = time.Time{}
	a.mon.trafMu.Unlock()
	writeJSON(w, 200, map[string]any{"cleared": len(ids)})
}

// handleTrafficSummary: GET /api/traffic/summary, the user's traffic in the
// last 24 hours and this month, in all and per rule.
func (a *App) handleTrafficSummary(w http.ResponseWriter, r *http.Request, u *authUser) {
	ctx := r.Context()
	now := time.Now()
	month := monthKey(now)
	from := now.UTC().Truncate(time.Hour).Add(-23 * time.Hour)
	type ruleSum struct {
		ID     int64  `json:"id"`
		Port   int    `json:"port"`
		Remark string `json:"remark"`
		Day    uint64 `json:"day"`
		Month  uint64 `json:"month"`
	}
	type resp struct {
		Day      uint64       `json:"day"`
		Month    uint64       `json:"month"`
		Rules    []ruleSum    `json:"rules"`
		Gone     [2]uint64    `json:"gone"`            // rules deleted since: day, month
		DaySince *time.Time   `json:"day_since"`       // when hourly counting began, if within the 24 hours
		From     time.Time    `json:"from"`            // start of the 24-hour window
		MonthKey string       `json:"month_key"`       // e.g. 2026-12 (Hong Kong time)
		Quota    *trafficInfo `json:"quota,omitempty"` // the plan's quota (as on the account page)
	}
	sums := func(q string, args ...any) (map[int64]uint64, error) {
		rows, err := a.db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[int64]uint64{}
		for rows.Next() {
			var id int64
			var n uint64
			if rows.Scan(&id, &n) == nil {
				out[id] = n
			}
		}
		return out, rows.Err()
	}
	day, err := sums(`SELECT rule_id, CAST(SUM(in_bytes+out_bytes) AS UNSIGNED) FROM traffic_hourly WHERE user_id=? AND hour>=? GROUP BY rule_id`, u.ID, from)
	if err != nil {
		writeErr(w, errDB)
		return
	}
	mon, err := sums(`SELECT rule_id, in_bytes+out_bytes FROM traffic WHERE user_id=? AND month=?`, u.ID, month)
	if err != nil {
		writeErr(w, errDB)
		return
	}
	out := resp{Rules: []ruleSum{}, From: from, MonthKey: month}
	var first time.Time
	if a.db.QueryRowContext(ctx, `SELECT MIN(hour) FROM traffic_hourly`).Scan(&first) != nil || first.After(from) {
		if first.IsZero() {
			first = now.UTC().Truncate(time.Hour)
		}
		out.DaySince = &first
	}
	s := a.store.Get()
	mine := map[int64]bool{}
	for _, x := range s.UserRules(u.ID) {
		mine[x.ID] = true
		out.Rules = append(out.Rules, ruleSum{ID: x.ID, Port: x.Port, Remark: x.Remark, Day: day[x.ID], Month: mon[x.ID]})
	}
	for id, n := range day {
		out.Day += n
		if !mine[id] {
			out.Gone[0] += n
		}
	}
	for id, n := range mon {
		out.Month += n
		if !mine[id] {
			out.Gone[1] += n
		}
	}
	if usr := s.Users[u.ID]; usr != nil {
		t := a.trafficOf(s, usr, now)
		out.Quota = &t
	}
	writeJSON(w, 200, out)
}
