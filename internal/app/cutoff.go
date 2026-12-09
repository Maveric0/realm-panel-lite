package app

import (
	"log"
	"strconv"
	"time"
)

// The panel cut off from the servers.
//
// When the panel's own network loses the way to the servers, every server
// looks offline at once. The sign that it is the panel and not the servers:
// every server heard from lately went silent within cutOffSpread of each
// other (at least two of them), and none reports now. "Heard from" counts the
// one-second bandwidth readings (livebw.go), not only the 10-second reports,
// so servers cut off at the same moment fall silent within a second or two of
// each other.
//
// While that holds, a silent server is not blamed: no DNS record is taken
// off for it. The panel acts again as soon as a server reports.

const (
	cutOffSpread = 5 * time.Second  // servers that stopped within this of each other "went silent together"
	cutOffWindow = 15 * time.Minute // servers heard from within this count
)

// silentTogether: every server heard from within cutOffWindow is silent now
// (nothing from it for dnsOffline), and at least two of them stopped within
// cutOffSpread of the last one. It says how many.
func (h *Hub) silentTogether() (bool, int) {
	h.liveMu.RLock()
	defer h.liveMu.RUnlock()
	var newest time.Time
	var recent []time.Time
	for _, l := range h.live {
		heard := l.at // last report (every 10 s)
		if l.bw != nil && l.bw.at.After(heard) {
			heard = l.bw.at // last one-second reading
		}
		age := time.Since(heard)
		if age >= cutOffWindow {
			continue
		}
		if age < dnsOffline {
			return false, 0 // someone reports
		}
		recent = append(recent, heard)
		if heard.After(newest) {
			newest = heard
		}
	}
	n := 0
	for _, at := range recent {
		if newest.Sub(at) <= cutOffSpread {
			n++
		}
	}
	return n >= 2, n
}

// blameable: whether a silent server (or a failed probe of it) can be put
// down to the server. False, with the reason, when the panel looks cut off.
func (a *App) blameable() (bool, string) {
	if together, n := a.hub.silentTogether(); together {
		return false, strconv.Itoa(n) + " 台服务器同时失联，多半是面板自己断网"
	}
	return true, ""
}

// cutOffLog logs why the panel holds back, at most once a minute.
func (a *App) cutOffLog(why string) {
	a.cutMu.Lock()
	defer a.cutMu.Unlock()
	if why == a.cutWhy && time.Since(a.cutAt) < time.Minute {
		return
	}
	a.cutWhy, a.cutAt = why, time.Now()
	log.Printf("cutoff: %s; not blaming silent servers (no DNS record is removed for them)", why)
}
