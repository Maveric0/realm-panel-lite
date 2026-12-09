package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The bot's menu for users who bound their Telegram account: traffic left,
// the load of their group's servers, and ordering (plans and metered
// traffic, paid by Alipay, WeChat Pay or USDT). Buttons carry "m:..." data.

const tgMenuHelp = "这是 Realm 转发面板的机器人。\n\n先用密码登录面板，在「账号」页点「绑定 Telegram」。绑定后可以：\n· 在登录页选「用 Telegram 登录」\n· 在这里查剩余流量（/traffic）\n· 看服务器负载（/servers）\n· 下单（/buy）"

type tgButton struct {
	Text string
	Data string // callback data, or
	URL  string // a link
}

// tgShow sends text (HTML) with buttons, or replaces msg with it.
func (a *App) tgShow(ctx context.Context, token string, chat int64, msg *tgMessage, text string, rows [][]tgButton) {
	a.tgPost(ctx, token, chat, msg, 0, text, rows)
}

// tgPost: tgShow, sent as a reply to message replyTo when it is not 0.
// Returns the id of a message it sent (0 when it edited one, or failed).
func (a *App) tgPost(ctx context.Context, token string, chat int64, msg *tgMessage, replyTo int64, text string, rows [][]tgButton) int64 {
	kb := [][]map[string]string{}
	for _, row := range rows {
		r := []map[string]string{}
		for _, b := range row {
			if b.URL != "" {
				r = append(r, map[string]string{"text": b.Text, "url": b.URL})
			} else {
				r = append(r, map[string]string{"text": b.Text, "callback_data": b.Data})
			}
		}
		if len(r) > 0 {
			kb = append(kb, r)
		}
	}
	p := map[string]any{"chat_id": chat, "text": text, "parse_mode": "HTML", "disable_web_page_preview": true,
		"reply_markup": map[string]any{"inline_keyboard": kb}}
	method := "sendMessage"
	if replyTo != 0 {
		p["reply_parameters"] = map[string]any{"message_id": replyTo, "allow_sending_without_reply": true}
	}
	if msg != nil {
		method = "editMessageText"
		p["message_id"] = msg.MessageID
	}
	var sent tgMessage
	var out any
	if msg == nil {
		out = &sent
	}
	if err := a.tg.call(ctx, token, method, p, out); err != nil {
		var te *tgError
		if !errors.As(err, &te) || !strings.Contains(te.Desc, "not modified") {
			log.Printf("telegram: %s: %v", method, err)
		}
		return 0
	}
	return sent.MessageID
}

// tgMenuCommand: "/menu" → "menu"; "" when the text is not a menu command.
func tgMenuCommand(text string) string {
	f := strings.Fields(text)
	if len(f) == 0 || !strings.HasPrefix(f[0], "/") {
		return ""
	}
	cmd, _, _ := strings.Cut(strings.TrimPrefix(f[0], "/"), "@")
	switch cmd {
	case "start":
		if len(f) == 1 {
			return "menu"
		}
	case "menu", "help":
		return "menu"
	case "traffic", "servers", "buy":
		return cmd
	}
	return ""
}

// tgUserOf: the panel account bound to this Telegram account, or why not.
func (a *App) tgUserOf(tgID int64) (*authUser, string) {
	u := a.store.Get().UserByTG(tgID)
	if u == nil {
		a.store.reloadNow() // not in the cache yet?
		u = a.store.Get().UserByTG(tgID)
	}
	if u == nil {
		return nil, tgMenuHelp
	}
	if u.Disabled {
		return nil, "面板账号 " + html.EscapeString(u.Email) + " 已被停用。"
	}
	return &authUser{User: u, Admin: a.cfg.IsAdmin(u.Email)}, ""
}

func tgMenuRows() [][]tgButton {
	return [][]tgButton{{{Text: "📊 剩余流量", Data: "m:traffic"}, {Text: "🖥 服务器负载", Data: "m:servers"}}, {{Text: "🛒 下单", Data: "m:buy"}}}
}

func tgBack(data string) []tgButton {
	return []tgButton{{Text: "« 返回", Data: data}, {Text: "菜单", Data: "m:menu"}}
}

// tgMenu answers a command (msg nil: send) or a button (msg: edit it).
func (a *App) tgMenu(ctx context.Context, token string, chat, tgID int64, msg *tgMessage, cmd string) {
	u, why := a.tgUserOf(tgID)
	if u == nil {
		a.tgShow(ctx, token, chat, msg, html.EscapeString(why), nil)
		return
	}
	var text string
	var rows [][]tgButton
	switch {
	case cmd == "menu":
		text, rows = "账号 "+html.EscapeString(u.Email)+"\n\n要做什么？", tgMenuRows()
	case cmd == "traffic":
		text, rows = a.tgTrafficText(ctx, u), [][]tgButton{{{Text: "🔄 刷新", Data: "m:traffic"}, {Text: "🛒 下单", Data: "m:buy"}}, {{Text: "菜单", Data: "m:menu"}}}
	case cmd == "servers":
		text, rows = a.tgServersText(ctx, u), [][]tgButton{{{Text: "🔄 刷新", Data: "m:servers"}, {Text: "菜单", Data: "m:menu"}}}
	case cmd == "buy" || strings.HasPrefix(cmd, "buy:") || strings.HasPrefix(cmd, "p:") || strings.HasPrefix(cmd, "t:") || strings.HasPrefix(cmd, "y:"):
		text, rows = a.tgBuy(ctx, u, cmd)
	default:
		text, rows = "这个按钮已经失效了。", tgMenuRows()
	}
	a.tgShow(ctx, token, chat, msg, text, rows)
}

// tgMenuCallback: a menu button ("m:...").
func (a *App) tgMenuCallback(ctx context.Context, token string, c *tgCallback) {
	a.tg.call(ctx, token, "answerCallbackQuery", map[string]any{"callback_query_id": c.ID}, nil)
	if c.Message == nil {
		return
	}
	a.tgMenu(ctx, token, c.Message.Chat.ID, c.From.ID, c.Message, strings.TrimPrefix(c.Data, "m:"))
}

// ---------------- groups ----------------

// In a group the bot only shows server load, for the panel account of
// whoever asked; traffic, orders and the menu are for a private chat. Its
// buttons there carry "g:s:<Telegram id of who asked>". Its replies, and the
// commands they answer, are deleted tgGroupTTL later (a refresh starts the
// time again); the panel deletes them (tg_deletes), so a restart does not
// lose them. Deleting someone's command needs the bot to be a group
// administrator; without that only the reply goes.

const tgGroupTTL = 5 * time.Minute

const tgGroupNote = "\n\n<i>5 分钟后自动删除</i>"

// tgDeleteLater: delete message id of chat tgGroupTTL from now.
func (a *App) tgDeleteLater(ctx context.Context, chat, id int64) {
	if id == 0 {
		return
	}
	if _, err := a.db.ExecContext(ctx, `INSERT INTO tg_deletes (chat_id, message_id, due) VALUES (?, ?, UTC_TIMESTAMP() + INTERVAL ? SECOND)
		ON DUPLICATE KEY UPDATE due=VALUES(due)`, chat, id, int(tgGroupTTL/time.Second)); err != nil {
		log.Printf("telegram: delete later: %v", err)
	}
}

// tgSweep deletes the messages that are due. A message Telegram refuses to
// delete (gone already, too old, no right) is dropped; one that failed for
// another reason is tried again, for up to two days.
func (a *App) tgSweep(ctx context.Context, token string) {
	sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := a.db.QueryContext(sctx, `SELECT chat_id, message_id FROM tg_deletes WHERE due <= UTC_TIMESTAMP() ORDER BY due LIMIT 50`)
	if err != nil {
		return
	}
	type due struct{ chat, id int64 }
	var list []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.chat, &d.id) == nil {
			list = append(list, d)
		}
	}
	rows.Close()
	for _, d := range list {
		err := a.tg.call(sctx, token, "deleteMessage", map[string]any{"chat_id": d.chat, "message_id": d.id}, nil)
		var te *tgError
		if err == nil || (errors.As(err, &te) && (te.Code == 400 || te.Code == 403)) {
			a.db.ExecContext(sctx, `DELETE FROM tg_deletes WHERE chat_id=? AND message_id=?`, d.chat, d.id)
		}
	}
	a.db.ExecContext(sctx, `DELETE FROM tg_deletes WHERE due < UTC_TIMESTAMP() - INTERVAL 2 DAY`)
}

// tgGroupCommand: the menu command in a group message, "" when it is none or
// is addressed to another bot ("/servers@other_bot").
func tgGroupCommand(text, bot string) string {
	f := strings.Fields(text)
	if len(f) == 0 {
		return ""
	}
	if _, to, ok := strings.Cut(f[0], "@"); ok && (bot == "" || !strings.EqualFold(to, bot)) {
		return ""
	}
	return tgMenuCommand(f[0])
}

// tgPrivateRow: a button that opens a private chat with the bot.
func (a *App) tgPrivateRow() [][]tgButton {
	name := a.tgBotName()
	if name == "" {
		return nil
	}
	return [][]tgButton{{{Text: "💬 私聊机器人", URL: "https://t.me/" + name}}}
}

func (a *App) tgOnGroupMessage(ctx context.Context, token string, m *tgMessage) {
	cmd := tgGroupCommand(m.Text, a.tgBotName())
	if cmd == "" || !a.limits.allow("tg:"+strconv.FormatInt(m.From.ID, 10), 20, time.Minute) {
		return
	}
	text, rows := "在群里只能看服务器负载（/servers）。查流量、下单请私聊我。"+tgGroupNote, a.tgPrivateRow()
	if cmd == "servers" {
		text, rows = a.tgGroupServers(ctx, m.From.ID)
	}
	a.tgDeleteLater(ctx, m.Chat.ID, m.MessageID)
	a.tgDeleteLater(ctx, m.Chat.ID, a.tgPost(ctx, token, m.Chat.ID, nil, m.MessageID, text, rows))
}

// tgGroupServers: the load of the servers tgID's account can use. Never the
// account's email: the whole group reads it.
func (a *App) tgGroupServers(ctx context.Context, tgID int64) (string, [][]tgButton) {
	u := a.store.Get().UserByTG(tgID)
	if u == nil {
		a.store.reloadNow()
		u = a.store.Get().UserByTG(tgID)
	}
	switch {
	case u == nil:
		return "你的 Telegram 还没有绑定面板账号。请私聊我，按提示绑定后再来。" + tgGroupNote, a.tgPrivateRow()
	case u.Disabled:
		return "你的面板账号已被停用。" + tgGroupNote, nil
	}
	au := &authUser{User: u, Admin: a.cfg.IsAdmin(u.Email)}
	return a.tgServersText(ctx, au) + tgGroupNote, [][]tgButton{{{Text: "🔄 刷新", Data: "g:s:" + strconv.FormatInt(tgID, 10)}}}
}

// tgGroupCallback: a button on a message in a group. Only the one who asked
// can refresh it.
func (a *App) tgGroupCallback(ctx context.Context, token string, c *tgCallback) {
	answer := func(text string) {
		p := map[string]any{"callback_query_id": c.ID}
		if text != "" {
			p["text"] = text
		}
		a.tg.call(ctx, token, "answerCallbackQuery", p, nil)
	}
	owner, ok := strings.CutPrefix(c.Data, "g:s:")
	id, err := strconv.ParseInt(owner, 10, 64)
	if !ok || err != nil {
		answer("在群里只能看服务器负载，其他请私聊我")
		return
	}
	if id != c.From.ID {
		answer("只有发命令的人能刷新。你可以自己发 /servers")
		return
	}
	answer("")
	text, rows := a.tgGroupServers(ctx, id)
	a.tgShow(ctx, token, c.Message.Chat.ID, c.Message, text, rows)
	a.tgDeleteLater(ctx, c.Message.Chat.ID, c.Message.MessageID)
}

// ---------------- traffic ----------------

func fmtBytes(n uint64) string {
	const k = 1024.0
	f := float64(n)
	switch {
	case f >= k*k*k*k:
		return strconv.FormatFloat(f/(k*k*k*k), 'f', 2, 64) + " TB"
	case f >= k*k*k:
		return strconv.FormatFloat(f/(k*k*k), 'f', 1, 64) + " GB"
	case f >= k*k:
		return strconv.FormatFloat(f/(k*k), 'f', 0, 64) + " MB"
	}
	return strconv.FormatUint(n, 10) + " B"
}

func tgDate(t time.Time) string { return t.In(tgZone).Format("2006-01-02 15:04") }

func (a *App) tgTrafficText(ctx context.Context, u *authUser) string {
	s := a.store.Get()
	now := time.Now()
	t := a.trafficOf(s, u.User, now)
	var b strings.Builder
	b.WriteString("📊 <b>剩余流量</b>\n账号 " + html.EscapeString(u.Email) + "\n\n")
	if u.Admin {
		b.WriteString("管理员账号，不限流量。\n本月已用 " + fmtBytes(t.Used))
		return b.String()
	}
	timed := s.TimedPlanOf(u.User, now)
	switch {
	case timed != nil:
		b.WriteString("套餐：" + html.EscapeString(timed.Name))
		if u.PlanExpires != nil {
			b.WriteString("（" + tgDate(*u.PlanExpires) + " 到期）")
		}
		b.WriteString("\n")
		if t.Quota > 0 {
			left := uint64(0)
			if t.Quota > t.Used {
				left = t.Quota - t.Used
			}
			fmt.Fprintf(&b, "本月剩余：<b>%s</b>\n已用 %s / %s，%s 清零\n", fmtBytes(left), fmtBytes(t.Used), fmtBytes(t.Quota), tgDate(t.ResetsAt))
		} else {
			fmt.Fprintf(&b, "每月流量：不限\n本月已用 %s\n", fmtBytes(t.Used))
		}
	case t.Metered:
		b.WriteString("套餐：" + html.EscapeString(s.MeteredPlan().Name) + "\n")
	default:
		b.WriteString("现在没有生效的套餐。\n")
	}
	if t.Bought > 0 {
		left := uint64(0)
		if t.Left > 0 {
			left = uint64(t.Left)
		}
		fmt.Fprintf(&b, "已购流量剩余：<b>%s</b>", fmtBytes(left))
		if lots := a.trafficLots(ctx, u.ID); len(lots) > 0 {
			fmt.Fprintf(&b, "（%s 最早到期 %s）", fmtBytes(lots[0].Left), tgDate(lots[0].ExpiresAt))
		}
		b.WriteString("\n")
		if timed != nil && !t.Metered {
			b.WriteString("包月套餐到期后才开始用已购流量。\n")
		}
	}
	if t.RateCap > 0 {
		fmt.Fprintf(&b, "限速：%d Mbps（所有规则合计）\n", t.RateCap)
	}
	if t.Over {
		b.WriteString("\n⚠️ 流量已用完，规则已暂停。买流量或流量重置后 1 分钟内恢复。")
	}
	return strings.TrimRight(b.String(), "\n")
}

// ---------------- servers ----------------

// bwAverages: each server's average bandwidth (the larger of in and out)
// over the last hours, bits per second.
func (a *App) bwAverages(ctx context.Context, hours int) map[string]uint64 {
	out := map[string]uint64{}
	rows, err := a.db.QueryContext(ctx, `SELECT server_id, CAST(AVG(GREATEST(rx_bps, tx_bps)) AS SIGNED) FROM bw_history
		WHERE ts > UTC_TIMESTAMP() - INTERVAL ? HOUR GROUP BY server_id`, hours)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var v int64
		if rows.Scan(&id, &v) == nil && v > 0 {
			out[id] = uint64(v)
		}
	}
	return out
}

func fmtMbps(bps uint64) string {
	m := float64(bps) / 1e6
	if m < 10 {
		return strconv.FormatFloat(m, 'f', 1, 64) + " Mbps"
	}
	return strconv.FormatFloat(m, 'f', 0, 64) + " Mbps"
}

// serverHealth: 🟢 正常, 🟡 繁忙 (the last hour's average at 80% of the
// server's bandwidth or more, or its CPU at 90% or more) or 🔴 离线.
func serverHealth(s monitorServer, avg1h uint64) string {
	switch {
	case !s.Online:
		return "🔴 离线"
	case s.CapacityMbps > 0 && float64(avg1h) >= 0.8*float64(s.CapacityMbps)*1e6:
		return "🟡 繁忙"
	case s.Load != nil && s.Load.CPUPct >= 90:
		return "🟡 CPU 繁忙"
	}
	return "🟢 正常"
}

// bwHourly: each server's hourly average bandwidth (the larger of in and
// out) over the last hours, oldest first; -1 for an hour with no reports.
func (a *App) bwHourly(ctx context.Context, hours int) map[string][]int64 {
	out := map[string][]int64{}
	rows, err := a.db.QueryContext(ctx, `SELECT server_id, FLOOR(TIMESTAMPDIFF(SECOND, ts, UTC_TIMESTAMP()) / 3600) AS h,
		CAST(AVG(GREATEST(rx_bps, tx_bps)) AS SIGNED) FROM bw_history
		WHERE ts > UTC_TIMESTAMP() - INTERVAL ? HOUR GROUP BY server_id, h`, hours)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var h, v int64
		if rows.Scan(&id, &h, &v) != nil || h < 0 || h >= int64(hours) {
			continue
		}
		if out[id] == nil {
			out[id] = make([]int64, hours)
			for i := range out[id] {
				out[id][i] = -1
			}
		}
		out[id][hours-1-int(h)] = v
	}
	return out
}

// shortMbps: "182M", "1.2G".
func shortMbps(bps uint64) string {
	m := float64(bps) / 1e6
	switch {
	case m >= 1000:
		return strconv.FormatFloat(m/1000, 'f', 1, 64) + "G"
	case m >= 10:
		return strconv.FormatFloat(m, 'f', 0, 64) + "M"
	}
	return strconv.FormatFloat(m, 'f', 1, 64) + "M"
}

// meter: a 10-cell bar of v out of full.
func meter(v, full uint64) string {
	n := 0
	if full > 0 {
		n = int(float64(v)/float64(full)*10 + 0.5)
	}
	if v > 0 && n == 0 {
		n = 1
	}
	n = min(n, 10)
	return strings.Repeat("█", n) + strings.Repeat("░", 10-n)
}

// sparkline: one block per hour, scaled to full; "·" for an hour with no
// reports.
func sparkline(hours []int64, full uint64) string {
	const levels = "▁▂▃▄▅▆▇█"
	lv := []rune(levels)
	var b strings.Builder
	for _, v := range hours {
		if v < 0 {
			b.WriteString("·")
			continue
		}
		i := 0
		if full > 0 {
			i = int(float64(v) / float64(full) * float64(len(lv)))
		}
		b.WriteRune(lv[max(0, min(i, len(lv)-1))])
	}
	return b.String()
}

func (a *App) tgServersText(ctx context.Context, u *authUser) string {
	view := a.monitorView(ctx, u, false)
	h1, h12 := a.bwAverages(ctx, 1), a.bwAverages(ctx, 12)
	trend := a.bwHourly(ctx, 12)
	counts := map[string]int{}
	type row struct {
		s      monitorServer
		health string
	}
	rows := []row{}
	for _, s := range view.Servers {
		h := serverHealth(s, h1[s.sid])
		counts[strings.Fields(h)[1]]++
		rows = append(rows, row{s, h})
	}
	var b strings.Builder
	b.WriteString("🖥 <b>服务器负载</b>")
	if len(rows) == 0 {
		b.WriteString("\n\n你的分组现在没有服务器。")
		return b.String()
	}
	parts := []string{}
	for _, k := range []string{"正常", "繁忙", "离线"} {
		if counts[k] > 0 {
			parts = append(parts, fmt.Sprintf("%d 台%s", counts[k], k))
		}
	}
	if n := len(rows) - counts["正常"] - counts["繁忙"] - counts["离线"]; n > 0 {
		parts = append(parts, fmt.Sprintf("%d 台 CPU 繁忙", n))
	}
	b.WriteString("（" + strings.Join(parts, " · ") + "）\n更新于 " + time.Now().In(tgZone).Format("01-02 15:04") + "\n")
	// Without a known bandwidth, bars are against the busiest number shown.
	top := uint64(0)
	for _, r := range rows {
		top = max(top, r.s.RxBps, r.s.TxBps, h1[r.s.sid], h12[r.s.sid])
	}
	for _, r := range rows {
		s := r.s
		full := top
		if s.CapacityMbps > 0 {
			full = uint64(s.CapacityMbps) * 1e6
		}
		fmt.Fprintf(&b, "\n%s <b>%s</b>", r.health, html.EscapeString(s.Name))
		if s.Region != "" {
			b.WriteString(" · " + html.EscapeString(s.Region))
		}
		if s.CapacityMbps > 0 {
			fmt.Fprintf(&b, " · 带宽 %s", shortMbps(uint64(s.CapacityMbps)*1e6))
		}
		line := func(label string, v uint64, ok bool) string {
			if !ok {
				return label + " ░░░░░░░░░░   —"
			}
			l := fmt.Sprintf("%s %s %5s", label, meter(v, full), shortMbps(v))
			if s.CapacityMbps > 0 {
				l += fmt.Sprintf(" %3.0f%%", float64(v)/float64(full)*100)
			}
			return l
		}
		now := max(s.RxBps, s.TxBps)
		_, has1 := h1[s.sid]
		_, has12 := h12[s.sid]
		b.WriteString("\n<pre>")
		b.WriteString(line("当前  ", now, s.Online) + "\n")
		b.WriteString(line("1小时 ", h1[s.sid], has1) + "\n")
		b.WriteString(line("12小时", h12[s.sid], has12))
		if t := trend[s.sid]; t != nil {
			b.WriteString("\n走势   " + sparkline(t, full))
		}
		b.WriteString("</pre>\n")
		if t := trend[s.sid]; t != nil {
			peak, at := int64(-1), 0
			for i, v := range t {
				if v > peak {
					peak, at = v, i
				}
			}
			if peak > 0 {
				start := time.Now().In(tgZone).Add(-time.Duration(len(t)-at) * time.Hour) // bucket at: hours ago (len-at, len-at-1]
				fmt.Fprintf(&b, "最忙 %s–%s，平均 %s\n", start.Format("15:04"), start.Add(time.Hour).Format("15:04"), shortMbps(uint64(peak)))
			}
		}
	}
	b.WriteString("\n走势：过去 12 小时每小时的平均带宽，左旧右新，满格是服务器带宽，· 是没有数据。带宽按进出两个方向里较大的算。🟡 繁忙：1 小时平均超过带宽的 80% 或 CPU 超过 90%。")
	return b.String()
}

// ---------------- ordering ----------------

var tgPayNames = map[string]string{"alipay": "支付宝", "wxpay": "微信支付", "usdt_trx": "USDT · TRC20", "usdt_bsc": "USDT · BSC", "usdt_pol": "USDT · Polygon"}

var tgTrafficChoices = []int{512, 1024, 3 * 1024, 10 * 1024, 30 * 1024} // GB

func isBandwidthPlan(p *Plan) bool { return !p.Metered && p.TrafficGB <= 0 && p.RateCapMbps > 0 }

// tgPlans: the monthly plans u can buy in a group ("p": 包月, "w": 按带宽),
// with u's own plan even when it is no longer on sale (to renew).
func tgPlans(s *Snapshot, u *authUser, group string) []*Plan {
	out := []*Plan{}
	for _, p := range s.Plans {
		if p.Metered || p.PriceFen <= 0 || (!p.Active && p.ID != u.PlanID) || isBandwidthPlan(p) != (group == "w") {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if group == "w" && out[i].RateCapMbps != out[j].RateCapMbps {
			return out[i].RateCapMbps < out[j].RateCapMbps
		}
		return out[i].Sort < out[j].Sort || (out[i].Sort == out[j].Sort && out[i].ID < out[j].ID)
	})
	return out
}

func planLine(p *Plan) string {
	if isBandwidthPlan(p) {
		return fmt.Sprintf("%s · %d Mbps 不限流量 · %s/月", p.Name, p.RateCapMbps, yuan(p.PriceFen))
	}
	return fmt.Sprintf("%s · %s/月 · %d 端口", p.Name, yuan(p.PriceFen), p.Ports) + func() string {
		if p.TrafficGB > 0 {
			return " · 每月 " + trafficLabel(p.TrafficGB)
		}
		return ""
	}()
}

func yuan(fen int) string { return "¥" + yuanString(fen) }

func tgErrText(err error) string {
	if e, ok := isAPIError(err); ok {
		return "⚠️ " + html.EscapeString(e.Msg)
	}
	return "⚠️ 服务器内部错误，请稍后再试"
}

// tgBuy: the ordering steps.
//
//	buy                 choose 按流量 / 包月 / 按带宽
//	buy:t buy:p buy:w   the amounts or plans
//	t:<gb>              pay method for traffic
//	p:<plan>            months
//	p:<plan>:<months>   pay method for the plan
//	y:t:<gb>:<pay>      place a traffic order
//	y:p:<plan>:<months>:<pay>  place a plan order
func (a *App) tgBuy(ctx context.Context, u *authUser, cmd string) (string, [][]tgButton) {
	s := a.store.Get()
	f := strings.Split(cmd, ":")
	_, types := a.payMethods()
	if len(types) == 0 {
		return "⚠️ 支付还没有配置好，请联系管理员。", [][]tgButton{{{Text: "菜单", Data: "m:menu"}}}
	}
	num := func(i int) int {
		if i >= len(f) {
			return 0
		}
		n, _ := strconv.Atoi(f[i])
		return n
	}
	payRows := func(prefix string) [][]tgButton {
		rows := [][]tgButton{}
		row := []tgButton{}
		for _, t := range types {
			row = append(row, tgButton{Text: tgPayNames[t], Data: prefix + ":" + t})
			if len(row) == 2 {
				rows, row = append(rows, row), []tgButton{}
			}
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
		return rows
	}
	switch {
	case cmd == "buy":
		rows := [][]tgButton{}
		if mp := s.MeteredPlan(); mp != nil && mp.Active && a.resetFenPerTB(s) > 0 && !u.Admin {
			rows = append(rows, []tgButton{{Text: "按流量（没有月费）", Data: "m:buy:t"}})
		}
		if len(tgPlans(s, u, "p")) > 0 {
			rows = append(rows, []tgButton{{Text: "包月（每月固定流量）", Data: "m:buy:p"}})
		}
		if len(tgPlans(s, u, "w")) > 0 {
			rows = append(rows, []tgButton{{Text: "按带宽（不限流量）", Data: "m:buy:w"}})
		}
		rows = append(rows, []tgButton{{Text: "菜单", Data: "m:menu"}})
		return "🛒 <b>下单</b>\n\n选择购买方式：", rows

	case cmd == "buy:t":
		per := a.resetFenPerTB(s)
		var b strings.Builder
		fmt.Fprintf(&b, "🛒 <b>按流量</b>\n\n每 TB %s，最少 0.5 TB", yuan(per))
		for _, t := range trafficTiers(s) {
			if t.FenPerTB < per {
				fmt.Fprintf(&b, "；%d TB 起每 TB %s", t.MinTB, yuan(t.FenPerTB))
			}
		}
		fmt.Fprintf(&b, "。\n买后 %d 天内有效，上传和下载都算流量。\n\n选择数量：", trafficValidDays)
		rows := [][]tgButton{}
		row := []tgButton{}
		for _, gb := range tgTrafficChoices {
			row = append(row, tgButton{Text: tbLabel(gb) + " · " + yuan(a.trafficFen(s, gb)), Data: "m:t:" + strconv.Itoa(gb)})
			if len(row) == 2 {
				rows, row = append(rows, row), []tgButton{}
			}
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
		return b.String() + "\n（要买其他数量请到面板的「购买套餐」页。）", append(rows, tgBack("m:buy"))

	case cmd == "buy:p" || cmd == "buy:w":
		g := f[1]
		title := "包月"
		if g == "w" {
			title = "按带宽（不限流量，所有规则合计限速）"
		}
		rows := [][]tgButton{}
		for _, p := range tgPlans(s, u, g) {
			label := planLine(p)
			if p.ID == u.PlanID {
				label = "★ " + label
			}
			rows = append(rows, []tgButton{{Text: label, Data: "m:p:" + strconv.Itoa(p.ID)}})
		}
		return "🛒 <b>" + title + "</b>\n\n选择套餐（★ 是你现在的套餐）：", append(rows, tgBack("m:buy"))

	case f[0] == "t" && len(f) == 2:
		gb := num(1)
		if _, err := a.trafficCheck(s, u, gb); err != nil {
			return tgErrText(err), [][]tgButton{tgBack("m:buy:t")}
		}
		text := fmt.Sprintf("🛒 <b>按流量 %s</b>\n应付 <b>%s</b>\n\n选择支付方式：", tbLabel(gb), yuan(a.trafficFen(s, gb)))
		return text, append(payRows("m:y:t:"+strconv.Itoa(gb)), tgBack("m:buy:t"))

	case f[0] == "p" && len(f) == 2:
		p := s.Plans[num(1)]
		if p == nil {
			return "这个套餐已经不卖了。", [][]tgButton{tgBack("m:buy")}
		}
		group := "buy:p"
		if isBandwidthPlan(p) {
			group = "buy:w"
		}
		rows := [][]tgButton{}
		row := []tgButton{}
		for _, m := range allowedMonths {
			q, err := a.makeQuote(u, quoteReq{PlanID: p.ID, Months: m})
			if err != nil {
				return tgErrText(err), [][]tgButton{tgBack("m:" + group)}
			}
			row = append(row, tgButton{Text: fmt.Sprintf("%d 个月 · %s", m, yuan(q.AmountFen)), Data: fmt.Sprintf("m:p:%d:%d", p.ID, m)})
			if len(row) == 2 {
				rows, row = append(rows, row), []tgButton{}
			}
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
		return "🛒 <b>" + html.EscapeString(planLine(p)) + "</b>\n\n选择购买时长：", append(rows, tgBack("m:"+group))

	case f[0] == "p" && len(f) == 3:
		q, err := a.makeQuote(u, quoteReq{PlanID: num(1), Months: num(2)})
		if err != nil {
			return tgErrText(err), [][]tgButton{tgBack("m:buy")}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "🛒 <b>%s</b> · %d 个月\n应付 <b>%s</b>\n到期时间：%s", html.EscapeString(q.Plan.Name), q.Months, yuan(q.AmountFen), tgDate(q.Expires))
		switch {
		case q.Change:
			fmt.Fprintf(&b, "\n换套餐：现在套餐剩下的时间按价值折算成 %.1f 天。", q.CreditDays)
		case u.PlanID == q.Plan.ID && u.PlanExpires != nil && u.PlanExpires.After(time.Now()):
			b.WriteString("\n续费：从现在的到期时间往后加。")
		}
		if q.KeepsTraffic {
			b.WriteString("\n已购的按流量流量先存着，包月到期后接着用。")
		}
		b.WriteString("\n\n选择支付方式：")
		return b.String(), append(payRows(fmt.Sprintf("m:y:p:%d:%d", q.Plan.ID, q.Months)), tgBack(fmt.Sprintf("m:p:%d", q.Plan.ID)))

	case f[0] == "y" && len(f) >= 4:
		var co *checkoutResp
		var err error
		var what string
		if f[1] == "t" && len(f) == 4 {
			co, err = a.createTrafficOrder(ctx, u, num(2), f[3])
			what = "按流量 " + tbLabel(num(2))
		} else if f[1] == "p" && len(f) == 5 {
			co, err = a.createPlanOrder(ctx, u, quoteReq{PlanID: num(2), Months: num(3), PayType: f[4]})
			if p := s.Plans[num(2)]; p != nil {
				what = fmt.Sprintf("%s · %d 个月", p.Name, num(3))
			}
		} else {
			return "这个按钮已经失效了。", tgMenuRows()
		}
		if err != nil {
			return tgErrText(err), [][]tgButton{tgBack("m:buy")}
		}
		return tgPayText(co, what)
	}
	return "这个按钮已经失效了。", tgMenuRows()
}

// tgPayText: how to pay an order just placed.
func tgPayText(co *checkoutResp, what string) (string, [][]tgButton) {
	var b strings.Builder
	fmt.Fprintf(&b, "🧾 <b>订单已创建</b>\n订单号：<code>%s</code>\n内容：%s\n金额：<b>%s</b>\n\n", co.OrderID, html.EscapeString(what), yuan(co.AmountFen))
	if u := co.USDT; u != nil {
		fmt.Fprintf(&b, "请在 <b>10 分钟内</b>用 <b>%s</b> 网络转 USDT 到：\n<code>%s</code>\n\n金额必须一分不差：<code>%s</code> USDT\n（按 1 USDT = %s 元换算）\n\n到账后自动生效，会在这里通知你。转错网络或金额不对不能自动到账。",
			html.EscapeString(u.Network), html.EscapeString(u.Address), html.EscapeString(u.Amount), html.EscapeString(u.Rate))
		return b.String(), [][]tgButton{{{Text: "菜单", Data: "m:menu"}}}
	}
	link := co.PayURL
	if link == "" {
		link = co.Cashier
	}
	fmt.Fprintf(&b, "请在 <b>10 分钟内</b>点下面的按钮用%s付款，超时订单自动取消。付款后会在这里通知你。", tgPayNames[co.PayType])
	return b.String(), [][]tgButton{{{Text: "💳 去付款", URL: link}}, {{Text: "菜单", Data: "m:menu"}}}
}

// ---------------- paid notices ----------------

// tgPaidNotice tells the order's user in Telegram that it is paid, when the
// user bound an account and a bot is set. Runs in the background.
func (a *App) tgPaidNotice(id string) {
	if a.tg == nil || a.db == nil {
		return
	}
	token := a.tgToken()
	if token == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var kind, planName string
		var months, gb, fen int
		var tgID int64
		var exp sql.NullTime
		err := a.db.QueryRowContext(ctx, `SELECT o.kind, COALESCE(p.name,''), o.months, o.gb, o.amount_fen, COALESCE(u.tg_id,0), u.plan_expires
			FROM orders o JOIN users u ON u.id=o.user_id LEFT JOIN plans p ON p.id=o.plan_id WHERE o.id=?`, id).Scan(&kind, &planName, &months, &gb, &fen, &tgID, &exp)
		if err != nil || tgID == 0 {
			return
		}
		var what, after string
		switch kind {
		case "traffic":
			what, after = "按流量 "+tbLabel(gb), "流量已经加上，规则 1 分钟内恢复。"
		case "reset":
			what, after = "流量重置", "本月已用流量已清零，规则 1 分钟内恢复。"
		default:
			what = fmt.Sprintf("%s · %d 个月", planName, months)
			after = "套餐已生效。"
			if exp.Valid {
				after = "套餐已生效，" + tgDate(exp.Time) + " 到期。"
			}
		}
		text := fmt.Sprintf("✅ <b>已收到付款</b>\n订单号：<code>%s</code>\n内容：%s\n金额：%s\n\n%s", id, html.EscapeString(what), yuan(fen), after)
		a.tgShow(ctx, token, tgID, nil, text, [][]tgButton{{{Text: "📊 剩余流量", Data: "m:traffic"}, {Text: "菜单", Data: "m:menu"}}})
	}()
}
