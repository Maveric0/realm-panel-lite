package app

import (
	"sync"
	"time"
)

// CPU and steal of each server over the last cpuWindow, from the agents'
// reports (every 10 seconds), for the admin servers page. Steal that stays
// high means the host withholds CPU time from the server: an oversold host,
// or one that caps its CPU.

const cpuWindow = 15 * time.Minute

type cpuSample struct {
	at    time.Time
	cpu   float64
	steal *float64
}

type cpuHist struct {
	mu sync.Mutex
	m  map[string][]cpuSample
}

// cpuView: what the admin page shows. Steal fields are nil while no report
// in the window carries steal (an agent's first report after it starts has
// none).
type cpuView struct {
	CPU      float64  `json:"cpu_pct"`             // last report
	Steal    *float64 `json:"steal_pct,omitempty"` // last report
	CPUAvg   float64  `json:"cpu_avg"`             // over Minutes
	StealAvg *float64 `json:"steal_avg,omitempty"` // over Minutes
	StealMax *float64 `json:"steal_max,omitempty"` // highest report over Minutes
	Minutes  float64  `json:"minutes"`             // how much history there is (up to cpuWindow)
}

func (h *cpuHist) add(id string, l *sysLoad, now time.Time) {
	if l == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = map[string][]cpuSample{}
	}
	s := append(h.m[id], cpuSample{now, l.CPUPct, l.StealPct})
	i := 0
	for i < len(s) && now.Sub(s[i].at) > cpuWindow {
		i++
	}
	h.m[id] = append(s[:0:0], s[i:]...)
	for k, v := range h.m { // servers gone for a while
		if len(v) == 0 || now.Sub(v[len(v)-1].at) > cpuWindow {
			delete(h.m, k)
		}
	}
}

// forget drops server id's history (an admin removed it).
func (h *cpuHist) forget(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.m, id)
}

func (h *cpuHist) view(id string, now time.Time) *cpuView {
	h.mu.Lock()
	defer h.mu.Unlock()
	var cpu, steal, smax float64
	n, ns := 0, 0
	var first, last *cpuSample
	for i := range h.m[id] {
		x := &h.m[id][i]
		if now.Sub(x.at) > cpuWindow {
			continue
		}
		if first == nil {
			first = x
		}
		last = x
		cpu += x.cpu
		n++
		if x.steal != nil {
			steal += *x.steal
			smax = max(smax, *x.steal)
			ns++
		}
	}
	if n == 0 {
		return nil
	}
	v := &cpuView{CPU: last.cpu, Steal: last.steal, CPUAvg: clampPct(cpu / float64(n)), Minutes: float64(int(last.at.Sub(first.at).Minutes()*10)) / 10}
	if ns > 0 {
		avg := clampPct(steal / float64(ns))
		v.StealAvg, v.StealMax = &avg, &smax
	}
	return v
}
