package app

import (
	"context"
	"net"
	"sync"
	"time"
)

// GFW check on the agent: is this server's IPv4 blocked from mainland China?
//
// The Great Firewall blocks an IP in both directions, so a blocked server
// cannot connect to mainland addresses either. Every gfwEvery the agent
// opens TCP connections (no DNS) to public DNS servers in the mainland run
// by different companies, and to a few foreign ones as a control. Fewer
// than gfwMinCN of the mainland ones answering while a foreign one does is a
// failed check; gfwStreak failed checks in a row mean blocked, and a check
// with gfwMinCN or more answers clears it. When the foreign ones do not
// answer either, the server's own network is down and the check does not
// count. After a failed check the
// next one runs at once instead of gfwEvery later, so a block is confirmed
// (or ruled out) within seconds.
//
// The mainland list leaves out servers with nodes in Hong Kong (223.5.5.5
// and 1.12.12.12 answer from there in a few milliseconds, blocked or not).
//
// IPv6 is checked the same way, separately (the Great Firewall blocks the
// two addresses of a server independently). Mainland public DNS servers do
// not answer TCP over IPv6 from abroad, so the IPv6 check opens HTTPS
// connections to universities (CERNET2) and the three carriers instead; the
// control is foreign DNS over IPv6.
//
// The panel takes a blocked address off the entry names until it answers
// again (a blocked IPv4 stays when it is a name's last record). Changing a
// blocked IPv4 for a new one is up to an admin.

const (
	gfwEvery   = 30 * time.Second
	gfwStreak  = 2
	gfwTimeout = 3 * time.Second
	gfwMinCN   = 4 // mainland servers that must answer, of len(gfwMainland)
)

var (
	gfwMainland = []string{
		"119.29.29.29:53",    // DNSPod (Tencent)
		"114.114.114.114:53", // 114DNS
		"114.114.115.115:53", // 114DNS
		"180.184.1.1:53",     // ByteDance
		"101.226.4.6:53",     // 360, Shanghai Telecom
		"123.125.81.6:53",    // 360, Beijing Unicom
	}
	gfwControl = []string{"1.1.1.1:53", "8.8.8.8:53", "9.9.9.9:53"}

	gfwMinCN6    = 3 // of len(gfwMainland6): sites renumber now and then
	gfwMainland6 = []string{
		"[2402:f000:1:400::2]:443",               // Tsinghua (TUNA mirrors)
		"[2001:da8:201:1512::a269:83a0]:443",     // Peking University
		"[2001:da8:d800:95::110]:443",            // USTC mirrors
		"[2001:da8:8000:6181:202:120:2:114]:443", // Shanghai Jiao Tong University
		"[240e:c2:1c00:3200::7]:443",             // China Telecom
		"[240e:951:2c10:5404::8e]:443",           // 12306 (China Telecom)
		"[2408:815f:e000:1:8:6:2:3]:443",         // China Unicom
		"[2409:8080:381e:e301::1:14]:443",        // China Mobile
	}
	gfwControl6 = []string{"[2606:4700:4700::1111]:53", "[2001:4860:4860::8888]:53", "[2620:fe::fe]:53"}
)

// gfwStatus goes to the panel with every report.
type gfwStatus struct {
	IP      string `json:"ip"`       // the address the checks ran on
	Blocked bool   `json:"blocked"`  // gfwStreak failed checks in a row on IP
	Streak  int    `json:"streak"`   // failed checks in a row
	CN      int    `json:"cn"`       // mainland servers that answered in the last check
	CNTotal int    `json:"cn_total"` // mainland servers tried
	CNMin   int    `json:"cn_min"`   // fewer answering is a failed check
	At      int64  `json:"at"`       // unix time of the last check that counted
}

type gfwChecker struct {
	mu    sync.Mutex
	st    gfwStatus
	again bool // the last check counted and failed, short of blocked: confirm at once
	dial  func(ctx context.Context, addr string) bool

	mainland, control []string
	minCN             int
}

// newGFWChecker checks IPv4.
func newGFWChecker() *gfwChecker {
	return &gfwChecker{dial: dialer("tcp4"), mainland: gfwMainland, control: gfwControl, minCN: gfwMinCN}
}

// newGFW6Checker checks IPv6.
func newGFW6Checker() *gfwChecker {
	return &gfwChecker{dial: dialer("tcp6"), mainland: gfwMainland6, control: gfwControl6, minCN: gfwMinCN6}
}

func dialer(network string) func(ctx context.Context, addr string) bool {
	return func(ctx context.Context, addr string) bool {
		var d net.Dialer
		c, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return false
		}
		c.Close()
		return true
	}
}

// status: nil before the first check that counted.
func (g *gfwChecker) status() *gfwStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.st.At == 0 {
		return nil
	}
	st := g.st
	return &st
}

// reach: how many of addrs accept a connection, all tried at once.
func (g *gfwChecker) reach(ctx context.Context, addrs []string) int {
	ctx, cancel := context.WithTimeout(ctx, gfwTimeout)
	defer cancel()
	ok := make(chan bool, len(addrs))
	for _, a := range addrs {
		go func() { ok <- g.dial(ctx, a) }()
	}
	n := 0
	for range addrs {
		if <-ok {
			n++
		}
	}
	return n
}

// check runs one round for the server's current address and says whether
// Blocked changed. No address (a server without IPv6): nothing to check.
func (g *gfwChecker) check(ctx context.Context, ip string) bool {
	cn, ctl := 0, 0
	if ip != "" {
		cn = g.reach(ctx, g.mainland)
		ctl = len(g.control)
		if cn < g.minCN {
			ctl = g.reach(ctx, g.control)
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	was := g.st.Blocked
	g.again = false
	if g.st.IP != ip { // a new address starts clean
		g.st = gfwStatus{IP: ip}
	}
	if ip == "" || ctl == 0 {
		return was != g.st.Blocked
	}
	g.st.CN, g.st.CNTotal, g.st.CNMin, g.st.At = cn, len(g.mainland), g.minCN, time.Now().Unix()
	if cn < g.minCN {
		g.st.Streak++
	} else {
		g.st.Streak = 0
	}
	g.st.Blocked = g.st.Streak >= gfwStreak
	g.again = g.st.Streak > 0 && !g.st.Blocked
	return was != g.st.Blocked
}

// recheck: the last check counted and failed, but the address is not
// called blocked yet.
func (g *gfwChecker) recheck() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.again
}

// run checks every gfwEvery, right away when the address changes, and again
// right after a failed check; changed is called when Blocked flips.
func (g *gfwChecker) run(ctx context.Context, ip func() string, changed func()) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var last time.Time
	var lastIP string
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cur := ip()
		if cur == lastIP && time.Since(last) < gfwEvery {
			continue
		}
		last, lastIP = time.Now(), cur
		if g.check(ctx, cur) {
			changed()
		}
		if g.recheck() {
			last = time.Time{} // confirm on the next tick, a second from now
		}
	}
}
