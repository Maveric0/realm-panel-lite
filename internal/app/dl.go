package app

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"

	"realmpanel/tools"
)

// Downloads for adding a server (tools/install-agent.sh):
//
//	GET /dl/install-agent.sh                 the installer
//	GET /dl/realm-panel-linux-<arch>         this program
//	GET /dl/realm-panel-linux-<arch>.sha256  its SHA-256, "<hex>  <name>"
//
// Panel and agent are one program, so an agent installed or upgraded from
// here runs the panel's own version. Only the panel's own platform is
// offered (a panel on linux/amd64 serves realm-panel-linux-amd64 only); other
// architectures take the binary from elsewhere (install-agent.sh
// --binary-url). No login is needed: the program holds no secrets, they all
// come from the config file.

// The running program. /proc/self/exe stays the binary this process runs
// even after install-panel.sh has replaced the file, so the download always
// matches the cached checksum. Variables so tests can point them elsewhere.
var (
	dlGOOS = runtime.GOOS
	dlExe  = "/proc/self/exe"
)

// selfSum: the SHA-256 of the running program, worked out once.
type selfSum struct {
	once sync.Once
	sum  string
	err  error
}

func (s *selfSum) get() (string, error) {
	s.once.Do(func() {
		f, err := os.Open(dlExe)
		if err != nil {
			s.err = err
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			s.err = err
			return
		}
		s.sum = hex.EncodeToString(h.Sum(nil))
	})
	return s.sum, s.err
}

func (a *App) handleDownload(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if name == "install-agent.sh" {
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(tools.InstallAgent)
		return
	}
	bin := "realm-panel-linux-" + runtime.GOARCH
	if dlGOOS != "linux" || (name != bin && name != bin+".sha256") {
		http.NotFound(w, r)
		return
	}
	sum, err := a.dlSum.get()
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	if name != bin {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, sum+"  "+bin+"\n")
		return
	}
	f, err := os.Open(dlExe)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer f.Close()
	// The server's write timeout is sized for API calls; a slow link needs
	// longer for tens of megabytes.
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Minute))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+bin+`"`)
	w.Header().Set("ETag", `"`+sum+`"`)
	http.ServeContent(w, r, bin, time.Time{}, f)
}
