package app

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestTCPing(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	ctx := context.Background()
	if ms := tcping(ctx, addr, time.Second); ms < 0 {
		t.Fatalf("open port: %v", ms)
	}
	ln.Close()
	if ms := tcping(ctx, addr, time.Second); ms != -2 {
		t.Fatalf("closed port: %v, want -2 (refused)", ms)
	}
}

func TestCleanPings(t *testing.T) {
	got := cleanPings([]targetPing{{Target: "a:1", MS: []float64{1.5, -2, -7, 1e9, 3, 4}}})
	want := []float64{1.5, -2, -1, -1}
	if len(got) != 1 || len(got[0].MS) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[0].MS[i] != want[i] {
			t.Fatalf("ms[%d] = %v, want %v", i, got[0].MS[i], want[i])
		}
	}
}
