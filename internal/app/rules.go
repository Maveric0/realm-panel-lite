package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

func isDuplicate(err error) bool {
	var me *mysql.MySQLError
	return errors.As(err, &me) && me.Number == 1062
}

type ruleInput struct {
	Port int `json:"port"`
	// Targets: one "host:port" per line.
	Targets string `json:"targets"`
	// TargetHost, TargetPort: the first target, filled in by validateRule.
	TargetHost string `json:"-"`
	TargetPort int    `json:"-"`
	// Balance and ProxyProtocol: absent on update means unchanged; on
	// create, random and off.
	Balance       *string `json:"balance"`
	ProxyProtocol *int    `json:"proxy_protocol"`
	RateMbps      int     `json:"rate_mbps"`
	Enabled       *bool   `json:"enabled"`
	Remark        string  `json:"remark"`
	// Regions: where the rule runs. Create: empty means every region that has
	// an entry domain. Update: absent means unchanged.
	Regions []string `json:"regions"`

	targets  []Target // parsed by validateRule
	imported bool     // errors name targets, not lines of the form
}

// checkRegions validates the chosen regions: known, and either offered now
// in group g (they have an entry domain there) or already on the rule.
// Returns them in order.
func (a *App) checkRegions(in []string, keep []string, g int) ([]string, error) {
	offered := domainRegionsIn(a.store.Get(), g)
	want := map[string]bool{}
	for _, c := range in {
		if !hasRegion(offered, c) && !hasRegion(keep, c) {
			return nil, userErr(400, "没有这个地区："+c)
		}
		want[c] = true
	}
	out := orderRegions(want)
	if len(out) == 0 {
		return nil, userErr(400, "至少选择一个地区")
	}
	return out, nil
}

var hostRe = regexp.MustCompile(`^(?i)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

func (a *App) validateRule(in *ruleInput) error {
	if in.Port < a.cfg.PortMin || in.Port > a.cfg.PortMax {
		return userErr(400, "端口必须在 "+strconv.Itoa(a.cfg.PortMin)+"–"+strconv.Itoa(a.cfg.PortMax)+" 之间")
	}
	if a.cfg.PortReserved(in.Port) {
		return userErr(400, "这个端口留给系统使用，请换一个")
	}
	targets, err := parseTargets(in.Targets, a.forbiddenTarget, in.imported)
	if err != nil {
		return err
	}
	in.targets = targets
	in.TargetHost, in.TargetPort = targets[0].Host, targets[0].Port
	if in.Balance != nil && !validBalance(*in.Balance) {
		return userErr(400, "负载均衡策略不对")
	}
	if in.ProxyProtocol != nil && (*in.ProxyProtocol < ppOff || *in.ProxyProtocol > ppMaxMode) {
		return userErr(400, "Proxy Protocol 设置不对")
	}
	if in.RateMbps == 0 {
		in.RateMbps = maxRateMbps
	}
	if in.RateMbps < 1 || in.RateMbps > maxRateMbps {
		return errRate
	}
	in.Remark = strings.TrimSpace(in.Remark)
	if len([]rune(in.Remark)) > 32 {
		return userErr(400, "备注最多 32 个字")
	}
	return nil
}

var forbiddenNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/3", "::/128", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8", "64:ff9b::/96", "2001:db8::/32"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// forbiddenIP keeps rules from reaching this system itself: local, private
// and link-local networks, the panel and any of our servers.
func forbiddenIP(ip netip.Addr, allowLoopback bool, ours func(string) bool) string {
	ip = ip.Unmap()
	if allowLoopback && ip.IsLoopback() {
		return ""
	}
	for _, p := range forbiddenNets {
		if p.Contains(ip) {
			return "目标不能是内网、本机或保留地址"
		}
	}
	if ours(ip.String()) {
		return "目标不能是本系统的服务器"
	}
	return ""
}

func (a *App) forbiddenTarget(ip netip.Addr) string {
	return forbiddenIP(ip, a.cfg.TestAllowLoopback, a.isOurIP)
}

// isOurIP: the panel's own addresses or any forwarding server's.
func (a *App) isOurIP(ip string) bool {
	if v4, v6 := a.ips.get(); ip == v4 || ip == v6 {
		return true
	}
	return a.hub.knownIP(ip)
}

func (a *App) handleRules(w http.ResponseWriter, r *http.Request, u *authUser) {
	s := a.store.Get()
	type ruleView struct {
		*Rule
		Regions    []string   `json:"regions"`
		Active     bool       `json:"active"`
		Problem    string     `json:"problem,omitempty"`
		MonthBytes uint64     `json:"month_bytes"`           // this month, upload + download (since the statistics were cleared)
		StatsSince *time.Time `json:"stats_since,omitempty"` // when the owner cleared them this month
		// MovedUntil: the entry addresses changed (the owner moved to
		// another group); the old ones work until then.
		MovedUntil *time.Time `json:"moved_until,omitempty"`
		// PortTaken: the port is taken where the rule runs now; it waits.
		PortTaken bool `json:"port_taken,omitempty"`
		// MovedHold: a rule of the owner waits for its port in the new
		// group, so their entry stays on the old one (holdmove.go).
		MovedHold bool `json:"moved_hold,omitempty"`
	}
	month := a.mon.monthTraffic(r.Context())
	base := a.ruleBaselines(r.Context(), u.ID, monthKey(time.Now()))
	active := map[int64]bool{}
	for _, x := range a.EffectiveRules(s, time.Now()) {
		active[x.ID] = true
	}
	out := []ruleView{}
	_, held := heldUsers(s)[u.ID]
	for _, x := range s.UserRules(u.ID) {
		t := month[x.ID]
		v := ruleView{Rule: x, Regions: a.ruleRegions(x), Active: active[x.ID], MonthBytes: t[0] + t[1]}
		if b, ok := base[x.ID]; ok {
			v.MonthBytes = 0
			if t[0]+t[1] > b.bytes {
				v.MonthBytes = t[0] + t[1] - b.bytes
			}
			at := b.at
			v.StatsSince = &at
		}
		if x.PrevGroup > 0 && x.PrevUntil != nil && x.PrevUntil.After(time.Now()) {
			v.MovedUntil = x.PrevUntil
		}
		v.MovedHold = held
		if x.PortConflict && v.Active {
			v.Active, v.PortTaken = false, true
			v.Problem = "这个端口在当前线路上已被占用，换一个端口即可恢复"
			if held && x.PrevGroup > 0 {
				v.Problem = "这个端口在新线路上已被占用。换一个端口前，你的入口继续走原线路，暂不受影响"
			}
		} else if v.Active {
			v.Problem = a.hub.problem(x.ID)
		} else if x.Enabled {
			if usr := s.Users[u.ID]; usr != nil && a.overQuota(s, usr, time.Now()) {
				if a.metered(s, usr, time.Now()) {
					v.Problem = "购买的流量已用完或已过期，再买流量后自动恢复"
				} else {
					v.Problem = "本月流量已用完，购买流量重置或等下月 1 号自动恢复"
				}
			} else {
				v.Problem = "超出套餐端口数或套餐已到期，暂停中"
			}
		}
		out = append(out, v)
	}
	writeJSON(w, 200, out)
}

func (a *App) ruleQuota(ctx context.Context, tx *sql.Tx, u *authUser) error {
	if u.Admin {
		return nil
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM rules WHERE user_id=? FOR UPDATE`, u.ID).Scan(&n); err != nil {
		return errDB
	}
	// Plan state from the database, not the cache: it may have just changed.
	var planID, override sql.NullInt64
	var exp sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT plan_id, plan_expires, ports_override FROM users WHERE id=?`, u.ID).Scan(&planID, &exp, &override); err != nil {
		return errDB
	}
	ports := 0
	if planID.Valid && exp.Valid && exp.Time.After(time.Now()) {
		if err := tx.QueryRowContext(ctx, `SELECT ports FROM plans WHERE id=? AND metered=0`, planID.Int64).Scan(&ports); err != nil && err != sql.ErrNoRows {
			return errDB
		}
	}
	if ports == 0 {
		// No monthly plan: the metered plan, if the user ever bought traffic.
		// Rules can be added with none left; they start once more is bought.
		err := tx.QueryRowContext(ctx, `SELECT p.ports FROM plans p JOIN users u ON u.id=? AND u.meter_bought>0 WHERE p.metered=1 ORDER BY p.id LIMIT 1`, u.ID).Scan(&ports)
		if err != nil && err != sql.ErrNoRows {
			return errDB
		}
	}
	planned := ports > 0
	if !planned {
		// A plan with 0 ports still counts as a plan for the override.
		var n int
		tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users u WHERE u.id=? AND ((u.plan_expires > UTC_TIMESTAMP() AND u.plan_id IN (SELECT id FROM plans WHERE metered=0)) OR u.meter_bought>0)`, u.ID).Scan(&n)
		planned = n > 0
	}
	if planned && override.Valid {
		ports = int(override.Int64)
	}
	if ports == 0 {
		if planned {
			return userErr(403, "你的套餐没有转发端口")
		}
		return userErr(403, "免费账号不能添加转发规则，请先购买套餐")
	}
	if n >= ports {
		return userErr(403, "套餐的 "+strconv.Itoa(ports)+" 个端口已经用完")
	}
	return nil
}

func (a *App) handleRuleCreate(w http.ResponseWriter, r *http.Request, u *authUser) {
	var in ruleInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if err := a.validateRule(&in); err != nil {
		writeErr(w, err)
		return
	}
	if !a.limits.allow("rulew:"+strconv.FormatInt(u.ID, 10), 60, time.Hour) {
		writeErr(w, userErr(429, "修改太频繁，请稍后再试"))
		return
	}
	g := a.store.Get().userGroup(u.ID)
	if len(in.Regions) == 0 {
		in.Regions = domainRegionsIn(a.store.Get(), g)
	}
	regions, err := a.checkRegions(in.Regions, nil, g)
	if err != nil {
		writeErr(w, err)
		return
	}
	if a.hub.portBusy(in.Port, g, regions) {
		writeErr(w, userErr(409, "这个端口在服务器上已被其他程序占用，请换一个"))
		return
	}
	ctx := r.Context()
	enabled := in.Enabled == nil || *in.Enabled
	balance, pp := balanceRandom, ppOff
	if in.Balance != nil {
		balance = *in.Balance
	}
	if in.ProxyProtocol != nil {
		pp = *in.ProxyProtocol
	}
	err = a.writeTx(ctx, func(tx *sql.Tx) error {
		if err := a.ruleQuota(ctx, tx, u); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO rules (user_id, port, target_host, target_port, targets, balance, proxy_protocol, rate_mbps, enabled, remark, regions, grp, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,UTC_TIMESTAMP(),UTC_TIMESTAMP())`,
			u.ID, in.Port, in.TargetHost, in.TargetPort, joinTargets(in.targets), balance, pp, in.RateMbps, enabled, in.Remark, strings.Join(regions, ","), g)
		if isDuplicate(err) {
			return userErr(409, "这个端口已经被别人用了，请换一个")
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

func (a *App) ownedRule(r *http.Request, u *authUser) (*Rule, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return nil, userErr(404, "规则不存在")
	}
	x := a.store.Get().Rules[id]
	if x == nil || (x.UserID != u.ID && !u.Admin) {
		return nil, userErr(404, "规则不存在")
	}
	return x, nil
}

func (a *App) handleRuleUpdate(w http.ResponseWriter, r *http.Request, u *authUser) {
	x, err := a.ownedRule(r, u)
	if err != nil {
		writeErr(w, err)
		return
	}
	var in ruleInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if in.Port == 0 {
		in.Port = x.Port
	}
	if err := a.validateRule(&in); err != nil {
		writeErr(w, err)
		return
	}
	if !a.limits.allow("rulew:"+strconv.FormatInt(u.ID, 10), 60, time.Hour) {
		writeErr(w, userErr(429, "修改太频繁，请稍后再试"))
		return
	}
	old := a.ruleRegions(x)
	regions := old
	g := a.store.Get().groupID(x.Group)
	if in.Regions != nil {
		if regions, err = a.checkRegions(in.Regions, old, g); err != nil {
			writeErr(w, err)
			return
		}
	}
	// Check the port where it is new: everywhere if it changed, else in the
	// regions just added.
	check := regions
	if in.Port == x.Port {
		check = nil
		for _, c := range regions {
			if !hasRegion(old, c) {
				check = append(check, c)
			}
		}
	}
	if len(check) > 0 && a.hub.portBusy(in.Port, g, check) {
		writeErr(w, userErr(409, "这个端口在服务器上已被其他程序占用，请换一个"))
		return
	}
	enabled := x.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	balance, pp := x.Balance, x.ProxyProtocol
	if !validBalance(balance) {
		balance = balanceRandom
	}
	if in.Balance != nil {
		balance = *in.Balance
	}
	if in.ProxyProtocol != nil {
		pp = *in.ProxyProtocol
	}
	ctx := r.Context()
	err = a.writeTx(ctx, func(tx *sql.Tx) error {
		// Saving a rule that waits for its port tries the port again; with
		// the same port still taken it keeps waiting. A new port ends the
		// old group's grace copy of a moved rule: the old entry's clients
		// use the old port.
		keepPrev := ""
		if in.Port != x.Port {
			keepPrev = ", prev_grp=0, prev_until=NULL"
		}
		save := func(wait bool) (sql.Result, error) {
			return tx.ExecContext(ctx, `UPDATE rules SET port=?, target_host=?, target_port=?, targets=?, balance=?, proxy_protocol=?, rate_mbps=?, enabled=?, remark=?, regions=?, port_conflict=?`+keepPrev+`, updated_at=UTC_TIMESTAMP() WHERE id=? AND user_id=?`,
				in.Port, in.TargetHost, in.TargetPort, joinTargets(in.targets), balance, pp, in.RateMbps, enabled, in.Remark, strings.Join(regions, ","), wait, x.ID, x.UserID)
		}
		res, err := save(false)
		if isDuplicate(err) && x.PortConflict && in.Port == x.Port {
			res, err = save(true)
		}
		if isDuplicate(err) {
			return userErr(409, "这个端口已经被别人用了，请换一个")
		}
		if err != nil {
			return errDB
		}
		if n, _ := res.RowsAffected(); n == 0 {
			var one int
			if tx.QueryRowContext(ctx, `SELECT 1 FROM rules WHERE id=?`, x.ID).Scan(&one) != nil {
				return userErr(404, "规则不存在")
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleRuleDelete(w http.ResponseWriter, r *http.Request, u *authUser) {
	x, err := a.ownedRule(r, u)
	if err != nil {
		writeErr(w, err)
		return
	}
	err = a.writeTx(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(r.Context(), `DELETE FROM rules WHERE id=? AND user_id=?`, x.ID, x.UserID)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleRulesBatch changes several of the user's rules at once:
//
//	{"ids": [...], "action": "enable" | "disable" | "delete"}
//	{"ids": [...], "action": "update", "regions": [...], "targets": "...",
//	 "balance": "...", "proxy_protocol": n, "rate_mbps": n}
//
// For "update" only the fields given change, the same for every rule.
// Rules that are not the user's are skipped; done is how many were changed.
func (a *App) handleRulesBatch(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		IDs           []int64  `json:"ids"`
		Action        string   `json:"action"`
		Regions       []string `json:"regions"`
		Targets       *string  `json:"targets"`
		Balance       *string  `json:"balance"`
		ProxyProtocol *int     `json:"proxy_protocol"`
		RateMbps      *int     `json:"rate_mbps"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	switch req.Action {
	case "enable", "disable", "delete", "update":
	default:
		writeErr(w, userErr(400, "不支持的操作"))
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 2000 {
		writeErr(w, userErr(400, "请选择 1–2000 条规则"))
		return
	}
	s := a.store.Get()
	var rules []*Rule
	var ids []any
	seen := map[int64]bool{}
	for _, id := range req.IDs {
		if x := s.Rules[id]; x != nil && !seen[id] && (x.UserID == u.ID || u.Admin) {
			seen[id] = true
			rules = append(rules, x)
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		writeErr(w, userErr(404, "选中的规则不存在"))
		return
	}
	in := "?" + strings.Repeat(",?", len(ids)-1)
	var sets []string
	var args []any
	if req.Action == "update" {
		if req.Targets != nil {
			targets, err := parseTargets(*req.Targets, a.forbiddenTarget)
			if err != nil {
				writeErr(w, err)
				return
			}
			sets = append(sets, "targets=?", "target_host=?", "target_port=?")
			args = append(args, joinTargets(targets), targets[0].Host, targets[0].Port)
		}
		if req.Balance != nil {
			if !validBalance(*req.Balance) {
				writeErr(w, userErr(400, "负载均衡策略不对"))
				return
			}
			sets = append(sets, "balance=?")
			args = append(args, *req.Balance)
		}
		if req.ProxyProtocol != nil {
			if *req.ProxyProtocol < ppOff || *req.ProxyProtocol > ppMaxMode {
				writeErr(w, userErr(400, "Proxy Protocol 设置不对"))
				return
			}
			sets = append(sets, "proxy_protocol=?")
			args = append(args, *req.ProxyProtocol)
		}
		if req.RateMbps != nil {
			if *req.RateMbps < 1 || *req.RateMbps > maxRateMbps {
				writeErr(w, errRate)
				return
			}
			sets = append(sets, "rate_mbps=?")
			args = append(args, *req.RateMbps)
		}
		if req.Regions != nil {
			regions, err := a.checkRegions(req.Regions, nil, s.userGroup(u.ID))
			if err != nil {
				writeErr(w, err)
				return
			}
			// The port must be free on the servers of the regions added.
			var busy []string
			for _, x := range rules {
				var added []string
				for _, c := range regions {
					if !hasRegion(a.ruleRegions(x), c) {
						added = append(added, c)
					}
				}
				if len(added) > 0 && a.hub.portBusy(x.Port, s.groupID(x.Group), added) {
					busy = append(busy, strconv.Itoa(x.Port))
				}
			}
			if len(busy) > 0 {
				writeErr(w, userErr(409, "这些端口在新地区的服务器上已被其他程序占用："+strings.Join(busy, "、")+"。请取消勾选它们再试"))
				return
			}
			sets = append(sets, "regions=?")
			args = append(args, strings.Join(regions, ","))
		}
		if len(sets) == 0 {
			writeErr(w, userErr(400, "没有要修改的内容"))
			return
		}
	}
	var done int64
	ctx := r.Context()
	err := a.writeTx(ctx, func(tx *sql.Tx) error {
		var res sql.Result
		var err error
		switch req.Action {
		case "delete":
			res, err = tx.ExecContext(ctx, `DELETE FROM rules WHERE id IN (`+in+`)`, ids...)
		case "update":
			res, err = tx.ExecContext(ctx, `UPDATE rules SET `+strings.Join(sets, ", ")+`, updated_at=UTC_TIMESTAMP() WHERE id IN (`+in+`)`, append(args, ids...)...)
		default:
			res, err = tx.ExecContext(ctx, `UPDATE rules SET enabled=?, updated_at=UTC_TIMESTAMP() WHERE id IN (`+in+`)`, append([]any{req.Action == "enable"}, ids...)...)
		}
		if err != nil {
			return errDB
		}
		done, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	if req.Action == "update" {
		done = int64(len(ids)) // rows already set that way count too
	}
	writeJSON(w, 200, map[string]any{"ok": true, "done": done})
}

// handleEntries lists the addresses users connect to: the entry domains of
// their group and, for users who would rather connect by IP, the addresses
// of the group's servers in that region that are online now (what the
// domains resolve to).
// canSeeEntries: the entry domains and the servers' IPs are shown only to
// users who can forward right now: administrators, and users with a paid-up
// plan (monthly or bought traffic) that has traffic left. New users, expired
// plans and used-up traffic see neither, on any page.
func (a *App) canSeeEntries(s *Snapshot, u *authUser) bool {
	if u.Admin {
		return true
	}
	usr := u.User
	if x := s.Users[u.ID]; x != nil {
		usr = x
	}
	now := time.Now()
	return s.PlanOf(usr, now) != nil && !a.overQuota(s, usr, now)
}

func (a *App) handleEntries(w http.ResponseWriter, r *http.Request, u *authUser) {
	type entry struct {
		Dual       string   `json:"dual"` // the user's own names (or the group's, until they exist)
		V4         string   `json:"v4,omitempty"`
		V6         string   `json:"v6,omitempty"`
		Region     string   `json:"region"`
		RegionName string   `json:"region_name"`
		IPv4       []string `json:"ipv4"`
		IPv6       []string `json:"ipv6"`
	}
	out := []entry{}
	s := a.store.Get()
	if !a.canSeeEntries(s, u) {
		writeJSON(w, 200, out)
		return
	}
	g := s.userGroup(u.ID)
	usr := u.User
	if x := s.Users[u.ID]; x != nil {
		usr = x
		g = entryGroup(s, usr) // the old group while a moved rule waits for its port
	}
	for _, d := range s.Domains {
		if s.groupID(d.Group) != g {
			continue
		}
		ip4, ip6 := a.hub.liveIPsIn(g, d.Region)
		// The user's own name (a CNAME of this domain), once it exists.
		n := a.userEntry(r.Context(), s, usr, d)
		out = append(out, entry{Dual: n.Dual, V4: n.V4, V6: n.V6, Region: d.Region, RegionName: regionName(d.Region), IPv4: sortedKeys(ip4), IPv6: sortedKeys(ip6)})
	}
	writeJSON(w, 200, out)
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// v6Name: hk.example.com → v6-hk.example.com, the entry with only IPv6.
func v6Name(d string) string { return "v6-" + d }

// v4Name: hk.example.com → v4-hk.example.com, the entry with only IPv4 (for
// clients whose IPv6 path to the servers is poor: phones on mobile data
// prefer IPv6).
func v4Name(d string) string { return "v4-" + d }

// entryNames: the three names of a group's entry domain: dual stack, IPv4
// only, IPv6 only.
type entryNames struct{ Dual, V4, V6 string }

func namesOf(d string) entryNames { return entryNames{d, v4Name(d), v6Name(d)} }

// only: the names the user has for region's domain (V4 and V6 only on
// request).
func (n entryNames) only(u *User, region string) entryNames {
	if !u.entryHas("v4", region) {
		n.V4 = ""
	}
	if !u.entryHas("v6", region) {
		n.V6 = ""
	}
	return n
}
