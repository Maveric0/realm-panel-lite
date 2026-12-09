package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func (a *App) handleAdminPlans(w http.ResponseWriter, r *http.Request, u *authUser) {
	out := []*Plan{}
	for _, p := range a.store.Get().Plans {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Sort < out[j].Sort || (out[i].Sort == out[j].Sort && out[i].ID < out[j].ID)
	})
	writeJSON(w, 200, out)
}

// handleAdminPlanSave: name, port count, monthly price, monthly traffic (0 =
// no limit), speed cap, reset price, order and whether it is on sale.
func (a *App) handleAdminPlanSave(w http.ResponseWriter, r *http.Request, u *authUser) {
	var p Plan
	if err := readJSON(r, &p); err != nil {
		writeErr(w, err)
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Metered {
		p.PriceFen, p.TrafficGB, p.ResetFen = 0, 0, 0 // users pay per TB instead
	}
	if p.TrafficGB == 0 {
		p.ResetFen = 0 // nothing to reset
	}
	if p.Name == "" || len([]rune(p.Name)) > 20 || p.Ports < 0 || p.Ports > 1000 || p.PriceFen < 0 || p.PriceFen > 100000000 || p.TrafficGB < 0 || p.TrafficGB > 1<<20 {
		writeErr(w, userErr(400, "套餐名称、端口数、价格或流量不对"))
		return
	}
	if p.RateCapMbps < 0 || p.RateCapMbps > maxRateMbps {
		writeErr(w, userErr(400, fmt.Sprintf("套餐限速要在 1–%d Mbps 之间，0 表示不限", maxRateMbps)))
		return
	}
	if p.ResetFen < 0 || p.ResetFen > 100000000 {
		writeErr(w, userErr(400, "流量重置价格不对"))
		return
	}
	if p.Metered && p.Active && a.resetFenPerTB(a.store.Get()) <= 0 {
		writeErr(w, userErr(400, "请先在「设置 → 流量价格」填写每 TB 价格，再上架按流量套餐"))
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	err := a.writeTx(ctx, func(tx *sql.Tx) error {
		if p.Metered {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM plans WHERE metered=1 AND id<>?`, id).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return userErr(400, "已经有一个按流量套餐了")
			}
		} else if id != "" {
			// Users who bought traffic would lose their plan.
			var was bool
			if err := tx.QueryRowContext(ctx, `SELECT metered FROM plans WHERE id=?`, id).Scan(&was); err == nil && was {
				return userErr(400, "按流量套餐不能改成包月套餐；不想卖了可以下架")
			}
		}
		if id == "" {
			_, err := tx.ExecContext(ctx, `INSERT INTO plans (name, ports, price_fen, sort, active, traffic_gb, metered, rate_cap_mbps, reset_fen) VALUES (?,?,?,?,?,?,?,?,?)`, p.Name, p.Ports, p.PriceFen, p.Sort, p.Active, p.TrafficGB, p.Metered, p.RateCapMbps, p.ResetFen)
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE plans SET name=?, ports=?, price_fen=?, sort=?, active=?, traffic_gb=?, metered=?, rate_cap_mbps=?, reset_fen=? WHERE id=?`, p.Name, p.Ports, p.PriceFen, p.Sort, p.Active, p.TrafficGB, p.Metered, p.RateCapMbps, p.ResetFen, id)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleAdminUsers(w http.ResponseWriter, r *http.Request, u *authUser) {
	s := a.store.Get()
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	grp, _ := strconv.Atoi(r.URL.Query().Get("group")) // 0: every group
	type row struct {
		ID          int64      `json:"id"`
		Email       string     `json:"email"`
		PlanID      int        `json:"plan_id"`
		PlanName    string     `json:"plan_name"`
		PlanExpires *time.Time `json:"plan_expires"`
		Disabled    bool       `json:"disabled"`
		Rules       int        `json:"rules"`
		CreatedAt   time.Time  `json:"created_at"`
		Used        uint64     `json:"traffic_used"`
		Quota       uint64     `json:"traffic_quota"`
		Ports       int        `json:"ports"`             // rules allowed now; -1 = no limit
		PortsSet    *int       `json:"ports_override"`    // set by an administrator
		RateCap     int        `json:"rate_cap"`          // Mbps for all rules together now; 0 = none
		RateCapSet  *int       `json:"rate_cap_override"` // set by an administrator
		Metered     bool       `json:"metered"`           // on the metered plan now
		Left        int64      `json:"traffic_left"`      // bought traffic left
		Bought      uint64     `json:"traffic_bought"`
		Group       int        `json:"group"`
		GroupName   string     `json:"group_name"`
		EntryName   string     `json:"entry_name,omitempty"` // the user's own entry name
	}
	out := []row{}
	now := time.Now()
	for _, x := range s.Users {
		if q != "" && !strings.Contains(strings.ToLower(x.Email), q) {
			continue
		}
		g := s.groupID(x.Group)
		if grp > 0 && g != grp {
			continue
		}
		t := a.trafficOf(s, x, now)
		rw := row{ID: x.ID, Email: x.Email, PlanID: x.PlanID, PlanExpires: x.PlanExpires, Disabled: x.Disabled, Rules: len(s.UserRules(x.ID)), CreatedAt: x.CreatedAt, Used: t.Used, Quota: t.Quota,
			Metered: t.Metered, Left: t.Left, Bought: t.Bought,
			Ports: portsFor(x, s.PlanOf(x, now)), PortsSet: x.PortsOverride, Group: g, GroupName: s.groupName(g),
			RateCap: s.RateCap(x, now, a.cfg.IsAdmin(x.Email)), RateCapSet: x.RateCapOverride}
		rw.EntryName = userEntryNames(s, x, "").Dual
		if a.cfg.IsAdmin(x.Email) {
			rw.Ports = -1 // no limit
		}
		if p := s.Plans[x.PlanID]; p != nil {
			rw.PlanName = p.Name
		}
		out = append(out, rw)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if len(out) > 500 {
		out = out[:500]
	}
	writeJSON(w, 200, out)
}

func (a *App) handleAdminUserUpdate(w http.ResponseWriter, r *http.Request, u *authUser) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || a.store.Get().Users[id] == nil {
		writeErr(w, userErr(404, "用户不存在"))
		return
	}
	var req struct {
		Disabled     *bool   `json:"disabled"`
		PlanID       *int    `json:"plan_id"`
		PlanExpires  *string `json:"plan_expires"` // RFC3339, "" clears
		NewPassword  string  `json:"new_password"`
		ResetTraffic bool    `json:"reset_traffic"`
		AddTrafficGB int     `json:"add_traffic_gb"` // metered traffic; negative takes some away
		// Ports: the user's port count instead of the plan's; "" goes back
		// to the plan's. Absent: unchanged.
		Ports *string `json:"ports"`
		// RateCap: the user's speed cap in Mbps instead of the plan's ("0"
		// = no cap); "" goes back to the plan's.
		RateCap *string `json:"rate_cap"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	ctx := r.Context()
	err = a.writeTx(ctx, func(tx *sql.Tx) error {
		if req.Disabled != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET disabled=? WHERE id=?`, *req.Disabled, id); err != nil {
				return err
			}
			if *req.Disabled {
				tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, id)
			}
		}
		if req.PlanID != nil {
			var pid any
			if *req.PlanID > 0 {
				p := a.store.Get().Plans[*req.PlanID]
				if p == nil {
					return userErr(400, "套餐不存在")
				}
				if p.Metered {
					return userErr(400, "按流量套餐不用设置，给用户加流量即可")
				}
				pid = *req.PlanID
			}
			var exp any
			if req.PlanExpires != nil && *req.PlanExpires != "" {
				t, err := time.Parse(time.RFC3339, *req.PlanExpires)
				if err != nil {
					return userErr(400, "到期时间格式不对")
				}
				exp = t.UTC()
			}
			if _, err := tx.ExecContext(ctx, `UPDATE users SET plan_id=?, plan_expires=? WHERE id=?`, pid, exp, id); err != nil {
				return err
			}
		}
		if req.NewPassword != "" {
			if err := validPassword(req.NewPassword); err != nil {
				return err
			}
			hash, _ := bcrypt.GenerateFromPassword([]byte(req.NewPassword), 11)
			if _, err := tx.ExecContext(ctx, `UPDATE users SET pass_hash=? WHERE id=?`, string(hash), id); err != nil {
				return err
			}
			tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?`, id)
		}
		if req.ResetTraffic {
			if err := creditReset(ctx, tx, id); err != nil {
				return err
			}
		}
		if req.Ports != nil {
			var v any // NULL: the plan's
			if p := strings.TrimSpace(*req.Ports); p != "" {
				n, err := strconv.Atoi(p)
				if err != nil || n < 0 || n > 1000 {
					return userErr(400, "端口数要在 0–1000 之间，留空表示跟随套餐")
				}
				v = n
			}
			if _, err := tx.ExecContext(ctx, `UPDATE users SET ports_override=? WHERE id=?`, v, id); err != nil {
				return err
			}
		}
		if req.RateCap != nil {
			var v any // NULL: the plan's
			if c := strings.TrimSpace(*req.RateCap); c != "" {
				n, err := strconv.Atoi(c)
				if err != nil || n < 0 || n > maxRateMbps {
					return userErr(400, fmt.Sprintf("限速要在 0–%d Mbps 之间（0 表示不限），留空表示跟随套餐", maxRateMbps))
				}
				v = n
			}
			if _, err := tx.ExecContext(ctx, `UPDATE users SET rate_cap_override=? WHERE id=?`, v, id); err != nil {
				return err
			}
		}
		if req.AddTrafficGB != 0 {
			if req.AddTrafficGB < -maxTrafficTB*1024 || req.AddTrafficGB > maxTrafficTB*1024 {
				return userErr(400, "一次最多加减 100 TB")
			}
			if err := addTraffic(ctx, tx, id, req.AddTrafficGB); err != nil {
				return err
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

func (a *App) handleAdminDomains(w http.ResponseWriter, r *http.Request, u *authUser) {
	type row struct {
		*Domain
		V4         string `json:"v4"`
		V6         string `json:"v6"`
		RegionName string `json:"region_name"`
		GroupName  string `json:"group_name"`
	}
	out := []row{}
	s := a.store.Get()
	for _, d := range s.Domains {
		x := *d
		x.Group = s.groupID(d.Group)
		out = append(out, row{&x, v4Name(d.Name), v6Name(d.Name), regionName(d.Region), s.groupName(x.Group)})
	}
	writeJSON(w, 200, out)
}

var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

func (a *App) handleAdminDomainAdd(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Name   string `json:"name"`
		Region string `json:"region"`
		Group  int    `json:"group"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Region == "" {
		req.Region = a.cfg.DefaultRegion
	}
	if req.Group == 0 {
		req.Group = defaultGroup
	}
	if a.store.Get().Groups[req.Group] == nil {
		writeErr(w, userErr(400, "分组不存在"))
		return
	}
	if !validRegion(req.Region) {
		writeErr(w, userErr(400, "没有这个地区"))
		return
	}
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(req.Name)), ".")
	if len(name) > 240 || !domainRe.MatchString(name) || strings.HasPrefix(name, "v4-") || strings.HasPrefix(name, "v6-") || name == a.cfg.Domain {
		writeErr(w, userErr(400, "域名格式不对"))
		return
	}
	if !a.cfg.NoDNS {
		cctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		err := a.dns.checkDomain(cctx, name)
		cancel()
		if err != nil {
			writeErr(w, userErr(400, "Cloudflare token 管不了这个域名，请先给 token 加上它所在域名的权限"))
			return
		}
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		if err := a.groupHasDomain(r.Context(), tx, req.Group, req.Region, 0); err != nil {
			return err
		}
		_, err := tx.ExecContext(r.Context(), `INSERT INTO domains (name, region, grp, created_at) VALUES (?, ?, ?, UTC_TIMESTAMP())`, name, req.Region, req.Group)
		if isDuplicate(err) {
			return userErr(409, "这个域名已经加过了")
		}
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleAdminDomainRegion: PUT /api/admin/domains/{id} {"region": "jp"}
// and/or {"group": 2}.
func (a *App) handleAdminDomainRegion(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Region string `json:"region"`
		Group  int    `json:"group"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	id, _ := strconv.Atoi(r.PathValue("id"))
	var cur *Domain
	s := a.store.Get()
	for _, d := range s.Domains {
		if d.ID == id {
			cur = d
		}
	}
	if cur == nil {
		writeErr(w, userErr(404, "域名不存在"))
		return
	}
	if req.Region == "" {
		req.Region = cur.Region
	}
	if req.Group == 0 {
		req.Group = s.groupID(cur.Group)
	}
	if !validRegion(req.Region) {
		writeErr(w, userErr(400, "没有这个地区"))
		return
	}
	if s.Groups[req.Group] == nil {
		writeErr(w, userErr(400, "分组不存在"))
		return
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		if req.Group != s.groupID(cur.Group) || req.Region != cur.Region {
			if err := a.groupHasDomain(r.Context(), tx, req.Group, req.Region, id); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(r.Context(), `UPDATE domains SET region=?, grp=? WHERE id=?`, req.Region, req.Group, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			var one int
			if tx.QueryRowContext(r.Context(), `SELECT 1 FROM domains WHERE id=?`, id).Scan(&one) != nil {
				return userErr(404, "域名不存在")
			}
		}
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	a.dns.kick()
	a.hub.kick()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// groupHasDomain: a group has one entry domain per region at most; an
// error when g already has one in region (other than domain id).
func (a *App) groupHasDomain(ctx context.Context, tx *sql.Tx, g int, region string, id int) error {
	var name string
	err := tx.QueryRowContext(ctx, `SELECT name FROM domains WHERE grp=? AND region=? AND id<>? LIMIT 1 FOR UPDATE`, g, region, id).Scan(&name)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	return userErr(409, "「"+a.store.Get().groupName(g)+"」在"+regionName(region)+"已经有入口域名 "+name+" 了，每个分组在每个地区只能有一个。要换域名，请先删掉旧的")
}

func (a *App) handleAdminDomainDelete(w http.ResponseWriter, r *http.Request, u *authUser) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	var name string
	for _, d := range a.store.Get().Domains {
		if d.ID == id {
			name = d.Name
		}
	}
	if name == "" {
		writeErr(w, userErr(404, "域名不存在"))
		return
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(r.Context(), `DELETE FROM domains WHERE id=?`, id)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	if !a.cfg.NoDNS {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			a.dns.removeDomain(ctx, name)
		}()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleAdminSettings(w http.ResponseWriter, r *http.Request, u *authUser) {
	s := a.store.Get().Settings
	writeJSON(w, 200, map[string]any{
		"epay_gateway": s["epay_gateway"], "epay_pid": s["epay_pid"], "epay_types": s["epay_types"],
		"epay_key_set": s["epay_key"] != "", "notify_url": "https://" + a.cfg.Domain + "/pay/notify",
		"traffic_reset_fen_per_tb": a.resetFenPerTB(a.store.Get()),
		"traffic_tiers":            trafficTiers(a.store.Get()),
		"seo_google":               s["seo_google"], "seo_bing": s["seo_bing"], "seo_baidu": s["seo_baidu"],
		"usdt_trx_addr": s["usdt_trx_addr"], "usdt_bsc_addr": s["usdt_bsc_addr"], "usdt_pol_addr": s["usdt_pol_addr"],
		"usdt_markup": s["usdt_markup"], "usdt_rate_fallback": s["usdt_rate_fallback"],
		"usdt":           a.usdtAdminView(r.Context()),
		"new_user_group": newUserGroup(a.store.Get()),
		"tg":             a.tgAdminView(),
	})
}

// handleAdminSettingsSave: the merchant key is write-only and stored
// encrypted; leaving it empty keeps the current key.
func (a *App) handleAdminSettingsSave(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Gateway string `json:"epay_gateway"`
		PID     string `json:"epay_pid"`
		Key     string `json:"epay_key"`
		Types   string `json:"epay_types"`
		// Price of one TB of traffic reset, in fen; 0 keeps the current value.
		ResetFenPerTB int `json:"traffic_reset_fen_per_tb"`
		// Bulk prices for bought traffic; absent keeps them, [] removes them.
		Tiers *[]trafficTier `json:"traffic_tiers"`
		// Search engine site-verification codes (the content of their meta
		// tag); absent leaves the current value, "" removes it.
		SEOGoogle *string `json:"seo_google"`
		SEOBing   *string `json:"seo_bing"`
		SEOBaidu  *string `json:"seo_baidu"`
		// USDT wallets ("" turns the chain off), markup in percent and the
		// rate used when no live rate is available; absent keeps the value.
		USDTTRX      *string `json:"usdt_trx_addr"`
		USDTBSC      *string `json:"usdt_bsc_addr"`
		USDTPOL      *string `json:"usdt_pol_addr"`
		USDTMarkup   *string `json:"usdt_markup"`
		USDTFallback *string `json:"usdt_rate_fallback"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	gw := strings.TrimRight(strings.TrimSpace(req.Gateway), "/")
	gw = strings.TrimSuffix(strings.TrimSuffix(gw, "/submit.php"), "/mapi.php")
	if gw != "" && !strings.HasPrefix(gw, "https://") {
		writeErr(w, userErr(400, "网关地址必须以 https:// 开头"))
		return
	}
	if !regexp.MustCompile(`^[0-9A-Za-z]{0,32}$`).MatchString(strings.TrimSpace(req.PID)) {
		writeErr(w, userErr(400, "商户号格式不对"))
		return
	}
	var types []string
	for _, t := range strings.Split(req.Types, ",") {
		if t = strings.TrimSpace(t); t == "alipay" || t == "wxpay" {
			types = append(types, t)
		}
	}
	vals := map[string]string{"epay_gateway": gw, "epay_pid": strings.TrimSpace(req.PID), "epay_types": strings.Join(types, ",")}
	if req.ResetFenPerTB < 0 || req.ResetFenPerTB > 10000000 {
		writeErr(w, userErr(400, "流量重置价格不对"))
		return
	}
	if req.ResetFenPerTB > 0 {
		vals["traffic_reset_fen_per_tb"] = strconv.Itoa(req.ResetFenPerTB)
	}
	if req.Tiers != nil {
		v, err := encodeTiers(*req.Tiers)
		if err != nil {
			writeErr(w, err)
			return
		}
		vals["traffic_tiers"] = v
	}
	for key, v := range map[string]*string{"seo_google": req.SEOGoogle, "seo_bing": req.SEOBing, "seo_baidu": req.SEOBaidu} {
		if v == nil {
			continue
		}
		code := strings.TrimSpace(*v)
		// People paste the whole tag; keep just the content="..." value.
		if m := regexp.MustCompile(`content="([^"]*)"`).FindStringSubmatch(code); m != nil {
			code = m[1]
		}
		if code != "" && !verifyCodeRe.MatchString(code) {
			writeErr(w, userErr(400, "站点验证码格式不对：只填 content 里的那串字符"))
			return
		}
		vals[key] = code
	}
	if v := req.USDTTRX; v != nil {
		addr := strings.TrimSpace(*v) // base58 is case-sensitive
		if _, ok := tronHex(addr); addr != "" && !ok {
			writeErr(w, userErr(400, "TRC20 收款地址不对：T 开头的 34 位 TRON 地址（校验位不符时多半是抄错了一位）"))
			return
		}
		vals["usdt_trx_addr"] = addr
	}
	for key, v := range map[string]*string{"usdt_bsc_addr": req.USDTBSC, "usdt_pol_addr": req.USDTPOL} {
		if v == nil {
			continue
		}
		addr := strings.ToLower(strings.TrimSpace(*v))
		if addr != "" && !evmAddrRe.MatchString(addr) {
			writeErr(w, userErr(400, "USDT 收款地址格式不对：0x 开头加 40 位十六进制"))
			return
		}
		if addr == "0x0000000000000000000000000000000000000000" {
			writeErr(w, userErr(400, "USDT 收款地址不能是零地址"))
			return
		}
		vals[key] = addr
	}
	if v := req.USDTMarkup; v != nil {
		m := strings.TrimSpace(*v)
		if f, err := strconv.ParseFloat(m, 64); m != "" && (err != nil || f < -10 || f > 30) {
			writeErr(w, userErr(400, "USDT 加价要在 -10% 到 30% 之间"))
			return
		}
		vals["usdt_markup"] = m
	}
	if v := req.USDTFallback; v != nil {
		m := strings.TrimSpace(*v)
		if f, err := strconv.ParseFloat(m, 64); m != "" && (err != nil || f < usdtRateMin || f > usdtRateMax) {
			writeErr(w, userErr(400, "备用汇率要在 4 到 10 元之间"))
			return
		}
		vals["usdt_rate_fallback"] = m
	}
	if k := strings.TrimSpace(req.Key); k != "" {
		sealed, err := a.seal([]byte(k))
		if err != nil {
			writeErr(w, err)
			return
		}
		vals["epay_key"] = sealed
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		for k, v := range vals {
			if _, err := tx.ExecContext(r.Context(), `INSERT INTO settings (k, v) VALUES (?,?) ON DUPLICATE KEY UPDATE v=VALUES(v)`, k, v); err != nil {
				return err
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

func (a *App) handleAdminServers(w http.ResponseWriter, r *http.Request, u *authUser) {
	live := map[string]agentReport{}
	for _, s := range a.hub.online() {
		live[s.ServerID] = s
	}
	type row struct {
		ServerRow
		Online       bool        `json:"online"`
		RxBps        uint64      `json:"rx_bps"`
		TxBps        uint64      `json:"tx_bps"`
		EphemeralPct float64     `json:"ephemeral_pct"`
		Region       string      `json:"region"` // where it forwards for
		RegionName   string      `json:"region_name"`
		RegionSet    bool        `json:"region_set"`        // chosen by an admin
		ConfigRegion string      `json:"config_region"`     // set in the agent's config ("" if none or unknown)
		GFW          *gfwStatus  `json:"gfw,omitempty"`     // blocked from mainland China?
		GFW6         *gfwStatus  `json:"gfw6,omitempty"`    // its IPv6 too
		V4Kept       bool        `json:"v4_kept,omitempty"` // its IPv4 is blocked but still on a name: the last record there
		Removed      *time.Time  `json:"removed,omitempty"` // removed by an admin: it forwards until then, then idles; listed until allowed again
		Group        int         `json:"group"`
		GroupName    string      `json:"group_name"`
		Move         *ServerMove `json:"move,omitempty"` // on its way to another group
		MoveToName   string      `json:"move_to_name,omitempty"`
		DNSOff       bool        `json:"dns_off,omitempty"`    // kept off the entry names (still forwarding)
		Shed         string      `json:"shed,omitempty"`       // off the names for load: "v4", "v6" or "both"
		ShedUntil    *time.Time  `json:"shed_until,omitempty"` // off the names for load until then
		ShedHeld     bool        `json:"shed_held,omitempty"`  // running hot, kept on: the last one serving its place
		CPU          *cpuView    `json:"cpu,omitempty"`        // online only: CPU and steal, now and over 15 minutes
		Problem      string      `json:"problem,omitempty"`    // online only: what is wrong with the server as a whole (agent.go serverProblem)
	}
	shed := a.shed.view()
	snap := a.store.Get()
	withRegion := func(x row, reported string) row {
		x.ConfigRegion = knownRegion(a.hub.configRegionOf(x.ID, reported))
		if l, on := live[x.ID]; on {
			x.GFW, x.GFW6 = l.GFW, l.GFW6
			x.V4Kept = l.v4Blocked() && a.dns.keptBlocked(l.IPv4)
			x.CPU = a.hub.cpu.view(x.ID, time.Now())
			x.Problem = l.Problems[serverProblem]
		}
		x.Region = a.hub.regionOf(x.ID, reported)
		x.RegionName = regionName(x.Region)
		_, x.RegionSet = snap.ServerRegions[x.ID]
		x.Group = snap.serverGroup(x.ID)
		x.GroupName = snap.groupName(x.Group)
		if m := snap.ServerMoves[x.ID]; m != nil {
			x.Move, x.MoveToName = m, snap.groupName(m.To)
		}
		x.DNSOff = snap.ServerDNSOff[x.ID]
		x.Shed, x.ShedHeld = shed.off[x.ID], shed.held[x.ID]
		if u, ok := shed.until[x.ID]; ok {
			x.ShedUntil = &u
		}
		return x
	}
	out := []row{}
	listed := map[string]bool{}
	for id, x := range a.hub.removed.all() { // removed: listed until an admin allows it again
		listed[id] = true
		t := x.deadline
		out = append(out, row{ServerRow: ServerRow{ID: id, Name: x.name, IPv4: x.ipv4, IPv6: x.ipv6}, Removed: &t})
	}
	for _, s := range a.hub.servers() {
		if listed[s.ID] {
			continue
		}
		l, on := live[s.ID]
		listed[s.ID] = true
		if on {
			s.LastSeen = time.Now() // reports arrive every 10 seconds
		}
		out = append(out, withRegion(row{ServerRow: s, Online: on, RxBps: l.RxBps, TxBps: l.TxBps, EphemeralPct: l.EphemeralPct}, l.Region))
	}
	for id, l := range live { // reported but not in the list yet
		if !listed[id] {
			out = append(out, withRegion(row{ServerRow: ServerRow{ID: id, Name: l.Name, IPv4: l.IPv4, IPv6: l.IPv6, LastSeen: time.Now()}, Online: true, RxBps: l.RxBps, TxBps: l.TxBps, EphemeralPct: l.EphemeralPct}, l.Region))
		}
	}
	// By group and region; removed servers last.
	sort.SliceStable(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if xr, yr := x.Removed != nil, y.Removed != nil; xr != yr {
			return yr
		}
		return serverBefore(x.Group, x.Region, x.Name, y.Group, y.Region, y.Name)
	})
	writeJSON(w, 200, out)
}

func (a *App) handleAdminOrders(w http.ResponseWriter, r *http.Request, u *authUser) {
	a.listOrders(w, r, `WHERE 1=1`)
}

// handleAdminServerRegion: PUT /api/admin/servers/{id}/region
// {"region": "jp"} sets it; {"region": ""} goes back to the one in the
// agent's config, else the default region.
func (a *App) handleAdminServerRegion(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Region string `json:"region"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	id := r.PathValue("id")
	if !agentIDRe.MatchString(id) || (req.Region != "" && !validRegion(req.Region)) {
		writeErr(w, userErr(400, "没有这个地区"))
		return
	}
	err := a.writeTx(r.Context(), func(tx *sql.Tx) error {
		if req.Region == "" {
			_, err := tx.ExecContext(r.Context(), `DELETE FROM server_regions WHERE server_id=?`, id)
			return err
		}
		_, err := tx.ExecContext(r.Context(), `INSERT INTO server_regions (server_id, region) VALUES (?,?) ON DUPLICATE KEY UPDATE region=VALUES(region)`, id, req.Region)
		return err
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	a.hub.kick()
	a.dns.kick()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleRegions: GET /api/regions — every region, and those the user's
// rules can use now (they have an entry domain in the user's group).
func (a *App) handleRegions(w http.ResponseWriter, r *http.Request, u *authUser) {
	s := a.store.Get()
	writeJSON(w, 200, map[string]any{"all": regionList, "offered": domainRegionsIn(s, s.userGroup(u.ID))})
}
