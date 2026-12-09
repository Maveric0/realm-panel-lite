package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Bulk import and export, compatible with NyanPass.
//
// Export writes one JSON object per line (NyanPass's "new format"): name,
// listen_port, dest (the targets) and proxy_protocol are NyanPass's keys;
// the rest are ours and other panels ignore them. Import reads those lines,
// a JSON array of the same objects, and NyanPass's old format
// "名称#监听端口#目标地址#目标端口". A listen port of 0 or empty picks a
// free port at random. Lines past the user's free ports fail one by one.

// No line limit: each line takes one of the user's ports, so the plan's port
// count is the limit. The text may be up to maxImportBytes (the reverse
// proxy in front must allow 16 MB request bodies, see README.md).
const maxImportBytes = 15 << 20

type portableRule struct {
	Name          string   `json:"name"`
	ListenPort    int      `json:"listen_port"`
	Dest          []string `json:"dest"`
	ProxyProtocol int      `json:"proxy_protocol"` // 0 off, 1 v1, 2 v2 (TCP)
	// Ours.
	ProxyProtocolUDP bool     `json:"proxy_protocol_udp,omitempty"` // v2 also on UDP
	Balance          string   `json:"balance,omitempty"`            // rand, fifo or hash
	RateMbps         int      `json:"rate_mbps,omitempty"`
	Regions          []string `json:"regions,omitempty"`
	Enabled          *bool    `json:"enabled,omitempty"` // only written when false

	// Read on import only: forms other panels use.
	Targets string `json:"targets,omitempty"` // one "host:port" per line
	LB      string `json:"lb,omitempty"`      // random, failover, roundrobin
	SendPP  *int   `json:"send_pp,omitempty"`
	Paused  bool   `json:"paused,omitempty"`
}

func exportRule(r *Rule) portableRule {
	p := portableRule{Name: r.Remark, ListenPort: r.Port, Balance: r.Balance, RateMbps: r.RateMbps, Regions: r.Regions}
	if p.Name == "" {
		p.Name = strconv.Itoa(r.Port) // other panels want a name
	}
	for _, t := range r.targetList() {
		p.Dest = append(p.Dest, t.String())
	}
	switch r.ProxyProtocol {
	case ppV1:
		p.ProxyProtocol = 1
	case ppV2:
		p.ProxyProtocol = 2
	case ppV2UDP:
		p.ProxyProtocol, p.ProxyProtocolUDP = 2, true
	}
	if !r.Enabled {
		off := false
		p.Enabled = &off
	}
	return p
}

func (a *App) handleRulesExport(w http.ResponseWriter, r *http.Request, u *authUser) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, x := range a.store.Get().UserRules(u.ID) {
		enc.Encode(exportRule(x))
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="rules-`+time.Now().In(hkZone).Format("20060102")+`.jsonl"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}

type importLine struct {
	n   int // line number, from 1
	in  ruleInput
	err error
}

// parseImport turns the pasted text into rule inputs, one per line.
func parseImport(text string) ([]importLine, error) {
	text = strings.TrimPrefix(strings.ReplaceAll(text, "\r", ""), "\ufeff")
	var out []importLine
	add := func(n int, p portableRule) { out = append(out, importLine{n: n, in: p.input()}) }
	if t := strings.TrimSpace(text); strings.HasPrefix(t, "[") {
		var list []portableRule
		if err := json.Unmarshal([]byte(t), &list); err != nil {
			return nil, userErr(400, "JSON 数组格式不对："+jsonErr(err))
		}
		for i, p := range list {
			add(i+1, p)
		}
	} else {
		for i, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "//") {
				continue
			}
			if strings.HasPrefix(line, "{") {
				var p portableRule
				if err := json.Unmarshal([]byte(line), &p); err != nil {
					out = append(out, importLine{n: i + 1, err: userErr(400, "JSON 格式不对："+jsonErr(err))})
					continue
				}
				add(i+1, p)
				continue
			}
			parts := strings.Split(line, "#")
			if len(parts) != 4 {
				out = append(out, importLine{n: i + 1, err: userErr(400, "格式应为 名称#监听端口#目标地址#目标端口，或一行一个 JSON")})
				continue
			}
			p := portableRule{Name: parts[0]}
			if s := strings.TrimSpace(parts[1]); s != "" {
				port, err := strconv.Atoi(s)
				if err != nil {
					out = append(out, importLine{n: i + 1, err: userErr(400, "监听端口要填数字，留空表示随机")})
					continue
				}
				p.ListenPort = port
			}
			host := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(parts[2]), "["), "]")
			p.Dest = []string{net.JoinHostPort(host, strings.TrimSpace(parts[3]))}
			add(i+1, p)
		}
	}
	if len(out) == 0 {
		return nil, userErr(400, "没有可以导入的规则")
	}
	return out, nil
}

func jsonErr(err error) string {
	if s := err.Error(); len(s) < 80 {
		return s
	}
	return "无法解析"
}

func (p portableRule) input() ruleInput {
	in := ruleInput{Port: p.ListenPort, RateMbps: p.RateMbps, Regions: p.Regions, imported: true}
	in.Targets = strings.Join(p.Dest, "\n")
	if len(p.Dest) == 0 {
		in.Targets = p.Targets
	}
	if r := []rune(strings.TrimSpace(p.Name)); len(r) > 32 {
		in.Remark = string(r[:32])
	} else {
		in.Remark = string(r)
	}
	balance := balanceRandom
	switch {
	case validBalance(p.Balance):
		balance = p.Balance
	case p.LB == "failover":
		balance = balanceFIFO
	case p.LB == "iphash" || p.LB == "ip_hash" || p.LB == "hash":
		balance = balanceHash
	}
	in.Balance = &balance
	pp := p.ProxyProtocol
	if p.SendPP != nil {
		pp = *p.SendPP
	}
	switch {
	case pp == 2 && p.ProxyProtocolUDP:
		pp = ppV2UDP
	case pp == 1 || pp == 2:
	default:
		pp = ppOff
	}
	in.ProxyProtocol = &pp
	enabled := !p.Paused && (p.Enabled == nil || *p.Enabled)
	in.Enabled = &enabled
	return in
}

type importResult struct {
	Line  int    `json:"line"`
	Port  int    `json:"port,omitempty"`
	Error string `json:"error,omitempty"`
}

func (a *App) handleRulesImport(w http.ResponseWriter, r *http.Request, u *authUser) {
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if len(req.Text) > maxImportBytes {
		writeErr(w, userErr(400, "内容太长，请分几次导入"))
		return
	}
	if !a.limits.allow("ruleimp:"+strconv.FormatInt(u.ID, 10), 20, time.Hour) {
		writeErr(w, userErr(429, "导入太频繁，请稍后再试"))
		return
	}
	lines, err := parseImport(req.Text)
	if err != nil {
		writeErr(w, err)
		return
	}
	s := a.store.Get()
	g := s.userGroup(u.ID)
	taken := map[int]bool{} // ports in use in the user's group
	for _, x := range s.Rules {
		if s.groupID(x.Group) == g && !x.PortConflict {
			taken[x.Port] = true
		}
	}
	results := make([]importResult, len(lines))
	var regionsOf = make([][]string, len(lines))
	for i := range lines {
		l := &lines[i]
		results[i].Line = l.n
		if l.err != nil {
			continue
		}
		in := &l.in
		regions := in.Regions
		if len(regions) == 0 {
			regions = domainRegionsIn(s, g)
		}
		if regions, err = a.checkRegions(regions, nil, g); err != nil {
			l.err = err
			continue
		}
		regionsOf[i] = regions
		if in.Port == 0 {
			in.Port = a.randomPort(taken, g, regions)
			if in.Port == 0 {
				l.err = userErr(409, "找不到空闲端口")
				continue
			}
		}
		if err := a.validateRule(in); err != nil {
			l.err = err
			continue
		}
		if taken[in.Port] {
			l.err = userErr(409, "端口 "+strconv.Itoa(in.Port)+" 已经被用了")
			continue
		}
		if a.hub.portBusy(in.Port, g, regions) {
			l.err = userErr(409, "端口 "+strconv.Itoa(in.Port)+" 在服务器上已被其他程序占用")
			continue
		}
		taken[in.Port] = true
	}
	created := 0
	ctx := r.Context()
	err = a.writeTx(ctx, func(tx *sql.Tx) error {
		for i := range lines {
			l := &lines[i]
			if l.err != nil {
				continue
			}
			if err := a.ruleQuota(ctx, tx, u); err != nil {
				l.err = err
				continue
			}
			in := l.in
			_, err := tx.ExecContext(ctx, `INSERT INTO rules (user_id, port, target_host, target_port, targets, balance, proxy_protocol, rate_mbps, enabled, remark, regions, grp, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,UTC_TIMESTAMP(),UTC_TIMESTAMP())`,
				u.ID, in.Port, in.TargetHost, in.TargetPort, joinTargets(in.targets), *in.Balance, *in.ProxyProtocol, in.RateMbps, *in.Enabled, in.Remark, strings.Join(regionsOf[i], ","), g)
			if isDuplicate(err) {
				l.err = userErr(409, "端口 "+strconv.Itoa(in.Port)+" 已经被用了")
				continue
			}
			if err != nil {
				return errDB
			}
			created++
		}
		return nil
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	for i, l := range lines {
		if l.err != nil {
			msg := "导入失败"
			if ae, ok := isAPIError(l.err); ok {
				msg = ae.Msg
			}
			results[i].Error = msg
		} else {
			results[i].Port = l.in.Port
		}
	}
	writeJSON(w, 200, map[string]any{"created": created, "results": results})
}

// randomPort: a free port in the user range (in group g), or 0.
func (a *App) randomPort(taken map[int]bool, g int, regions []string) int {
	lo, hi := a.cfg.PortMin, a.cfg.PortMax
	for i := 0; i < 500; i++ {
		p := lo + rand.IntN(hi-lo+1)
		if !taken[p] && !a.cfg.PortReserved(p) && !a.hub.portBusy(p, g, regions) {
			return p
		}
	}
	return 0
}
