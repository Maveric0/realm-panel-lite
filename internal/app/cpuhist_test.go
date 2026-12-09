package app

import (
	"testing"
	"time"
)

func TestCPUHist(t *testing.T) {
	var h cpuHist
	t0 := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	if h.view("a", t0) != nil {
		t.Fatal("no reports: nil")
	}
	f := func(v float64) *float64 { return &v }
	h.add("a", &sysLoad{CPUPct: 50}, t0) // first reading after the agent starts: no steal
	if v := h.view("a", t0); v == nil || v.CPU != 50 || v.Steal != nil || v.StealAvg != nil {
		t.Fatalf("no steal reading: %+v", v)
	}
	h.add("a", &sysLoad{CPUPct: 40, StealPct: f(10)}, t0.Add(10*time.Second))
	h.add("a", &sysLoad{CPUPct: 30, StealPct: f(30)}, t0.Add(20*time.Second))
	v := h.view("a", t0.Add(20*time.Second))
	if v.CPU != 30 || *v.Steal != 30 || v.CPUAvg != 40 || *v.StealAvg != 20 || *v.StealMax != 30 {
		t.Fatalf("view: %+v", v)
	}
	// older than 15 minutes drops out
	h.add("a", &sysLoad{CPUPct: 10, StealPct: f(0)}, t0.Add(16*time.Minute))
	v = h.view("a", t0.Add(16*time.Minute))
	if v.CPUAvg != 10 || *v.StealAvg != 0 || v.Minutes != 0 {
		t.Fatalf("after window: %+v", v)
	}
	// a server not heard from for 15 minutes is forgotten
	h.add("b", &sysLoad{CPUPct: 1}, t0.Add(40*time.Minute))
	if _, ok := h.m["a"]; ok {
		t.Fatal("a should be gone")
	}
	h.add("b", nil, t0.Add(41*time.Minute)) // no load: ignored
	if len(h.m["b"]) != 1 {
		t.Fatalf("b: %d samples", len(h.m["b"]))
	}
}
