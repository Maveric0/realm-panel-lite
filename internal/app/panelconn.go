package app

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// The agent's connections to the panel.
//
// Requests to the panel share a few long-lived HTTP/2 connections. When the
// server's address changes (a new IPv6, say), a connection made from the old
// address stops working without being closed, and every request on it times
// out until the connection is closed. So:
//
//   - HTTP/2 pings find a connection that no longer answers and close it.
//   - When the public address changes, every connection is closed at once
//     (requests on them fail and are retried on new ones).
//   - After several failed requests in a row the same happens, at most every
//     panelResetGap, for a change the address watcher has not seen yet.

const (
	panelPingIdle  = 15 * time.Second // no frame for this long: ping
	panelPingWait  = 10 * time.Second // no answer to the ping: close
	panelFailReset = 5                // failed requests in a row before closing everything
	panelResetGap  = 30 * time.Second
)

type panelTransport struct {
	cur    atomic.Pointer[http.Transport]
	conns  *connSet
	fails  atomic.Int32
	mu     sync.Mutex
	lastRe time.Time
}

func newPanelTransport() *panelTransport {
	p := &panelTransport{conns: &connSet{m: map[*trackedConn]bool{}}}
	p.cur.Store(p.newTransport())
	return p
}

func (p *panelTransport) newTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return p.conns.add(c), nil
	}
	t.HTTP2 = &http.HTTP2Config{SendPingTimeout: panelPingIdle, PingTimeout: panelPingWait}
	return t
}

func (p *panelTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := p.cur.Load().RoundTrip(r)
	if err != nil {
		// A request its caller cancelled (shutting down) says nothing about
		// the connection; one that timed out or failed does.
		if !errors.Is(r.Context().Err(), context.Canceled) && p.fails.Add(1) >= panelFailReset {
			p.reset("requests to the panel keep failing", false)
		}
		return nil, err
	}
	p.fails.Store(0)
	return resp, nil
}

// reset closes every connection to the panel; the next requests open new
// ones (from the current address). Unless forced, at most every
// panelResetGap.
func (p *panelTransport) reset(why string, force bool) {
	p.mu.Lock()
	if !force && time.Since(p.lastRe) < panelResetGap {
		p.mu.Unlock()
		return
	}
	p.lastRe = time.Now()
	p.mu.Unlock()
	p.fails.Store(0)
	old := p.cur.Swap(p.newTransport())
	old.CloseIdleConnections()
	if n := p.conns.closeAll(); n > 0 {
		log.Printf("panel connections: closed %d (%s)", n, why)
	}
}

// connSet: the open connections, so reset can close the busy ones too.
type connSet struct {
	mu sync.Mutex
	m  map[*trackedConn]bool
}

type trackedConn struct {
	net.Conn
	set  *connSet
	once sync.Once
}

func (s *connSet) add(c net.Conn) net.Conn {
	t := &trackedConn{Conn: c, set: s}
	s.mu.Lock()
	s.m[t] = true
	s.mu.Unlock()
	return t
}

func (c *trackedConn) Close() error {
	c.once.Do(func() {
		c.set.mu.Lock()
		delete(c.set.m, c)
		c.set.mu.Unlock()
	})
	return c.Conn.Close()
}

func (s *connSet) closeAll() int {
	s.mu.Lock()
	all := make([]*trackedConn, 0, len(s.m))
	for c := range s.m {
		all = append(all, c)
	}
	s.mu.Unlock()
	for _, c := range all {
		c.Close()
	}
	return len(all)
}
