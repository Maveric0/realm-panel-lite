package app

import (
	"bytes"
	"context"
	"os"
	"slices"
	"sync"
	"testing"
	"time"
)

// TestWriteTrafficConcurrentMySQL: two agents serving the same rules report
// them at the same moment, in opposite orders (agents send a map's order).
// Unsorted, the two transactions deadlock; writeTraffic must not fail and
// must count every byte. Needs REALM_TEST_MYSQL / REALM_TEST_DB.
func TestWriteTrafficConcurrentMySQL(t *testing.T) {
	addr, dbName := os.Getenv("REALM_TEST_MYSQL"), os.Getenv("REALM_TEST_DB")
	if addr == "" || dbName == "" {
		t.Skip("REALM_TEST_MYSQL / REALM_TEST_DB not set")
	}
	cfg := &Config{StateDir: t.TempDir(), Domain: "panel.test"}
	cfg.DB.Plain, cfg.DB.User, cfg.DB.Name = addr, "root", dbName
	cfg.secret = bytes.Repeat([]byte{7}, 32)
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := migrate(ctx, a.db); err != nil {
		t.Fatal(err)
	}
	const base = 900000 // rule ids no other test uses
	clean := func() {
		a.db.Exec(`DELETE FROM traffic WHERE rule_id>=?`, base)
		a.db.Exec(`DELETE FROM traffic_hourly WHERE rule_id>=?`, base)
	}
	clean()
	defer clean()
	month := time.Now().UTC().Format("2006-01")
	batch := func(round int, rev bool) []trafficDelta {
		var ds []trafficDelta
		for i := range 200 {
			// half the rules already have rows, half are new each round
			id := int64(base + i)
			if i%2 == 1 {
				id = int64(base + 1000 + round*200 + i)
			}
			ds = append(ds, trafficDelta{RuleID: id, UserID: 1, Month: month, In: 1, Out: 2})
		}
		if rev {
			slices.Reverse(ds)
		}
		return ds
	}
	run := func(write func(context.Context, []trafficDelta) error) (fails int) {
		var mu sync.Mutex
		for round := range 15 {
			var wg sync.WaitGroup
			for _, rev := range []bool{false, true} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if err := write(ctx, batch(round, rev)); err != nil {
						if !isMySQLErr(err, 1213) {
							t.Errorf("write: %v", err)
						}
						mu.Lock()
						fails++
						mu.Unlock()
					}
				}()
			}
			wg.Wait()
		}
		return fails
	}
	// For comparison: one try each, in the order given.
	unsorted := run(a.writeTrafficOnce)
	t.Logf("unsorted single tries: %d of 30 batches deadlocked", unsorted)
	clean()
	if n := run(a.writeTraffic); n > 0 {
		t.Fatalf("%d of 30 batches failed", n)
	}
	var in, out uint64
	if err := a.db.QueryRow(`SELECT SUM(in_bytes), SUM(out_bytes) FROM traffic WHERE rule_id>=? AND rule_id<?`, base, base+1000).Scan(&in, &out); err != nil {
		t.Fatal(err)
	}
	// 100 shared rules × 15 rounds × 2 agents
	if in != 3000 || out != 6000 {
		t.Fatalf("shared rules counted in=%d out=%d, want 3000/6000", in, out)
	}
}
