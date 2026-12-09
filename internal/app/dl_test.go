package app

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// /dl serves the installer, and this program with its checksum when the
// panel runs on linux and the architecture asked for is its own.
func TestDownload(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "realm-panel")
	body := []byte("pretend this is the program")
	if err := os.WriteFile(exe, body, 0o755); err != nil {
		t.Fatal(err)
	}
	oldOS, oldExe := dlGOOS, dlExe
	t.Cleanup(func() { dlGOOS, dlExe = oldOS, oldExe })
	dlGOOS, dlExe = "linux", exe

	a := &App{cfg: &Config{}}
	h := a.routes()
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	bin := "realm-panel-linux-" + runtime.GOARCH
	sum := sha256.Sum256(body)

	w := get("/dl/" + bin)
	if w.Code != 200 || w.Body.String() != string(body) {
		t.Fatalf("binary: %d %q", w.Code, w.Body.String())
	}
	w = get("/dl/" + bin + ".sha256")
	if want := hex.EncodeToString(sum[:]) + "  " + bin + "\n"; w.Code != 200 || w.Body.String() != want {
		t.Fatalf("checksum: %d %q, want %q", w.Code, w.Body.String(), want)
	}
	// The checksum is worked out once: a replaced file on disk does not
	// change it (on linux dlExe is the running program, which cannot change).
	os.WriteFile(exe, []byte("new"), 0o755)
	if w = get("/dl/" + bin + ".sha256"); !strings.HasPrefix(w.Body.String(), hex.EncodeToString(sum[:])) {
		t.Errorf("checksum changed: %q", w.Body.String())
	}

	other := "realm-panel-linux-arm64"
	if runtime.GOARCH == "arm64" {
		other = "realm-panel-linux-amd64"
	}
	for _, p := range []string{"/dl/" + other, "/dl/" + other + ".sha256", "/dl/realm-panel", "/dl/config.json", "/dl/"} {
		if w := get(p); w.Code != 404 {
			t.Errorf("%s: %d, want 404", p, w.Code)
		}
	}

	w = get("/dl/install-agent.sh")
	if w.Code != 200 || !strings.HasPrefix(w.Body.String(), "#!/usr/bin/env bash") || !strings.Contains(w.Body.String(), "/dl/realm-panel-linux-") {
		t.Fatalf("installer: %d %.80q", w.Code, w.Body.String())
	}

	// Not on linux: the program here would not run on a server.
	dlGOOS = "darwin"
	if w := get("/dl/" + bin); w.Code != 404 {
		t.Errorf("non-linux panel: %d, want 404", w.Code)
	}
}

// The kernel's range for outgoing ports is used unless the config sets one,
// and an overlap with the rule ports is reported for the whole server.
func TestEphemeralRange(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "ip_local_port_range")
	old := localPortRangeFile
	t.Cleanup(func() { localPortRangeFile = old })
	localPortRangeFile = f

	a := &Agent{cfg: &Config{PortMin: 10001, PortMax: 55000}}
	for _, c := range []struct {
		file   string
		lo, hi int
	}{
		{"32768\t60999\n", 32768, 60999},
		{"55001 65535", 55001, 65535},
		{"garbage", 32768, 60999}, // unreadable: the Linux default
		{"60000 50000", 32768, 60999},
	} {
		os.WriteFile(f, []byte(c.file), 0o644)
		if lo, hi := a.ephemeralRange(); lo != c.lo || hi != c.hi {
			t.Errorf("%q: %d-%d, want %d-%d", c.file, lo, hi, c.lo, c.hi)
		}
	}
	os.Remove(f)
	if lo, hi := a.ephemeralRange(); lo != 32768 || hi != 60999 {
		t.Errorf("no file: %d-%d", lo, hi)
	}
	a.cfg.EphemeralMin, a.cfg.EphemeralMax = 60001, 65000
	if lo, hi := a.ephemeralRange(); lo != 60001 || hi != 65000 {
		t.Errorf("from the config: %d-%d", lo, hi)
	}

	if p := portRangeProblem(55001, 65535, 10001, 55000); p != "" {
		t.Errorf("no overlap: %q", p)
	}
	if p := portRangeProblem(1024, 10000, 10001, 55000); p != "" {
		t.Errorf("below: %q", p)
	}
	for _, r := range [][2]int{{32768, 60999}, {55000, 65535}, {1024, 10001}} {
		if p := portRangeProblem(r[0], r[1], 10001, 55000); !strings.Contains(p, "重叠") {
			t.Errorf("%v: no problem reported", r)
		}
	}

	rep := agentReport{Problems: map[int64]string{serverProblem: "x", 5: "y"}}
	if n := rep.ruleProblems(); n != 1 {
		t.Errorf("rule problems: %d, want 1", n)
	}
}
