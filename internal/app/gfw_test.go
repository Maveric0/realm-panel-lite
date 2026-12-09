package app

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGFWCheck(t *testing.T) {
	cn, ctl := true, true
	g := newGFWChecker()
	g.dial = func(ctx context.Context, addr string) bool {
		for _, a := range gfwControl {
			if a == addr {
				return ctl
			}
		}
		return cn
	}
	ctx := context.Background()
	if g.check(ctx, "1.2.3.4") || g.status().Blocked || g.status().CN != len(gfwMainland) {
		t.Fatalf("reachable: %+v", g.status())
	}
	if g.recheck() {
		t.Fatal("recheck after a good check")
	}
	cn = false
	if g.check(ctx, "1.2.3.4") || g.status().Blocked || g.status().Streak != 1 {
		t.Fatalf("one failed check is not blocked yet: %+v", g.status())
	}
	if !g.recheck() {
		t.Fatal("no recheck right after a failed check")
	}
	ctl = false // own network down: does not count, and no rechecking every second
	if g.check(ctx, "1.2.3.4") || g.status().Streak != 1 || g.recheck() {
		t.Fatalf("network down counted: %+v", g.status())
	}
	ctl = true
	if !g.check(ctx, "1.2.3.4") || !g.status().Blocked || g.recheck() {
		t.Fatalf("two failed checks: %+v", g.status())
	}
	if !g.check(ctx, "5.6.7.8") || g.status().Blocked || g.status().Streak != 1 || g.status().IP != "5.6.7.8" {
		t.Fatalf("new address starts clean: %+v", g.status())
	}
	cn = true
	g.check(ctx, "5.6.7.8")
	if g.status().Streak != 0 {
		t.Fatalf("a mainland answer clears the streak: %+v", g.status())
	}
}

// TestGFWCheckPartial: fewer than gfwMinCN mainland answers is a failed
// check, even when some answer.
func TestGFWCheckPartial(t *testing.T) {
	up := 0 // mainland servers that answer
	g := newGFWChecker()
	g.dial = func(ctx context.Context, addr string) bool {
		for _, a := range gfwControl {
			if a == addr {
				return true
			}
		}
		for i, a := range gfwMainland {
			if a == addr {
				return i < up
			}
		}
		return false
	}
	ctx := context.Background()
	up = gfwMinCN
	if g.check(ctx, "1.2.3.4") || g.status().Streak != 0 || g.status().CN != gfwMinCN || g.status().CNMin != gfwMinCN {
		t.Fatalf("%d answers is fine: %+v", gfwMinCN, g.status())
	}
	up = gfwMinCN - 1
	if g.check(ctx, "1.2.3.4") || g.status().Streak != 1 || g.status().CN != gfwMinCN-1 || !g.recheck() {
		t.Fatalf("%d answers is a failed check: %+v", gfwMinCN-1, g.status())
	}
	if !g.check(ctx, "1.2.3.4") || !g.status().Blocked {
		t.Fatalf("two checks under %d: %+v", gfwMinCN, g.status())
	}
	up = gfwMinCN
	if !g.check(ctx, "1.2.3.4") || g.status().Blocked || g.status().Streak != 0 {
		t.Fatalf("%d answers clears it: %+v", gfwMinCN, g.status())
	}
}

// TestGFWRunRechecks: a failed check is confirmed a second later, not after
// gfwEvery, so a block is called within seconds.
func TestGFWRunRechecks(t *testing.T) {
	g := newGFWChecker()
	var mu sync.Mutex
	calls := 0
	g.dial = func(ctx context.Context, addr string) bool {
		for _, a := range gfwControl {
			if a == addr {
				return true
			}
		}
		mu.Lock()
		calls++
		mu.Unlock()
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	blocked := make(chan struct{}, 1)
	start := time.Now()
	go g.run(ctx, func() string { return "1.2.3.4" }, func() {
		if st := g.status(); st != nil && st.Blocked {
			select {
			case blocked <- struct{}{}:
			default:
			}
		}
	})
	select {
	case <-blocked:
		if d := time.Since(start); d > 4*time.Second {
			t.Fatalf("blocked after %s", d)
		}
	case <-ctx.Done():
		t.Fatalf("not blocked within 5s: %+v", g.status())
	}
}

// The IPv6 checker uses its own lists and threshold; no IPv6, no check.
func TestGFW6Check(t *testing.T) {
	ctx := context.Background()
	g := newGFW6Checker()
	up := len(gfwMainland6)
	var dials atomic.Int32
	g.dial = func(ctx context.Context, addr string) bool {
		dials.Add(1)
		for _, a := range gfwControl6 {
			if a == addr {
				return true
			}
		}
		for i, a := range gfwMainland6 {
			if a == addr {
				return i < up
			}
		}
		t.Errorf("IPv6 checker dialed %s", addr)
		return false
	}
	if g.check(ctx, "") || g.status() != nil || dials.Load() != 0 {
		t.Fatalf("no IPv6: %+v, %d dials", g.status(), dials.Load())
	}
	if g.check(ctx, "2001:db8::1") || g.status().Blocked || g.status().CN != len(gfwMainland6) || g.status().CNMin != gfwMinCN6 {
		t.Fatalf("all answer: %+v", g.status())
	}
	up = gfwMinCN6
	if g.check(ctx, "2001:db8::1") || g.status().Streak != 0 {
		t.Fatalf("%d answers is fine: %+v", gfwMinCN6, g.status())
	}
	up = 0
	g.check(ctx, "2001:db8::1")
	if !g.check(ctx, "2001:db8::1") || !g.status().Blocked {
		t.Fatalf("two failed checks: %+v", g.status())
	}
	for _, a := range append(append([]string{}, gfwMainland6...), gfwControl6...) {
		if h, _, err := net.SplitHostPort(a); err != nil || net.ParseIP(h) == nil || net.ParseIP(h).To4() != nil {
			t.Fatalf("not an IPv6 host:port: %s", a)
		}
	}
}
