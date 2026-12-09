package app

import (
	"testing"
	"time"
)

// A moved user whose rule waits for its port in the new group stays on the
// old group's domain until nothing waits.
func TestHeldMove(t *testing.T) {
	later := time.Now().Add(-time.Hour) // the grace ran out: still held
	a := &App{cfg: &Config{AdminEmails: []string{"boss@example.com"}, DefaultRegion: "hk"}}
	s := &Snapshot{
		Settings: map[string]string{},
		Groups:   map[int]*Group{1: {ID: 1}, 2: {ID: 2}},
		Domains:  []*Domain{{ID: 1, Name: "hk.example.com", Region: "hk", Group: 1}, {ID: 3, Name: "vip.example.com", Region: "hk", Group: 2}},
		Users: map[int64]*User{
			1: {ID: 1, Email: "boss@example.com", Group: 2, EntryLabel: "abc234", EntryExtra: "v6:hk"},
		},
		Rules: map[int64]*Rule{
			7: {ID: 7, UserID: 1, Port: 20000, Group: 2, PrevGroup: 1, PrevUntil: &later, PortConflict: true},
			8: {ID: 8, UserID: 1, Port: 20001, Group: 2, PrevGroup: 1, PrevUntil: &later},
		},
	}
	if h := heldUsers(s); h[1] != 1 || len(h) != 1 {
		t.Fatalf("held: %v", h)
	}
	if g := entryGroup(s, s.Users[1]); g != 1 {
		t.Fatalf("entry group %d", g)
	}
	if w := a.wantedUserNames(s, time.Now()); w["abc234.example.com"] != "hk.example.com" || w["v6-abc234.example.com"] != "v6-hk.example.com" {
		t.Fatalf("held names: %v", w)
	}
	// The port is free now: the names go to the new group.
	s.Rules[7].PortConflict = false
	if h := heldUsers(s); len(h) != 0 {
		t.Fatalf("resolved but held: %v", h)
	}
	if w := a.wantedUserNames(s, time.Now()); w["abc234.example.com"] != "vip.example.com" {
		t.Fatalf("after: %v", w)
	}
	// Waiting again, but the old group has no domain: nothing to hold on to.
	s.Rules[7].PortConflict = true
	s.Domains = s.Domains[1:]
	if h := heldUsers(s); len(h) != 0 {
		t.Fatalf("held without an old domain: %v", h)
	}
	// Moved back to the old group: not held.
	s.Domains = []*Domain{{ID: 1, Name: "hk.example.com", Region: "hk", Group: 1}, {ID: 3, Name: "vip.example.com", Region: "hk", Group: 2}}
	s.Users[1].Group = 1
	if h := heldUsers(s); len(h) != 0 {
		t.Fatalf("held in its own group: %v", h)
	}
}
