package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// gost's API is not safe for two requests at once (its service list
// handler writes into the shared config): the agent never sends two, and
// the bandwidth reading and traffic sample share one list.
func TestGostOneRequestAtATime(t *testing.T) {
	var inFlight, most, lists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		if r.Method == "GET" && r.URL.Path == "/config/services" {
			lists.Add(1)
		}
		time.Sleep(5 * time.Millisecond)
		w.Write([]byte(`{"data":{"list":[{"name":"rule-1-tcp","addr":":10001","status":{"stats":{"inputBytes":1,"outputBytes":2}}}]}}`))
	}))
	defer srv.Close()
	cfg := &Config{}
	cfg.Gost.API = strings.TrimPrefix(srv.URL, "http://")
	g := newGost(&Agent{cfg: cfg})
	g.pass = "x"

	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch i % 4 {
			case 0:
				g.call(ctx, "POST", "/config/services", map[string]string{"name": "x"}, nil)
			case 1:
				g.limiters(ctx)
			default:
				if l, err := g.services(ctx); err != nil || len(l) != 1 {
					t.Errorf("services: %v %v", l, err)
				}
			}
		}()
	}
	wg.Wait()
	if most.Load() != 1 {
		t.Fatalf("gost got %d requests at once", most.Load())
	}

	// A fresh list is shared; a change makes the next call ask again.
	lists.Store(0)
	g.dropList()
	for range 5 {
		g.services(ctx)
	}
	if lists.Load() != 1 {
		t.Fatalf("5 calls within %s asked gost %d times", gostListFresh, lists.Load())
	}
	g.call(ctx, "DELETE", "/config/services/x", nil, nil)
	g.services(ctx)
	if lists.Load() != 2 {
		t.Fatalf("after a change the list was not asked again: %d", lists.Load())
	}

	// A caller that gives up while another request runs does not wait.
	g.api <- struct{}{}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := g.call(short, "PUT", "/config/limiters/x", nil, nil); err == nil || time.Since(start) > time.Second {
		t.Fatalf("waited %s, err %v", time.Since(start), err)
	}
	<-g.api
}
