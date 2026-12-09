package app

import (
	"strings"
	"testing"
)

func TestNormUsername(t *testing.T) {
	for in, want := range map[string]string{
		"ZhangSan":              "zhangsan",
		"  bob_1.x-y ":          "bob_1.x-y",
		"Bob@Example.com":       "bob@example.com",
		"ab":                    "ab",
		"a":                     "",
		"_bob":                  "",
		"bob smith":             "",
		"bob@nowhere":           "",
		"张三":                    "",
		strings.Repeat("a", 33): "",
	} {
		got, ok := normUsername(in)
		if want == "" {
			if ok {
				t.Errorf("%q: accepted as %q", in, got)
			}
			continue
		}
		if !ok || got != want {
			t.Errorf("%q: got %q %v, want %q", in, got, ok, want)
		}
	}
	if normLogin("  ZhangSan ") != "zhangsan" || normLogin(strings.Repeat("a", 191)) != "" {
		t.Error("normLogin")
	}
}

func TestGeneratePassword(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		p := generatePassword(12)
		if len(p) != 12 || validPassword(p) != nil || strings.ContainsAny(p, "0O1lI") {
			t.Fatalf("bad password %q", p)
		}
		if seen[p] {
			t.Fatalf("repeated %q", p)
		}
		seen[p] = true
	}
}

func TestRegisterOpen(t *testing.T) {
	s := &Snapshot{Settings: map[string]string{}}
	if !registerOpen(s) || !registerOpen(nil) {
		t.Fatal("open by default")
	}
	s.Settings[settingRegisterClosed] = "1"
	if registerOpen(s) {
		t.Fatal("closed")
	}
	s.Settings[settingRegisterClosed] = "0"
	if !registerOpen(s) {
		t.Fatal("reopened")
	}
}
