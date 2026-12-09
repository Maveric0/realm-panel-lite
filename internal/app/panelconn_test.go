package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A request stuck on a connection fails at once when the connections are
// reset (the server's address changed), and the next one gets a new
// connection.
func TestPanelTransportReset(t *testing.T) {
	hang := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hang" {
			select {
			case <-hang:
			case <-r.Context().Done():
			}
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	defer close(hang)

	p := newPanelTransport()
	c := &http.Client{Transport: p, Timeout: 30 * time.Second}
	if resp, err := c.Get(srv.URL + "/ok"); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
	done := make(chan error, 1)
	go func() {
		resp, err := c.Get(srv.URL + "/hang")
		if err == nil {
			resp.Body.Close()
		}
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	p.reset("test", true)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the stuck request should have failed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stuck request is still waiting after the reset")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %s", d)
	}
	if resp, err := c.Get(srv.URL + "/ok"); err != nil {
		t.Fatalf("after the reset: %v", err)
	} else {
		resp.Body.Close()
	}
}

// Failed requests in a row close every connection (once per gap); a
// success starts the count again.
func TestPanelTransportFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer srv.Close()
	p := newPanelTransport()
	slow := &http.Client{Transport: p, Timeout: 50 * time.Millisecond}
	first := p.cur.Load()
	for range panelFailReset - 1 {
		if _, err := slow.Get(srv.URL); err == nil {
			t.Fatal("expected a timeout")
		}
	}
	if p.cur.Load() != first {
		t.Fatal("reset before panelFailReset failures")
	}
	slow.Get(srv.URL)
	second := p.cur.Load()
	if second == first {
		t.Fatalf("no reset after %d failures", panelFailReset)
	}
	for range panelFailReset {
		slow.Get(srv.URL)
	}
	if p.cur.Load() != second {
		t.Fatal("reset again within panelResetGap")
	}
	ok := &http.Client{Transport: p, Timeout: 5 * time.Second}
	if resp, err := ok.Get(srv.URL); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
	if p.fails.Load() != 0 {
		t.Fatalf("a success should clear the count: %d", p.fails.Load())
	}
}
