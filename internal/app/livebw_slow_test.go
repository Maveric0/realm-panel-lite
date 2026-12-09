package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The agent reads gost's whole service list every second only while the
// panel says someone is looking at per-rule speeds; otherwise every
// liveSlowList, and it keeps sending the last rule speeds in between.
func TestLiveRulesSlowUnlessWatched(t *testing.T) {
	run := func(t *testing.T, watched bool) (lists int32, samples []liveSample) {
		var n atomic.Int32
		gost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			k := n.Add(1)
			// rule 7 carries 1 MB per list read
			fmt.Fprintf(w, `{"data":{"list":[{"name":"r7-tcp","addr":":10007","status":{"stats":{"inputBytes":%d,"outputBytes":%d}}}]}}`, k*1000000, k*1000000)
		}))
		defer gost.Close()
		var mu sync.Mutex
		panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var s liveSample
			json.NewDecoder(r.Body).Decode(&s)
			mu.Lock()
			samples = append(samples, s)
			mu.Unlock()
			if watched {
				w.Header().Set(liveWantHeader, "1")
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer panel.Close()
		cfg := &Config{PanelURL: panel.URL}
		cfg.Gost.API = strings.TrimPrefix(gost.URL, "http://")
		a := &Agent{cfg: cfg, panelTr: newPanelTransport()}
		a.gost = newGost(a)
		a.gost.pass = "x"
		ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
		defer cancel()
		a.liveLoop(ctx)
		mu.Lock()
		defer mu.Unlock()
		return n.Load(), samples
	}
	var wg sync.WaitGroup
	var slowN, fastN int32
	var slowS, fastS []liveSample
	wg.Add(2)
	go func() { defer wg.Done(); slowN, slowS = run(t, false) }()
	go func() { defer wg.Done(); fastN, fastS = run(t, true) }()
	wg.Wait()
	if slowN != 1 {
		t.Errorf("nobody watching: gost asked %d times in 4.5 s, want once", slowN)
	}
	if fastN < 3 {
		t.Errorf("watched: gost asked %d times in 4.5 s, want every second", fastN)
	}
	// Samples go out every second either way (bandwidth and CPU).
	if len(slowS) < 3 || len(fastS) < 3 {
		t.Fatalf("samples: slow %d fast %d", len(slowS), len(fastS))
	}
	// Watched: from the third list on, rule 7 shows ~8 Mbit/s each way
	// (1 MB a second), and the speed is kept between lists.
	last := fastS[len(fastS)-1].Rules[7]
	if last[0] < 6e6 || last[0] > 10e6 {
		t.Errorf("watched: rule 7 speed %v", last)
	}
}

// The monitor stream marks per-rule speeds as wanted (agents then read
// them every second), except for ?rules=0, the admin servers list, which
// shows only each server's bandwidth.
func TestMonitorStreamWantsRules(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  bool
	}{{"", true}, {"?rules=0", false}} {
		a := groupsApp()
		s := a.store.snap
		s.Users[1] = &User{ID: 1, Email: "admin@x.io", Group: 1}
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		req := httptest.NewRequest("GET", "/api/monitor/stream"+tc.query, nil).WithContext(ctx)
		a.handleMonitorStream(httptest.NewRecorder(), req, &authUser{User: s.Users[1], Admin: true})
		cancel()
		got := time.Since(time.Unix(0, a.liveWant.Load())) < liveWantFor
		if got != tc.want {
			t.Errorf("stream%s: rules wanted %v, want %v", tc.query, got, tc.want)
		}
	}
	a := groupsApp()
	a.handleMonitor(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/monitor", nil), &authUser{User: &User{ID: 1, Email: "u@x.io", Group: 1}})
	if time.Since(time.Unix(0, a.liveWant.Load())) >= liveWantFor {
		t.Error("the monitor page's own reading should want rule speeds")
	}
}
