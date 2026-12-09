package app

import (
	"testing"
	"time"
)

func TestStreamLimiter(t *testing.T) {
	var l streamLimiter
	for i := 0; i < streamPerUser; i++ {
		if !l.take(1) {
			t.Fatalf("stream %d refused", i+1)
		}
	}
	if l.take(1) {
		t.Fatal("more than streamPerUser streams for one user")
	}
	if !l.take(2) {
		t.Fatal("another user refused")
	}
	l.give(1)
	if !l.take(1) {
		t.Fatal("not reusable after give")
	}
	for i := 0; i < streamPerUser; i++ {
		l.give(1)
	}
	l.give(2)
	if l.all != 0 || len(l.users) != 0 {
		t.Fatalf("left over: %d %v", l.all, l.users)
	}
}

// A fresh one-second reading wins over the 10-second report; a stale one
// does not.
func TestLiveOverridesReport(t *testing.T) {
	h := &Hub{live: map[string]*agentLive{}}
	rep := agentReport{ServerID: "a", Name: "a", RxBps: 100, TxBps: 200, Rules: map[int64][2]uint64{7: {1, 2}}}
	h.live["a"] = &agentLive{rep: rep, at: time.Now(), bw: &liveBW{at: time.Now(), s: liveSample{RxBps: 5000, TxBps: 6000, Rules: map[int64][2]uint64{7: {30, 40}}}}}
	got := h.online()
	if len(got) != 1 || got[0].RxBps != 5000 || got[0].TxBps != 6000 || got[0].Rules[7] != [2]uint64{30, 40} {
		t.Fatalf("fresh reading not used: %+v", got)
	}
	h.live["a"].bw.at = time.Now().Add(-liveFresh - time.Second)
	got = h.online()
	if got[0].RxBps != 100 || got[0].Rules[7] != [2]uint64{1, 2} {
		t.Fatalf("stale reading used: %+v", got)
	}
}
