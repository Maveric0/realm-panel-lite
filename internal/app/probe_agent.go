package app

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Version of this program (panel and agent are one binary). Agents send it
// with their reports and the probe page shows it; install-agent.sh
// --upgrade brings an agent to the panel's own build (dl.go). Change it
// with every release.
const Version = "1.0.0"

// probeStats: what the probe page shows beyond bandwidth, CPU and memory.
// The agent sends it with every report.
type probeStats struct {
	Version   string     `json:"version,omitempty"`
	Gost      string     `json:"gost,omitempty"` // gost's version; "" if unknown
	DiskUsed  uint64     `json:"disk_used"`      // bytes, the root file system
	DiskTotal uint64     `json:"disk_total"`
	LoadAvg   [3]float64 `json:"loadavg"`  // 1, 5 and 15 minutes
	TCP       int        `json:"tcp"`      // TCP sockets in use, IPv4 and IPv6
	UDP       int        `json:"udp"`      // UDP sockets in use
	RxBytes   uint64     `json:"rx_bytes"` // through the default interface since boot
	TxBytes   uint64     `json:"tx_bytes"`
	// Lat: milliseconds to open a TCP connection to each of the panel's
	// latency targets, in their order; -1: no answer. LatKey names the
	// target list the round used, so the panel can tell an old round from
	// one for its current list.
	Lat    []int  `json:"lat,omitempty"`
	LatAt  int64  `json:"lat_at,omitempty"`
	LatKey string `json:"lat_key,omitempty"`
}

// probeStats reads the numbers now. Everything comes from /proc and /sys,
// so it costs next to nothing every 10 seconds.
func (a *Agent) probeStats() *probeStats {
	p := &probeStats{Version: Version, Gost: a.gostVersion()}
	p.DiskUsed, p.DiskTotal = diskUsage("/")
	if f, err := os.Open("/proc/loadavg"); err == nil {
		p.LoadAvg = parseLoadAvg(f)
		f.Close()
	}
	for _, name := range []string{"/proc/net/sockstat", "/proc/net/sockstat6"} {
		if f, err := os.Open(name); err == nil {
			t, u := parseSockstat(f)
			p.TCP += t
			p.UDP += u
			f.Close()
		}
	}
	if iface := defaultIface(); iface != "" {
		p.RxBytes, p.TxBytes = readCounter(iface, "rx_bytes"), readCounter(iface, "tx_bytes")
	}
	p.Lat, p.LatAt, p.LatKey = a.lat.get()
	return p
}

// parseLoadAvg reads /proc/loadavg: "0.42 0.38 0.31 1/123 4567".
func parseLoadAvg(r io.Reader) (out [3]float64) {
	b, _ := io.ReadAll(io.LimitReader(r, 256))
	fs := strings.Fields(string(b))
	for i := 0; i < 3 && i < len(fs); i++ {
		if v, err := strconv.ParseFloat(fs[i], 64); err == nil && v >= 0 {
			out[i] = v
		}
	}
	return out
}

// parseSockstat reads /proc/net/sockstat or sockstat6: the sockets in use
// on the "TCP:" / "TCP6:" and "UDP:" / "UDP6:" lines ("TCP: inuse 27 ...").
func parseSockstat(r io.Reader) (tcp, udp int) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 3 || fs[1] != "inuse" {
			continue
		}
		n, err := strconv.Atoi(fs[2])
		if err != nil || n < 0 {
			continue
		}
		switch fs[0] {
		case "TCP:", "TCP6:":
			tcp += n
		case "UDP:", "UDP6:":
			udp += n
		}
	}
	return tcp, udp
}

// gostVersion asks the gost binary once ("gost -V"); asked again every ten
// minutes while unknown or in case gost was upgraded.
func (a *Agent) gostVersion() string {
	a.gostVerMu.Lock()
	defer a.gostVerMu.Unlock()
	if time.Since(a.gostVerAt) < 10*time.Minute {
		return a.gostVer
	}
	a.gostVerAt = time.Now()
	path, err := exec.LookPath("gost")
	if err != nil {
		return a.gostVer
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "-V").CombinedOutput()
	if err != nil {
		return a.gostVer
	}
	if v := parseGostVersion(string(out)); v != "" {
		a.gostVer = v
	}
	return a.gostVer
}

// parseGostVersion: "gost 3.3.3 (go1.23.4 linux/amd64)" → "3.3.3".
func parseGostVersion(s string) string {
	fs := strings.Fields(s)
	for i, f := range fs {
		if strings.EqualFold(f, "gost") && i+1 < len(fs) {
			v := strings.TrimPrefix(fs[i+1], "v")
			if len(v) > 0 && len(v) <= 24 && v[0] >= '0' && v[0] <= '9' {
				return v
			}
		}
	}
	return ""
}

// ---------------- latency to mainland China ----------------

// The agent measures how long a TCP connection to each target takes: the
// name is looked up first and not counted, IPv4 only. The targets come from
// the panel with the rules (none while the probe page is off), so the panel
// can change the list at any time. One round a minute, one target after the
// other: nine connections a minute, a connectivity check and nothing more.
const (
	latEvery   = time.Minute
	latTimeout = 3 * time.Second
	latMax     = 16 // targets per round at most
)

type latProber struct {
	mu  sync.Mutex
	key string
	lat []int
	at  int64
}

func (p *latProber) get() ([]int, int64, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.key == "" {
		return nil, 0, ""
	}
	return append([]int(nil), p.lat...), p.at, p.key
}

func (p *latProber) set(key string, lat []int) {
	p.mu.Lock()
	p.key, p.lat, p.at = key, lat, time.Now().Unix()
	p.mu.Unlock()
}

// latKey names a target list.
func latKey(targets []string) string {
	if len(targets) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(targets, ",")))
	return hex.EncodeToString(sum[:4])
}

// run measures every latEvery, and at once when the target list changes.
func (p *latProber) run(ctx context.Context, targets func() []string) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	var last time.Time
	lastKey := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		ts := targets()
		if len(ts) > latMax {
			ts = ts[:latMax]
		}
		k := latKey(ts)
		if k == "" {
			if lastKey != "" {
				p.set("", nil)
				lastKey = ""
			}
			continue
		}
		if k == lastKey && time.Since(last) < latEvery {
			continue
		}
		last, lastKey = time.Now(), k
		out := make([]int, len(ts))
		for i, target := range ts {
			out[i] = latOne(ctx, target)
		}
		p.set(k, out)
	}
}

// latOne: milliseconds to connect to target ("host:port") over IPv4; -1 if
// the name does not resolve or the connection is not open within latTimeout.
func latOne(ctx context.Context, target string) int {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return -1
	}
	lctx, cancel := context.WithTimeout(ctx, latTimeout)
	ips, err := net.DefaultResolver.LookupIP(lctx, "ip4", host)
	cancel()
	if err != nil || len(ips) == 0 {
		return -1
	}
	d := net.Dialer{Timeout: latTimeout}
	start := time.Now()
	c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(ips[0].String(), port))
	if err != nil {
		return -1
	}
	took := time.Since(start)
	c.Close()
	return max(int((took+time.Millisecond/2)/time.Millisecond), 1)
}
