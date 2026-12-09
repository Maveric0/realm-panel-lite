package app

import (
	"strings"
	"testing"
)

func TestParseProcStat(t *testing.T) {
	idle, steal, total, ok := parseProcStat(strings.NewReader("cpu  100 0 50 800 50 0 0 30 0 0\ncpu0 1 2 3 4\n"))
	if !ok || idle != 850 || steal != 30 || total != 1030 {
		t.Fatalf("idle %d steal %d total %d ok %v", idle, steal, total, ok)
	}
	// older kernels: no steal column
	if _, steal, total, ok := parseProcStat(strings.NewReader("cpu  100 0 50 800 50\n")); !ok || steal != 0 || total != 1000 {
		t.Fatalf("short line: steal %d total %d ok %v", steal, total, ok)
	}
	if _, _, _, ok := parseProcStat(strings.NewReader("intr 1 2 3\n")); ok {
		t.Fatal("no cpu line should fail")
	}
}

func TestParseMemInfo(t *testing.T) {
	used, total, ok := parseMemInfo(strings.NewReader("MemTotal:  4000 kB\nMemFree: 100 kB\nMemAvailable: 3000 kB\n"))
	if !ok || total != 4000*1024 || used != 1000*1024 {
		t.Fatalf("used %d total %d ok %v", used, total, ok)
	}
	if _, _, ok := parseMemInfo(strings.NewReader("MemTotal: 4000 kB\n")); ok {
		t.Fatal("no MemAvailable should fail")
	}
}

func TestClampPct(t *testing.T) {
	for in, want := range map[float64]float64{-1: 0, 12.34: 12.3, 12.36: 12.4, 150: 100} {
		if got := clampPct(in); got != want {
			t.Errorf("clampPct(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestParseBootTime(t *testing.T) {
	in := "cpu  1 2 3 4 5 6 7 8 0 0\ncpu0 1 2 3 4 5 6 7 8 0 0\nintr 123\nctxt 456\nbtime 1700000000\nprocesses 99\n"
	if got := parseBootTime(strings.NewReader(in)); got != 1700000000 {
		t.Fatalf("got %d", got)
	}
	if got := parseBootTime(strings.NewReader("cpu 1 2 3 4\n")); got != 0 {
		t.Fatalf("missing: got %d", got)
	}
}
