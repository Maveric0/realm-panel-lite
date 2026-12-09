package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Live bandwidth.
//
// The full report goes to the panel every 10 seconds with 5-second averages.
// For the monitor page that is too slow, so the agent also sends a small
// reading every second: the server's network interface and each rule, in
// bits per second over the last second. The panel keeps the latest reading
// per server (it wins over the report's numbers while it is fresh) and
// streams what each viewer may see to the browser with Server-Sent Events.

const (
	liveEvery = time.Second
	liveFresh = 3 * time.Second // a reading older than this falls back to the report
	// Per-rule speeds need gost's whole service list. The agent reads it every
	// liveSlowList (the traffic sample reads it every 5 seconds anyway) and
	// every second only while the panel says someone is looking at them
	// (liveWantHeader), for liveFastFor after each such answer.
	liveSlowList   = 6 * time.Second
	liveFastFor    = 20 * time.Second
	liveWantHeader = "X-Live-Rules"
	liveWantFor    = 15 * time.Second // panel: a viewer this recent still counts

	streamFrame   = time.Second
	streamMaxAge  = 10 * time.Minute // then the browser reconnects (and the session is checked again)
	streamPerUser = 4
	streamMax     = 256
)

// liveSample: one second of bandwidth, agent → panel.
type liveSample struct {
	RxBps uint64              `json:"rx_bps"`
	TxBps uint64              `json:"tx_bps"`
	Rules map[int64][2]uint64 `json:"rules,omitempty"` // rule → in/out bits per second; idle rules left out
	Load  *sysLoad            `json:"load,omitempty"`  // CPU over the last second, memory now
}

type liveBW struct {
	at time.Time
	s  liveSample
}

// ---------------- agent ----------------

// liveLoop sends a reading every second. A 404 (the panel did not accept the
// agent token, see agentAuth) pauses the readings for 5 minutes.
func (a *Agent) liveLoop(ctx context.Context) {
	t := time.NewTicker(liveEvery)
	defer t.Stop()
	client := &http.Client{Transport: a.panelTr, Timeout: 3 * time.Second}
	var (
		prevAt  time.Time
		prevNIC [2]uint64
		prevSvc = map[string][2]uint64{}
		pause   time.Time
		cpu     cpuMeter
		fast    time.Time           // read gost every second until then
		listAt  time.Time           // when the list the rule speeds come from was read
		rules   map[int64][2]uint64 // rule speeds from the last two lists, sent until newer ones
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now()
		iface := defaultIface()
		rx, tx := readCounter(iface, "rx_bytes"), readCounter(iface, "tx_bytes")
		maxAge := liveSlowList
		if now.Before(fast) {
			maxAge = gostListFresh
		}
		gctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		svcs, at, gerr := a.gost.servicesAt(gctx, maxAge)
		cancel()
		secs := now.Sub(prevAt).Seconds()
		ok := !prevAt.IsZero() && secs > 0 && secs < 5
		s := liveSample{Load: cpu.read()}
		if ok && iface != "" {
			s.RxBps = uint64(float64(delta(rx, prevNIC[0])) * 8 / secs)
			s.TxBps = uint64(float64(delta(tx, prevNIC[1])) * 8 / secs)
		}
		prevAt, prevNIC = now, [2]uint64{rx, tx}
		if gerr == nil && !at.Equal(listAt) {
			// a newer list: speeds over the time between the two lists
			lsecs := at.Sub(listAt).Seconds()
			lok := !listAt.IsZero() && lsecs > 0 && lsecs < 15
			listAt = at
			rules = map[int64][2]uint64{}
			seen := map[string]bool{}
			for _, sv := range svcs {
				id, isRule := parseRuleSvc(sv.Name)
				if !isRule || sv.Status == nil || sv.Status.Stats == nil {
					continue
				}
				seen[sv.Name] = true
				cur := [2]uint64{sv.Status.Stats.InputBytes, sv.Status.Stats.OutputBytes}
				prev, had := prevSvc[sv.Name]
				prevSvc[sv.Name] = cur
				if !lok || !had {
					continue
				}
				din, dout := delta(cur[0], prev[0]), delta(cur[1], prev[1])
				if din == 0 && dout == 0 {
					continue
				}
				r := rules[id]
				rules[id] = [2]uint64{r[0] + uint64(float64(din)*8/lsecs), r[1] + uint64(float64(dout)*8/lsecs)}
			}
			for k := range prevSvc {
				if !seen[k] {
					delete(prevSvc, k)
				}
			}
		}
		if !listAt.IsZero() && now.Sub(listAt) > 15*time.Second {
			rules = nil // gost has not answered for a while: no speeds rather than old ones
		}
		s.Rules = rules
		if !ok || now.Before(pause) || a.isRemoved() {
			continue
		}
		req, err := a.request(ctx, "POST", "/api/agent/live", s)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode == http.StatusGone {
			a.removedByPanel(resp.Body)
		}
		if resp.Header.Get(liveWantHeader) == "1" {
			fast = time.Now().Add(liveFastFor)
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			pause = now.Add(5 * time.Minute)
		}
	}
}

// ---------------- panel ----------------

// handleAgentLive: POST /api/agent/live from an agent that has reported.
func (a *App) handleAgentLive(w http.ResponseWriter, r *http.Request) {
	id, ok := a.agentAuth(w, r)
	if !ok || a.refuseRemoved(w, id) {
		return
	}
	var s liveSample
	if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
		writeErr(w, userErr(400, "bad sample"))
		return
	}
	h := a.hub
	h.liveMu.Lock()
	if l := h.live[id]; l != nil {
		l.bw = &liveBW{at: time.Now(), s: s}
		a.probe.spark(id, s.RxBps, s.TxBps)
	}
	h.liveMu.Unlock()
	if time.Since(time.Unix(0, a.liveWant.Load())) < liveWantFor {
		w.Header().Set(liveWantHeader, "1")
	}
	w.WriteHeader(http.StatusNoContent)
}

// streamLimiter: how many streams are open, per user and in all.
type streamLimiter struct {
	mu    sync.Mutex
	users map[int64]int
	all   int
}

func (l *streamLimiter) take(user int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.all >= streamMax || l.users[user] >= streamPerUser {
		return false
	}
	if l.users == nil {
		l.users = map[int64]int{}
	}
	l.users[user]++
	l.all++
	return true
}

func (l *streamLimiter) give(user int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.users[user]--; l.users[user] <= 0 {
		delete(l.users, user)
	}
	l.all--
}

// handleMonitorStream: GET /api/monitor/stream, the monitor's numbers every
// second as Server-Sent Events (without the month totals, which change
// slowly and come from /api/monitor).
func (a *App) handleMonitorStream(w http.ResponseWriter, r *http.Request, u *authUser) {
	if !a.streams.take(u.ID) {
		writeErr(w, userErr(429, "打开的监控页太多了，请关掉一些再试"))
		return
	}
	defer a.streams.give(u.ID)
	rc := http.NewResponseController(w)
	hd := w.Header()
	hd.Set("Content-Type", "text/event-stream; charset=utf-8")
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Accel-Buffering", "no") // nginx-style reverse proxies: pass each frame on at once
	w.WriteHeader(http.StatusOK)
	ctx := r.Context()
	write := func(s string) error {
		rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.WriteString(w, s); err != nil {
			return err
		}
		return rc.Flush()
	}
	if write("retry: 3000\n\n") != nil {
		return
	}
	// ?rules=0: the page shows only each server's bandwidth (the admin
	// servers list), so the agents need not read per-rule speeds every second.
	rules := r.URL.Query().Get("rules") != "0"
	t := time.NewTicker(streamFrame)
	defer t.Stop()
	end := time.After(streamMaxAge)
	for {
		if rules {
			a.wantLiveRules()
		}
		b, err := json.Marshal(a.monitorView(ctx, u, false))
		if err != nil {
			log.Printf("monitor stream: %v", err)
			return
		}
		if write(fmt.Sprintf("data: %s\n\n", b)) != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-end:
			return
		case <-t.C:
		}
	}
}

// userBandwidth: each user's bandwidth now, their rules on every online
// server added up (in and out bits per second). Users with no traffic are
// left out.
func (a *App) userBandwidth() map[int64][2]uint64 {
	out := map[int64][2]uint64{}
	s := a.store.Get()
	if s == nil {
		return out
	}
	for _, rep := range a.hub.online() {
		for id, v := range rep.Rules {
			r := s.Rules[id]
			if r == nil || v[0]+v[1] == 0 {
				continue
			}
			t := out[r.UserID]
			out[r.UserID] = [2]uint64{t[0] + v[0], t[1] + v[1]}
		}
	}
	return out
}

// handleAdminUsersLive: GET /api/admin/users/live, every user's bandwidth
// now, for the users page (which asks every few seconds).
func (a *App) handleAdminUsersLive(w http.ResponseWriter, r *http.Request, u *authUser) {
	a.wantLiveRules()
	users := map[string][2]uint64{}
	var total [2]uint64
	for id, v := range a.userBandwidth() {
		users[strconv.FormatInt(id, 10)] = v
		total[0] += v[0]
		total[1] += v[1]
	}
	writeJSON(w, 200, map[string]any{"at": time.Now().UnixMilli(), "users": users, "total": total})
}

// wantLiveRules: someone is looking at per-rule speeds; agents read them
// every second for a while (see liveWantHeader).
func (a *App) wantLiveRules() { a.liveWant.Store(time.Now().UnixNano()) }
