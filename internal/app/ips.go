package app

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// pubIPs: this machine's public addresses.
type pubIPs struct {
	mu     sync.RWMutex
	v4, v6 string
}

func (p *pubIPs) get() (string, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.v4, p.v6
}

// ipCheckEvery: how often the addresses are looked up online, so a changed
// address is noticed within this time.
const ipCheckEvery = 20 * time.Second

// watch keeps the addresses current and calls changed when they change. A
// failed lookup keeps the previous value. PublicIP4/PublicIP6 in the config
// fix an address instead of looking it up; PublicIP6 "none" means the
// machine has no IPv6.
func (p *pubIPs) watch(ctx context.Context, cfg *Config, changed func()) {
	for {
		v4, v6 := cfg.PublicIP4, cfg.PublicIP6
		if v4 == "" {
			v4 = lookupIP(ctx, "4")
		}
		if v6 == "none" {
			v6 = ""
		} else if v6 == "" {
			v6 = lookupIP(ctx, "6")
		}
		p.mu.Lock()
		ch := false
		if v4 != "" && v4 != p.v4 {
			p.v4, ch = v4, true
		}
		if v6 != "" && v6 != p.v6 {
			p.v6, ch = v6, true
		}
		cur4, cur6 := p.v4, p.v6
		p.mu.Unlock()
		if ch {
			log.Printf("public addresses: %s %s", cur4, cur6)
			if changed != nil {
				changed()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(ipCheckEvery):
		}
	}
}

// publicAddr: s as a global unicast address of the given family, or "".
func publicAddr(s string, want4 bool) string {
	ip, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || want4 != ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return ""
	}
	return ip.String()
}

func lookupIP(ctx context.Context, family string) string {
	host := "api-ipv4.ip.sb"
	if family == "6" {
		host = "api-ipv6.ip.sb"
	}
	d := &net.Dialer{Timeout: 8 * time.Second}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		return d.DialContext(ctx, "tcp"+family, addr)
	}}
	cl := &http.Client{Transport: tr, Timeout: 12 * time.Second}
	defer tr.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+host+"/ip", nil)
	req.Header.Set("User-Agent", "curl/8")
	resp, err := cl.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 100))
	return publicAddr(string(b), family == "4")
}
