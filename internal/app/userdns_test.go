package app

import (
	"context"
	"net/http/httptest"
	"testing"
)

func TestEntryLabel(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 500; i++ {
		l := newEntryLabel()
		if !entryLabelRe.MatchString(l) {
			t.Fatalf("bad label %q", l)
		}
		seen[l] = true
	}
	if len(seen) < 495 {
		t.Fatalf("labels repeat: %d distinct", len(seen))
	}
	s := &Snapshot{Settings: map[string]string{}, Domains: []*Domain{{ID: 1, Name: "hk.example.com"}}}
	if got := userDomainSuffix(s); got != "example.com" {
		t.Fatalf("suffix %q", got)
	}
	s.Settings[settingUserDomainSuffix] = "u.example.net"
	if n := userEntryNames(s, &User{EntryLabel: "abc234"}, ""); n != namesOf("abc234.u.example.net") {
		t.Fatalf("names %+v", n)
	}
	if n := userEntryNames(s, &User{EntryLabel: "abc234"}, "sg"); n != namesOf("abc234-sg.u.example.net") {
		t.Fatalf("sg names %+v", n)
	}
	// A new user has the dual-stack name only; v4- and v6- on request.
	if got := userNameTargets(s, &User{EntryLabel: "abc234"}, "hk.example.com", "hk", ""); len(got) != 1 || got["abc234.u.example.net"] != "hk.example.com" {
		t.Fatalf("new user: %v", got)
	}
	got := userNameTargets(s, &User{EntryLabel: "abc234", EntryExtra: "v4:hk,v6:hk"}, "hk.example.com", "hk", "")
	if len(got) != 3 || got["v4-abc234.u.example.net"] != "v4-hk.example.com" || got["v6-abc234.u.example.net"] != "v6-hk.example.com" {
		t.Fatalf("both extra names: %v", got)
	}
}

// Users' own names are CNAMEs of their group's domain and follow the user
// to another group; names of deleted users go, other records stay.
func TestUserNamesFollowGroup(t *testing.T) {
	cf := &fakeCF{recs: []cfRecord{
		{ID: "hk", Type: "A", Name: "hk.example.com", Content: "198.51.100.7"},
		{ID: "www", Type: "CNAME", Name: "www.example.com", Content: "hk.example.com"},     // not a label: stays
		{ID: "gone", Type: "CNAME", Name: "zzz999.example.com", Content: "hk.example.com"}, // deleted user
		{ID: "gone6", Type: "CNAME", Name: "v6-zzz999.example.com", Content: "v6-hk.example.com"},
		{ID: "other", Type: "CNAME", Name: "yyy888.example.com", Content: "elsewhere.example.org"}, // not ours
	}}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	a := &App{cfg: &Config{AdminEmails: []string{"boss@example.com"}, DefaultRegion: "hk"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{
		Settings: map[string]string{},
		Groups:   map[int]*Group{1: {ID: 1}, 2: {ID: 2}},
		Domains:  []*Domain{{ID: 1, Name: "hk.example.com", Region: "hk", Group: 1}, {ID: 3, Name: "vip.example.com", Region: "hk", Group: 2}},
		Users: map[int64]*User{
			1: {ID: 1, Email: "boss@example.com", Group: 1, EntryLabel: "abc234", EntryExtra: "v6:hk"},
			2: {ID: 2, Email: "free@example.com", Group: 1, EntryLabel: "def567"}, // no plan, no rules
			3: {ID: 3, Email: "rules@example.com", Group: 2, EntryLabel: "ghj789", EntryExtra: "v6:hk"},
		},
		Rules: map[int64]*Rule{9: {ID: 9, UserID: 3, Port: 20000}},
	}
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	ctx := context.Background()
	if err := a.dns.syncUserNames(ctx); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"abc234.example.com": "hk.example.com", "v6-abc234.example.com": "v6-hk.example.com",
		"ghj789.example.com": "vip.example.com", "v6-ghj789.example.com": "v6-vip.example.com",
	}
	for n, target := range want {
		if c := cf.contents(n, "CNAME"); len(c) != 1 || !c[target] {
			t.Fatalf("%s: %v", n, c)
		}
	}
	if c := cf.contents("def567.example.com", "CNAME"); len(c) != 0 {
		t.Fatalf("free user got a name: %v", c)
	}
	if len(cf.contents("zzz999.example.com", "CNAME"))+len(cf.contents("v6-zzz999.example.com", "CNAME")) != 0 {
		t.Fatal("deleted user's names kept")
	}
	if len(cf.contents("www.example.com", "CNAME")) != 1 || len(cf.contents("yyy888.example.com", "CNAME")) != 1 {
		t.Fatal("removed a record that is not ours")
	}
	if !a.dns.userNameReady("abc234.example.com", "hk.example.com") {
		t.Fatal("not marked ready")
	}

	// Move user 1 to group 2: the CNAMEs follow.
	s := *a.store.snap
	u1 := *s.Users[1]
	u1.Group = 2
	s.Users = map[int64]*User{1: &u1, 2: s.Users[2], 3: s.Users[3]}
	a.store.snap = &s
	if err := a.dns.syncUserNames(ctx); err != nil {
		t.Fatal(err)
	}
	if c := cf.contents("abc234.example.com", "CNAME"); len(c) != 1 || !c["vip.example.com"] {
		t.Fatalf("after move: %v", c)
	}
	if c := cf.contents("v6-abc234.example.com", "CNAME"); len(c) != 1 || !c["v6-vip.example.com"] {
		t.Fatalf("after move v6: %v", c)
	}
	if c := cf.contents("v4-abc234.example.com", "CNAME"); len(c) != 0 {
		t.Fatalf("v4- name before it was asked for: %v", c)
	}
	// The entries API serves the own name once it points at the new group.
	if n := a.userEntry(ctx, &s, &u1, &Domain{Name: "vip.example.com", Region: "hk", Group: 2}); n != (entryNames{"abc234.example.com", "", "v6-abc234.example.com"}) {
		t.Fatalf("userEntry %+v", n)
	}
	// Before the round has caught up, a page load fixes the name itself.
	if n := a.userEntry(ctx, &s, &u1, &Domain{Name: "hk.example.com", Region: "hk", Group: 1}); n.Dual != "abc234.example.com" {
		t.Fatalf("userEntry after a change: %+v", n)
	}
	if c := cf.contents("abc234.example.com", "CNAME"); !c["hk.example.com"] {
		t.Fatalf("page load did not fix the CNAME: %v", c)
	}
	// The user asks for the IPv4-only name: it is added; the others stay.
	u1.EntryExtra = "v6:hk,v4:hk"
	u1.Group = 1
	s.Users[u1.ID] = &u1
	if err := a.dns.syncUserNames(ctx); err != nil {
		t.Fatal(err)
	}
	if c := cf.contents("v4-abc234.example.com", "CNAME"); len(c) != 1 || !c["v4-hk.example.com"] {
		t.Fatalf("v4- name: %v", c)
	}
	if c := cf.contents("abc234.example.com", "CNAME"); len(c) != 1 || !c["hk.example.com"] {
		t.Fatalf("dual name after adding v4-: %v", c)
	}
	if c := cf.contents("v6-abc234.example.com", "CNAME"); len(c) != 1 || !c["v6-hk.example.com"] {
		t.Fatalf("v6- name after adding v4-: %v", c)
	}
	if n := a.userEntry(ctx, &s, &u1, &Domain{Name: "hk.example.com", Region: "hk", Group: 1}); n != namesOf("abc234.example.com") {
		t.Fatalf("userEntry with all names: %+v", n)
	}
}

// A group has a domain per region. The default region's own names are
// <label>.<suffix>; another region's are <label>-<code>.<suffix>, made once
// the user has a rule there. Names of deleted users go in every region.
func TestUserNamesPerRegion(t *testing.T) {
	cf := &fakeCF{recs: []cfRecord{
		{ID: "hk", Type: "A", Name: "hk.example.com", Content: "198.51.100.7"},
		{ID: "sg", Type: "A", Name: "sg.example.com", Content: "198.51.100.8"},
		{ID: "gone", Type: "CNAME", Name: "zzz999-sg.example.com", Content: "sg.example.com"}, // deleted user
		{ID: "gone6", Type: "CNAME", Name: "v6-zzz999-sg.example.com", Content: "v6-sg.example.com"},
	}}
	srv := httptest.NewServer(cf)
	defer srv.Close()
	a := &App{cfg: &Config{DefaultRegion: "hk"}}
	a.store = newStore(a)
	hk := &Domain{ID: 1, Name: "hk.example.com", Region: "hk", Group: 1}
	sg := &Domain{ID: 2, Name: "sg.example.com", Region: "sg", Group: 1}
	a.store.snap = &Snapshot{
		Settings: map[string]string{},
		Groups:   map[int]*Group{1: {ID: 1}},
		Domains:  []*Domain{hk, sg},
		Users: map[int64]*User{
			1: {ID: 1, Email: "a@example.com", Group: 1, EntryLabel: "abc234", EntryExtra: "v6:hk,v6:sg"},
			2: {ID: 2, Email: "b@example.com", Group: 1, EntryLabel: "def567", EntryExtra: "v4:sg"}, // IPv4-only in sg only
		},
		Rules: map[int64]*Rule{
			8: {ID: 8, UserID: 1, Port: 20000, Regions: []string{"hk"}},
			9: {ID: 9, UserID: 2, Port: 20001, Regions: []string{"hk", "sg"}},
		},
	}
	a.dns = newDNSManager(a)
	a.dns.cf.base = srv.URL
	ctx := context.Background()
	if err := a.dns.syncUserNames(ctx); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"abc234.example.com": "hk.example.com", "v6-abc234.example.com": "v6-hk.example.com",
		"def567.example.com": "hk.example.com", "def567-sg.example.com": "sg.example.com",
		"v4-def567-sg.example.com": "v4-sg.example.com",
	}
	for n, target := range want {
		if c := cf.contents(n, "CNAME"); len(c) != 1 || !c[target] {
			t.Fatalf("%s: %v", n, c)
		}
	}
	if c := cf.contents("v4-def567.example.com", "CNAME"); len(c) != 0 {
		t.Fatalf("IPv4-only name asked for in sg made in hk too: %v", c)
	}
	if c := cf.contents("abc234-sg.example.com", "CNAME"); len(c) != 0 {
		t.Fatalf("sg name without a rule in sg: %v", c)
	}
	if len(cf.contents("zzz999-sg.example.com", "CNAME"))+len(cf.contents("v6-zzz999-sg.example.com", "CNAME")) != 0 {
		t.Fatal("deleted user's sg names kept")
	}
	s := a.store.snap
	// No rule in sg: the entries show the group's sg names.
	if n := a.userEntry(ctx, s, s.Users[1], sg); n != (entryNames{"sg.example.com", "", "v6-sg.example.com"}) {
		t.Fatalf("user 1 sg: %+v", n)
	}
	if n := a.userEntry(ctx, s, s.Users[2], sg); n.Dual != "def567-sg.example.com" {
		t.Fatalf("user 2 sg: %+v", n)
	}
	// A rule opened in sg: the page load adds the names.
	s.Rules[8].Regions = []string{"hk", "sg"}
	if n := a.userEntry(ctx, s, s.Users[1], sg); n != (entryNames{"abc234-sg.example.com", "", "v6-abc234-sg.example.com"}) {
		t.Fatalf("user 1 sg after the rule: %+v", n)
	}
	if c := cf.contents("v6-abc234-sg.example.com", "CNAME"); len(c) != 1 || !c["v6-sg.example.com"] {
		t.Fatalf("v6 sg name: %v", c)
	}
	if n := a.userEntry(ctx, s, s.Users[1], hk); n.Dual != "abc234.example.com" {
		t.Fatalf("user 1 hk: %+v", n)
	}
}
