package app

import (
	"strings"
	"testing"
	"time"
)

func TestSilentTogether(t *testing.T) {
	a := &App{cfg: &Config{}}
	a.hub = newHub(a)
	h := a.hub
	now := time.Now()
	// heard: server → [age of the last report, age of the last one-second
	// reading (0: none)].
	set := func(heard map[string][2]time.Duration) {
		h.live = map[string]*agentLive{}
		for id, ages := range heard {
			l := &agentLive{rep: agentReport{ServerID: id, Name: id}, at: now.Add(-ages[0])}
			if ages[1] > 0 {
				l.bw = &liveBW{at: now.Add(-ages[1])}
			}
			h.live[id] = l
		}
	}
	s := time.Second
	for _, c := range []struct {
		name  string
		heard map[string][2]time.Duration
		want  bool
	}{
		{"reports 7 s apart, readings 1 s apart", map[string][2]time.Duration{"a": {38 * s, 31 * s}, "b": {45 * s, 32 * s}}, true},
		{"reports only, 1 s apart", map[string][2]time.Duration{"a": {40 * s, 0}, "b": {41 * s, 0}}, true},
		{"reports only, 7 s apart", map[string][2]time.Duration{"a": {38 * s, 0}, "b": {45 * s, 0}}, false},
		{"readings 8 s apart", map[string][2]time.Duration{"a": {40 * s, 31 * s}, "b": {45 * s, 39 * s}}, false},
		{"one still sends readings", map[string][2]time.Duration{"a": {40 * s, 31 * s}, "b": {40 * s, 1 * s}}, false},
		{"one still reports", map[string][2]time.Duration{"a": {40 * s, 31 * s}, "b": {3 * s, 0}}, false},
		{"only one server", map[string][2]time.Duration{"a": {40 * s, 31 * s}}, false},
		{"old ones do not count", map[string][2]time.Duration{"a": {40 * s, 31 * s}, "b": {40 * s, 33 * s}, "gone": {time.Hour, time.Hour}}, true},
	} {
		set(c.heard)
		if got, _ := h.silentTogether(); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}

	// blameable: not while every server went silent together; a server
	// silent on its own is blamed.
	set(map[string][2]time.Duration{"a": {40 * s, 31 * s}, "b": {40 * s, 32 * s}})
	if ok, why := a.blameable(); ok || !strings.Contains(why, "2 台服务器同时失联") {
		t.Fatalf("together: %v %q", ok, why)
	}
	set(map[string][2]time.Duration{"a": {40 * s, 31 * s}, "b": {3 * s, 1 * s}})
	if ok, why := a.blameable(); !ok || why != "" {
		t.Fatalf("one silent server should be blamed: %v %q", ok, why)
	}
	set(map[string][2]time.Duration{})
	if ok, _ := a.blameable(); !ok {
		t.Fatal("no servers heard from: nothing holds the panel back")
	}
}
