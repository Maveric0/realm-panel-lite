package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An agent's region must be one of our codes (any case, spaces trimmed) or
// left out; a typo is an error instead of a silent fall back to the default.
func TestConfigAgentRegion(t *testing.T) {
	dir := t.TempDir()
	load := func(region string) (*Config, error) {
		t.Helper()
		p := filepath.Join(dir, "config.json")
		body := `{"role":"agent","panel_url":"https://panel.example.com","agent_token":"` + strings.Repeat("x", 32) + `","region":"` + region + `"}`
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadConfig(p)
	}
	for in, want := range map[string]string{"": "", "jp": "jp", " HK ": "hk"} {
		c, err := load(in)
		if err != nil {
			t.Fatalf("region %q: %v", in, err)
		}
		if c.Region != want {
			t.Fatalf("region %q: got %q, want %q", in, c.Region, want)
		}
	}
	for _, in := range []string{"hk1", "hongkong", "xx"} {
		if _, err := load(in); err == nil {
			t.Fatalf("region %q: no error", in)
		}
	}
}
