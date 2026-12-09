package app

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// A rule forwards to one or more targets. With several, each new connection
// goes to one of them: picked at random ("rand"), or the first one that is
// up, in the order the user wrote them ("fifo"), or by a hash of the
// client's IP ("hash"), so one client always lands on the same target while
// the targets are up. A target that refuses a connection is skipped for a
// while (with "hash", its clients are spread over the others meanwhile).

const maxTargets = 10

// Per-rule speed limit in Mbps: 1 to maxRateMbps, new rules get the maximum.
const maxRateMbps = 5000

var errRate = userErr(400, "限速要在 1–5000 Mbps 之间")

const (
	balanceRandom = "rand"
	balanceFIFO   = "fifo"
	balanceHash   = "hash"
)

// PROXY protocol header sent to the target, so it sees the client's address:
// 0 off, 1 v1 (TCP), 2 v2 (TCP), 3 v2 on TCP and UDP. gost sends the UDP
// header once per session, as a datagram of its own.
const (
	ppOff     = 0
	ppV1      = 1
	ppV2      = 2
	ppV2UDP   = 3
	ppMaxMode = ppV2UDP
)

type Target struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// String: "1.2.3.4:80", "[2001:db8::1]:80" or "example.com:443".
func (t Target) String() string { return net.JoinHostPort(t.Host, strconv.Itoa(t.Port)) }

// targetList: where the rule forwards, in order.
func (r *Rule) targetList() []Target {
	return r.Targets
}

func (r agentRule) targetList() []Target {
	return r.Targets
}

// joinTargets / splitTargets: the database form, one "host:port" per line.
func joinTargets(ts []Target) string {
	lines := make([]string, len(ts))
	for i, t := range ts {
		lines[i] = t.String()
	}
	return strings.Join(lines, "\n")
}

func splitTargets(s string) []Target {
	var out []Target
	for _, line := range strings.Split(s, "\n") {
		host, port, err := net.SplitHostPort(strings.TrimSpace(line))
		if err != nil {
			continue
		}
		if p, err := strconv.Atoi(port); err == nil {
			out = append(out, Target{Host: host, Port: p})
		}
	}
	return out
}

func validBalance(s string) bool { return s == balanceRandom || s == balanceFIFO || s == balanceHash }

// parseTargets reads what the user typed: one target per line, blank lines
// ignored, duplicates dropped. forbidden says why an IP may not be a target.
// Errors name the line ("第 2 行"), or with byItem the target ("第 2 个目标").
func parseTargets(text string, forbidden func(netip.Addr) string, byItem ...bool) ([]Target, error) {
	unit := " 行"
	if len(byItem) > 0 && byItem[0] {
		unit = " 个目标"
	}
	var out []Target
	seen := map[string]bool{}
	n := 0
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		n++
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		where := "第 " + strconv.Itoa(n) + unit
		host, port, err := net.SplitHostPort(line)
		if err != nil {
			return nil, userErr(400, where+"格式不对：要写成 地址:端口，IPv6 写成 [地址]:端口")
		}
		host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if ip, err := netip.ParseAddr(host); err == nil {
			if reason := forbidden(ip); reason != "" {
				return nil, userErr(400, where+"："+reason)
			}
			host = ip.Unmap().String()
		} else if len(host) > 253 || !hostRe.MatchString(host) {
			return nil, userErr(400, where+"：地址要填 IP 或域名")
		}
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return nil, userErr(400, where+"：端口要在 1–65535 之间")
		}
		t := Target{Host: host, Port: p}
		if seen[t.String()] {
			continue
		}
		seen[t.String()] = true
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, userErr(400, "至少填一个目标地址")
	}
	if len(out) > maxTargets {
		return nil, userErr(400, "一条规则最多 "+strconv.Itoa(maxTargets)+" 个目标")
	}
	return out, nil
}
