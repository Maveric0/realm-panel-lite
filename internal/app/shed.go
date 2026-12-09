package app

import (
	"context"
	"log"
	"sort"
	"sync"
	"time"
)

// Load shedding: a server running hot comes off the entry names (it keeps
// forwarding; only new lookups stop getting it), so new clients go to the
// other servers of its group and region.
//
// Load is max(inbound, outbound) over the server's bandwidth limit (the
// capacity_mbps its agent reports, set in the agent's config), looked at
// every shedEvery. A server without a limit (0) never sheds. A server that spent more than shedNeed of the
// last shedWindow at shedPct or more wants off the names; once it comes off
// it stays off for shedOffFor, whatever its load, then goes back on and
// starts counting again. The time off is kept in the database (shed_off),
// so a panel restart does not put it back early.
//
// Whether a server comes off is decided again on every look, per group,
// region and address family, from what serves mainland clients now:
// online, not moving to another group, DNS not turned off by an admin, not
// removed, and that address not blocked from mainland China. Only a
// place with shedMinPlace or more such servers sheds at all, and it always
// keeps one on the names: servers already off stay off first, then the
// busiest come off while another one is left. A server that wants off but
// cannot come off (it is the last one) is "held"; its
// shedOffFor starts only when it really comes off. The state is kept per
// server, not per address, so a new address of a shed server does not go
// on the names either.
const (
	shedPct      = 75.0             // of the bandwidth limit
	shedWindow   = time.Hour        // looking back this far
	shedNeed     = 15 * time.Minute // more than this at shedPct or more within shedWindow
	shedOffFor   = 2 * time.Hour    // then off the names this long
	shedMinPlace = 2                // a place sheds only with 2 or more servers on the names
	shedEvery    = 10 * time.Second
)

type shedServer struct {
	pct      float64
	high     []time.Time // looks at shedPct or more within the last shedWindow
	offUntil time.Time   // off the names until then (where its place allows)
}

// highFor: how long the server was at shedPct or more within shedWindow.
func (s *shedServer) highFor() time.Duration { return time.Duration(len(s.high)) * shedEvery }

// off: it came off the names and its shedOffFor is not over.
func (s *shedServer) off(now time.Time) bool { return now.Before(s.offUntil) }

// wants: it is off, or it was hot long enough to come off.
func (s *shedServer) wants(now time.Time) bool { return s.off(now) || s.highFor() > shedNeed }

type shedTracker struct {
	a    *App
	mu   sync.Mutex
	st   map[string]*shedServer // server ID → state
	last string                 // the addresses off the names at the last look
}

func newShedTracker(a *App) *shedTracker {
	return &shedTracker{a: a, st: map[string]*shedServer{}}
}

// loadPct: max(in, out) as a percentage of the bandwidth limit; 0 when not set.
func loadPct(r agentReport) float64 {
	if r.CapacityMbps <= 0 {
		return 0
	}
	bps := r.RxBps
	if r.TxBps > bps {
		bps = r.TxBps
	}
	return float64(bps) * 100 / (float64(r.CapacityMbps) * 1e6)
}

// observe records every online server's load now (one look). offs: the
// times off the names kept in the database (nil: none known).
func (t *shedTracker) observe(reps []agentReport, offs map[string]time.Time, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	seen := map[string]bool{}
	for _, r := range reps {
		seen[r.ServerID] = true
		s := t.st[r.ServerID]
		if s == nil {
			s = &shedServer{}
			t.st[r.ServerID] = s
		}
		if r.CapacityMbps <= 0 {
			// No bandwidth limit: never sheds, even with a time off
			// left in the database from a limit it had before.
			s.pct, s.high, s.offUntil = 0, nil, time.Time{}
			continue
		}
		if until, ok := offs[r.ServerID]; ok && until.After(s.offUntil) {
			s.offUntil = until // a time off kept in the database (the panel restarted)
		}
		if !s.offUntil.IsZero() && !s.off(now) {
			log.Printf("shed: %s has been off the entry names for %s; back on, counting again", r.Name, shedOffFor)
			s.offUntil, s.high = time.Time{}, nil
		}
		s.pct = loadPct(r)
		if s.pct >= shedPct {
			s.high = append(s.high, now)
		}
		cut := 0
		for cut < len(s.high) && now.Sub(s.high[cut]) >= shedWindow {
			cut++
		}
		s.high = s.high[cut:]
	}
	for id := range t.st {
		if !seen[id] {
			delete(t.st, id) // offline: DNS deals with it; the time off stays in the database
		}
	}
}

// forget drops server id's state (an admin removed it).
func (t *shedTracker) forget(id string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.st, id)
}

// hotFor: how long server id was at shedPct or more within shedWindow.
func (t *shedTracker) hotFor(id string) time.Duration {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := t.st[id]; s != nil {
		return s.highFor()
	}
	return 0
}

// shedView: what load shedding does now.
type shedView struct {
	v4, v6 map[string]bool      // addresses kept off the names
	off    map[string]string    // server ID → "v4", "v6" or "both" (off the names)
	until  map[string]time.Time // server ID → back on the names then (off ones that came off already)
	held   map[string]bool      // wants off, kept on: the last one serving its place
	names  map[string]string    // server ID → name
}

// view decides which servers are off the names now (see above).
func (t *shedTracker) view() shedView {
	return t.viewAt(time.Now())
}

func (t *shedTracker) viewAt(now time.Time) shedView {
	v := shedView{v4: map[string]bool{}, v6: map[string]bool{}, off: map[string]string{}, until: map[string]time.Time{}, held: map[string]bool{}, names: map[string]string{}}
	if t == nil {
		return v
	}
	h := t.a.hub
	reps := h.online()
	moving, off, removed, blocked6 := h.movingIPs(), h.dnsOffIPs(), h.removedIPs(), h.blockedV6()
	t.mu.Lock()
	state := map[string]shedServer{}
	for id, s := range t.st {
		state[id] = *s
	}
	t.mu.Unlock()

	type cand struct {
		id, ip    string
		pct       float64
		wants, on bool // on: already off the names (its shedOffFor running)
	}
	fams := [2]map[string][]cand{{}, {}} // IPv4, IPv6: place → servers serving it
	for _, r := range reps {
		pl := h.placeOf(r.ServerID, r.Region)
		s := state[r.ServerID]
		v.names[r.ServerID] = r.Name
		c := cand{id: r.ServerID, pct: s.pct, wants: s.wants(now), on: s.off(now)}
		usable := func(ip string) bool { return ip != "" && !moving[ip] && !off[ip] && !removed[ip] }
		if usable(r.IPv4) && !r.v4Blocked() {
			c.ip = r.IPv4
			fams[0][pl] = append(fams[0][pl], c)
		}
		if usable(r.IPv6) && !blocked6[r.IPv6] {
			c.ip = r.IPv6
			fams[1][pl] = append(fams[1][pl], c)
		}
		if c.on {
			v.until[r.ServerID] = s.offUntil
		}
	}
	for f, byPlace := range fams {
		out, fam := v.v4, "v4"
		if f == 1 {
			out, fam = v.v6, "v6"
		}
		for _, list := range byPlace {
			var want []cand
			for _, c := range list {
				if c.wants {
					want = append(want, c)
				}
			}
			// Off already first (they keep their 2 hours), then the busiest.
			sort.Slice(want, func(i, j int) bool {
				if want[i].on != want[j].on {
					return want[i].on
				}
				if want[i].pct != want[j].pct {
					return want[i].pct > want[j].pct
				}
				return want[i].id < want[j].id
			})
			left := len(list)
			for _, c := range want {
				if len(list) < shedMinPlace || left <= 1 {
					v.held[c.id] = true
					continue
				}
				out[c.ip] = true
				left--
				if had := v.off[c.id]; had != "" && had != fam {
					v.off[c.id] = "both"
				} else {
					v.off[c.id] = fam
				}
			}
		}
	}
	for id := range v.off {
		delete(v.held, id) // off in one family, kept in the other: it is shedding
	}
	for id := range v.until {
		if v.off[id] == "" {
			delete(v.until, id) // its time off runs, but its place needs it on now
		}
	}
	return v
}

// start: servers that came off the names in v but had no time off yet get
// shedOffFor from now, kept in the database so a restart keeps it.
func (t *shedTracker) start(ctx context.Context, v shedView, now time.Time) {
	t.mu.Lock()
	var news []string
	for id := range v.off {
		if s := t.st[id]; s != nil && !s.off(now) {
			s.offUntil = now.Add(shedOffFor)
			news = append(news, id)
			log.Printf("shed: %s was at %.0f%% or more of its bandwidth limit for %s of the last %s; off the entry names until %s",
				v.names[id], shedPct, s.highFor().Round(time.Minute), shedWindow, s.offUntil.In(tgZone).Format("01-02 15:04"))
		}
	}
	until := map[string]time.Time{}
	for _, id := range news {
		until[id] = t.st[id].offUntil
	}
	t.mu.Unlock()
	if t.a.db == nil {
		return
	}
	for id, u := range until {
		// Keep a time off that is still running.
		if _, err := t.a.db.ExecContext(ctx, `INSERT INTO shed_off (server_id, until) VALUES (?, ?)
			ON DUPLICATE KEY UPDATE until = IF(until <= UTC_TIMESTAMP(), VALUES(until), until)`, id, u.UTC()); err != nil {
			log.Printf("shed: save time off for %s: %v", id, err)
		}
	}
}

// loadOffs: the times off the names that still run (nil when unknown).
func (t *shedTracker) loadOffs(ctx context.Context) map[string]time.Time {
	if t.a.db == nil {
		return nil
	}
	t.a.db.ExecContext(ctx, `DELETE FROM shed_off WHERE until < UTC_TIMESTAMP() - INTERVAL 1 DAY`)
	rows, err := t.a.db.QueryContext(ctx, `SELECT server_id, until FROM shed_off WHERE until > UTC_TIMESTAMP()`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	m := map[string]time.Time{}
	for rows.Next() {
		var id string
		var u time.Time
		if rows.Scan(&id, &u) == nil {
			m[id] = u
		}
	}
	return m
}

// run looks every shedEvery and wakes DNS when what is off the names changes
// (a server came off or went back on, or another one left or came back).
func (t *shedTracker) run(ctx context.Context) {
	tick := time.NewTicker(shedEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := time.Now()
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		t.observe(t.a.hub.online(), t.loadOffs(cctx), now)
		v := t.viewAt(now)
		t.start(cctx, v, now)
		cancel()
		key := shedKey(v)
		t.mu.Lock()
		changed := key != t.last
		t.last = key
		t.mu.Unlock()
		if changed {
			if key != "" {
				log.Printf("shed: off the entry names now: %s", key)
			} else {
				log.Printf("shed: no server is off the entry names for load")
			}
			t.a.dns.kick()
		}
	}
}

func shedKey(v shedView) string {
	var ips []string
	for ip := range v.v4 {
		ips = append(ips, ip)
	}
	for ip := range v.v6 {
		ips = append(ips, ip)
	}
	sort.Strings(ips)
	key := ""
	for i, ip := range ips {
		if i > 0 {
			key += " "
		}
		key += ip
	}
	return key
}
