package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------------- Cloudflare API ----------------

type cfRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

type cfClient struct {
	base  string // tests only; default is the Cloudflare API
	token string
	http  *http.Client
	mu    sync.Mutex
	zones map[string]string // zone name → id
}

func (c *cfClient) do(ctx context.Context, method, path string, body any, out any) error {
	return c.doInfo(ctx, method, path, body, out, nil)
}

// doInfo: do, also decoding the reply's result_info (pages) into info.
func (c *cfClient) doInfo(ctx context.Context, method, path string, body any, out, info any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	base := c.base
	if base == "" {
		base = "https://api.cloudflare.com/client/v4"
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var env struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int
			Message string
		} `json:"errors"`
		Result     json.RawMessage `json:"result"`
		ResultInfo json.RawMessage `json:"result_info"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("cloudflare %s %s: status %d", method, path, resp.StatusCode)
	}
	if !env.Success {
		for _, e := range env.Errors {
			if e.Code == 81044 || e.Code == 1032 { // record already gone
				return errCFGone
			}
			if e.Code == 81057 || e.Code == 81058 { // identical record exists
				return nil
			}
		}
		return fmt.Errorf("cloudflare %s %s: %v", method, path, env.Errors)
	}
	if info != nil && len(env.ResultInfo) > 0 {
		json.Unmarshal(env.ResultInfo, info)
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

var errCFGone = fmt.Errorf("record already gone")

// zoneFor finds the zone a name belongs to among the zones the token can see.
func (c *cfClient) zoneFor(ctx context.Context, name string) (string, error) {
	c.mu.Lock()
	if c.zones == nil {
		c.mu.Unlock()
		var zs []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := c.do(ctx, "GET", "/zones?per_page=50", nil, &zs); err != nil {
			return "", err
		}
		m := map[string]string{}
		for _, z := range zs {
			m[z.Name] = z.ID
		}
		c.mu.Lock()
		c.zones = m
	}
	defer c.mu.Unlock()
	best := ""
	for z := range c.zones {
		if (name == z || strings.HasSuffix(name, "."+z)) && len(z) > len(best) {
			best = z
		}
	}
	if best == "" {
		return "", fmt.Errorf("Cloudflare token cannot manage %s", name)
	}
	return c.zones[best], nil
}

func (c *cfClient) list(ctx context.Context, name, typ string) ([]cfRecord, error) {
	zid, err := c.zoneFor(ctx, name)
	if err != nil {
		return nil, err
	}
	var out []cfRecord
	err = c.do(ctx, "GET", "/zones/"+zid+"/dns_records?per_page=100&type="+typ+"&name="+url.QueryEscape(name), nil, &out)
	return out, err
}

// listZone: every record of a zone, all pages.
func (c *cfClient) listZone(ctx context.Context, zid string) ([]cfRecord, error) {
	var out []cfRecord
	for page := 1; ; page++ {
		var recs []cfRecord
		var info struct {
			TotalPages int `json:"total_pages"`
		}
		if err := c.doInfo(ctx, "GET", "/zones/"+zid+"/dns_records?per_page=1000&page="+strconv.Itoa(page), nil, &recs, &info); err != nil {
			return nil, err
		}
		out = append(out, recs...)
		if len(recs) == 0 || page >= info.TotalPages || page >= 100 {
			return out, nil
		}
	}
}

func (c *cfClient) create(ctx context.Context, name, typ, content string) error {
	zid, err := c.zoneFor(ctx, name)
	if err != nil {
		return err
	}
	return c.do(ctx, "POST", "/zones/"+zid+"/dns_records", map[string]any{"type": typ, "name": name, "content": content, "ttl": 60, "proxied": false}, nil)
}

func (c *cfClient) update(ctx context.Context, name, id, content string) error {
	zid, err := c.zoneFor(ctx, name)
	if err != nil {
		return err
	}
	return c.do(ctx, "PATCH", "/zones/"+zid+"/dns_records/"+id, map[string]any{"content": content, "ttl": 60, "proxied": false}, nil)
}

func (c *cfClient) delete(ctx context.Context, name, id string) error {
	zid, err := c.zoneFor(ctx, name)
	if err != nil {
		return err
	}
	err = c.do(ctx, "DELETE", "/zones/"+zid+"/dns_records/"+id, nil, nil)
	if err == errCFGone {
		return nil // already gone (deleted by hand in Cloudflare, say)
	}
	return err
}

// ---------------- multi-IP DNS manager ----------------

// DNSManager (panel side) keeps the entry names pointing at the agents:
//   - an online agent's addresses are added to every entry name at once;
//   - a server's addresses are removed as soon as it is offline (no report
//     for dnsOffline), and added back as soon as it reports again;
//   - an address its server moved away from (same server, new address) is
//     removed as soon as the new one is on the name, and so is any address
//     no server has while every known server is online;
//   - every 5 minutes each address on the names is judged: good when an
//     online agent reports it and (where the panel can reach it) the gost
//     health port answers. After 2 bad rounds in a row it is removed;
//   - it never removes a name's last record, changes nothing while no agent
//     reports at all, and removes nothing over a failed probe when its own
//     network looks broken.
//
// The panel's own domain is not touched: it points at the panel server.
type DNSManager struct {
	a       *App
	cf      *cfClient
	wake    chan struct{}
	fails   map[string]int
	forgive chan string // addresses of servers back online: forget their failures

	keptMu sync.Mutex
	kept4  map[string]bool // blocked IPv4s left on a name as its last record (last round)

	userMu    sync.Mutex
	userReady map[string]string    // users' own entry names on Cloudflare now → their target
	userTried map[string]time.Time // when a page load last tried to add one (userdns.go)
}

func newDNSManager(a *App) *DNSManager {
	return &DNSManager{a: a, cf: &cfClient{token: a.cfg.CFToken, http: &http.Client{Timeout: 20 * time.Second}}, wake: make(chan struct{}, 1), fails: map[string]int{}, forgive: make(chan string, 64)}
}

// keptBlocked: the blocked IPv4 ip was left on an entry name in the last
// round, because it was that name's last record.
func (d *DNSManager) keptBlocked(ip string) bool {
	if d == nil {
		return false
	}
	d.keptMu.Lock()
	defer d.keptMu.Unlock()
	return d.kept4[ip]
}

func (d *DNSManager) kick() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

type managedName struct {
	Name string
	Type string // A or AAAA
}

// names: every entry name (each domain, dual stack, and its v4- and v6-
// names) and the place each serves: its group and region (see place).
func (d *DNSManager) names() ([]managedName, map[string]string) {
	var out []managedName
	places := map[string]string{}
	if s := d.a.store.Get(); s != nil {
		for _, dom := range s.Domains {
			n := namesOf(dom.Name)
			pl := place(s.groupID(dom.Group), dom.Region)
			out = append(out, managedName{n.Dual, "A"}, managedName{n.Dual, "AAAA"}, managedName{n.V4, "A"}, managedName{n.V6, "AAAA"})
			places[n.Dual], places[n.V4], places[n.V6] = pl, pl, pl
		}
	}
	return out, places
}

// namePlaces: entry name → the place it serves.
func (d *DNSManager) namePlaces() map[string]string {
	_, p := d.names()
	return p
}

func (d *DNSManager) run(ctx context.Context) {
	// Give the agents a moment to report after a restart.
	select {
	case <-ctx.Done():
		return
	case <-time.After(30 * time.Second):
	}
	next := time.Now().Add(5 * time.Minute)
	for {
		full := !time.Now().Before(next)
		rctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		if err := d.round(rctx, full); err != nil {
			log.Printf("dns: %v", err)
		}
		cancel()
		if full {
			next = time.Now().Add(5*time.Minute + time.Duration(rand.IntN(30))*time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		case <-d.wake: // new domain or agent: just add what is missing
		}
	}
}

// back: a server is online again; its addresses go back on the names at
// the next round (kicked now) even if health checks failed while it was off.
func (d *DNSManager) back(ips ...string) {
	if d == nil {
		return
	}
	for _, ip := range ips {
		if ip == "" {
			continue
		}
		select {
		case d.forgive <- ip:
		default:
		}
	}
	d.kick()
}

func (d *DNSManager) round(ctx context.Context, probe bool) error {
	for empty := false; !empty; {
		select {
		case ip := <-d.forgive:
			delete(d.fails, ip)
		default:
			empty = true
		}
	}
	if err := d.syncUserNames(ctx); err != nil {
		log.Printf("dns: user names: %v", err)
	}
	live4, live6 := d.a.hub.liveIPs()
	if len(live4)+len(live6) == 0 {
		return nil // no agent heard from: change nothing
	}
	movedFrom := d.a.hub.movedFromIPs()
	removed := d.a.hub.removedIPs()
	moving := d.a.hub.movingIPs()
	off := d.a.hub.dnsOffIPs()
	blocked4, blocked6 := d.a.hub.blockedV4(), d.a.hub.blockedV6()
	kept4 := map[string]bool{}
	defer func() {
		d.keptMu.Lock()
		d.kept4 = kept4
		d.keptMu.Unlock()
	}()
	shed := d.a.shed.view() // hot servers, where another one is left
	offline := d.a.hub.offlineIPs()
	blame := true
	if len(offline) > 0 {
		if ok, why := d.a.blameable(); !ok {
			d.a.cutOffLog(why)
			offline = map[string]bool{}
			blame = false
		}
	}
	// Servers offline too long do not hold back the orphan cleanup, unless
	// the panel may be the one cut off.
	allOnline := blame && d.a.hub.allOnline()
	records := map[managedName][]cfRecord{}
	all := map[string]bool{}
	var firstErr error
	names, regions := d.names()
	zrecs, err := d.zoneRecords(ctx, names, regions)
	dual := map[string]bool{} // names with A records too
	for _, n := range names {
		if n.Type == "A" {
			dual[n.Name] = true
		}
	}
	if err != nil {
		firstErr = err
	}
	// Where each online server's addresses belong (group and region).
	ipRegion := map[string]string{}
	for _, r := range d.a.hub.online() {
		reg := d.a.hub.placeOf(r.ServerID, r.Region)
		if r.IPv4 != "" {
			ipRegion[r.IPv4] = reg
		}
		if r.IPv6 != "" {
			ipRegion[r.IPv6] = reg
		}
	}
	for _, n := range names {
		recs, ok := zrecs[n]
		if !ok {
			continue // its zone could not be listed
		}
		have := map[string]bool{}
		for _, r := range recs {
			have[r.Content] = true
			all[r.Content] = true
		}
		want := map[string]bool{}
		for ip := range live4 {
			if n.Type == "A" && ipRegion[ip] == regions[n.Name] && !moving[ip] && !off[ip] && !blocked4[ip] && !shed.v4[ip] {
				want[ip] = true
			}
		}
		for ip := range live6 {
			if n.Type == "AAAA" && ipRegion[ip] == regions[n.Name] && !moving[ip] && !off[ip] && !blocked6[ip] && !shed.v6[ip] {
				want[ip] = true
			}
		}
		// Only blocked IPv4s left for an A name, none of them on it (the
		// servers it had were removed, or went offline): one of them goes
		// on, so the name is not left empty; it is reported as kept below.
		if n.Type == "A" && len(want) == 0 {
			var spare []string
			on := false
			for ip := range live4 {
				if blocked4[ip] && ipRegion[ip] == regions[n.Name] && !moving[ip] && !off[ip] && !shed.v4[ip] {
					spare = append(spare, ip)
					on = on || have[ip]
				}
			}
			if !on && len(spare) > 0 {
				sort.Strings(spare)
				want[spare[0]] = true
			}
		}
		for ip := range want {
			if have[ip] || d.fails[ip] >= 2 {
				continue
			}
			if err := d.cf.create(ctx, n.Name, n.Type, ip); err != nil {
				log.Printf("dns: add %s %s %s: %v", n.Name, n.Type, ip, err)
				continue
			}
			log.Printf("dns: added %s %s %s", n.Name, n.Type, ip)
			recs = append(recs, cfRecord{Name: n.Name, Type: n.Type, Content: ip})
			all[ip] = true
		}
		// An address its server moved away from, or (with every known
		// server online) one no server has: take it off at once. A server
		// of another region (it moved, or an admin changed it): take it off
		// once this region's own servers are on the name. The same for a
		// server of another group.
		//
		// A blocked IPv6 comes off too, even the last AAAA of a dual-stack
		// name (clients use its IPv4 then); a v6- name keeps its last one.
		// A blocked IPv4 comes off unless it is the name's last record (an
		// admin changes its IP then; it is remembered in kept4 meanwhile).
		//
		// Records that go even as the last one are looked at first, a
		// blocked IPv4 last: which record stays as the last one does not
		// depend on the order Cloudflare lists them in.
		lastGoes := func(ip string) bool { return removed[ip] || (blocked6[ip] && dual[n.Name]) }
		goFirst := func(r cfRecord) int {
			switch {
			case lastGoes(r.Content):
				return 0
			case blocked4[r.Content]:
				return 2
			}
			return 1
		}
		recs = append([]cfRecord(nil), recs...)
		sort.SliceStable(recs, func(i, j int) bool { return goFirst(recs[i]) < goFirst(recs[j]) })
		left := len(recs)
		kept := recs[:0:0]
		for _, r := range recs {
			down := offline[r.Content]
			hot := (n.Type == "A" && shed.v4[r.Content]) || (n.Type == "AAAA" && shed.v6[r.Content])
			blocked := blocked4[r.Content] || blocked6[r.Content]
			gone := movedFrom[r.Content] || down || removed[r.Content] || moving[r.Content] || off[r.Content] || blocked || hot || (allOnline && !live4[r.Content] && !live6[r.Content])
			reg := ipRegion[r.Content]
			// The last record of a name stays, unless an admin removed its server.
			if r.ID == "" || (left <= 1 && !lastGoes(r.Content)) || (!gone && (reg == "" || reg == regions[n.Name])) {
				if blocked4[r.Content] {
					if !kept4[r.Content] && !d.keptBlocked(r.Content) {
						log.Printf("dns: kept %s on %s %s although it is blocked from mainland China: it is the last record there; change its IP by hand", r.Content, n.Name, n.Type)
					}
					kept4[r.Content] = true
				}
				kept = append(kept, r)
				continue
			}
			if err := d.cf.delete(ctx, r.Name, r.ID); err != nil {
				log.Printf("dns: remove %s from %s: %v", r.Content, r.Name, err)
				kept = append(kept, r)
				continue
			}
			left--
			if removed[r.Content] {
				log.Printf("dns: removed %s from %s %s (an admin removed its server)", r.Content, n.Name, n.Type)
			} else if down {
				log.Printf("dns: removed %s from %s %s (its server is offline)", r.Content, n.Name, n.Type)
			} else if moving[r.Content] {
				log.Printf("dns: removed %s from %s %s (its server is moving to another group)", r.Content, n.Name, n.Type)
			} else if off[r.Content] {
				log.Printf("dns: removed %s from %s %s (an admin turned DNS off for its server; it keeps forwarding)", r.Content, n.Name, n.Type)
			} else if hot {
				log.Printf("dns: removed %s from %s %s (its server was over %.0f%% of its bandwidth limit for more than %s of the last %s; off for %s, it keeps forwarding)", r.Content, n.Name, n.Type, shedPct, shedNeed, shedWindow, shedOffFor)
			} else if blocked4[r.Content] {
				log.Printf("dns: removed %s from %s %s (blocked from mainland China; change its IP by hand)", r.Content, n.Name, n.Type)
			} else if blocked6[r.Content] {
				log.Printf("dns: removed %s from %s %s (blocked from mainland China)", r.Content, n.Name, n.Type)
			} else if gone {
				log.Printf("dns: removed %s from %s %s (no server has this address now)", r.Content, n.Name, n.Type)
			} else {
				log.Printf("dns: removed %s from %s %s (it serves %s now)", r.Content, n.Name, n.Type, d.a.placeName(reg))
			}
		}
		records[n] = kept
	}
	if !probe {
		return firstErr
	}

	_, own6 := d.a.ips.get()
	check := map[string]bool{}
	for ip := range all {
		check[ip] = true
	}
	for ip := range live4 {
		check[ip] = true
	}
	for ip := range live6 {
		check[ip] = true
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	dead := map[string]bool{}
	probeFailed := map[string]bool{}
	anyAlive4, anyAlive6 := false, false
	for ip := range check {
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			is6 := strings.Contains(ip, ":")
			live := live4[ip] || live6[ip]
			ok, probed := live, false
			if live && (!is6 || own6 != "") {
				ok, probed = d.probe(ctx, ip), true
			}
			mu.Lock()
			defer mu.Unlock()
			if ok {
				if probed && is6 {
					anyAlive6 = true
				} else if probed {
					anyAlive4 = true
				}
				delete(d.fails, ip)
				return
			}
			d.fails[ip]++
			if live {
				log.Printf("dns: %s did not answer on the health port (%d in a row)", ip, d.fails[ip])
				probeFailed[ip] = true
			}
			if d.fails[ip] >= 2 {
				dead[ip] = true
			}
		}(ip)
	}
	wg.Wait()
	for ip := range d.fails {
		if !check[ip] {
			delete(d.fails, ip)
		}
	}
	if len(dead) == 0 {
		return firstErr
	}
	// Before blaming a server for a failed probe, make sure the problem is not
	// on our side.
	ok4 := d.selfCheck(ctx, "tcp4", anyAlive4)
	ok6 := own6 == "" || d.selfCheck(ctx, "tcp6", anyAlive6)
	for ip := range dead {
		if !probeFailed[ip] {
			continue
		}
		if is6 := strings.Contains(ip, ":"); (is6 && !ok6) || (!is6 && !ok4) {
			log.Printf("dns: own network check failed; not removing %s this round", ip)
			delete(dead, ip)
		}
	}
	for n, recs := range records {
		left := len(recs)
		for _, r := range recs {
			if !dead[r.Content] || r.ID == "" {
				continue
			}
			if left <= 1 {
				log.Printf("dns: keeping %s on %s: it is the last record", r.Content, n.Name)
				continue
			}
			if err := d.cf.delete(ctx, r.Name, r.ID); err != nil {
				log.Printf("dns: remove %s from %s: %v", r.Content, r.Name, err)
				continue
			}
			left--
			log.Printf("dns: removed %s from %s %s (no agent there, or it does not answer)", r.Content, n.Name, n.Type)
		}
	}
	return firstErr
}

// Health probe: 3 tries, 5 seconds each, 2 seconds apart (shorter in tests).
var probeTimeout, probePause = 5 * time.Second, 2 * time.Second

func (d *DNSManager) probe(ctx context.Context, ip string) bool {
	addr := net.JoinHostPort(ip, strconv.Itoa(d.a.cfg.HealthPort))
	for i := 0; i < 3; i++ {
		dl := net.Dialer{Timeout: probeTimeout}
		c, err := dl.DialContext(ctx, "tcp", addr)
		if err == nil {
			c.Close()
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(probePause):
		}
	}
	return false
}

// selfCheck: our probes are outgoing connections, so if we can reach well
// known outside hosts, a server we cannot reach is the one with the problem.
func (d *DNSManager) selfCheck(ctx context.Context, network string, anyAlive bool) bool {
	if anyAlive {
		return true
	}
	dl := net.Dialer{Timeout: 5 * time.Second}
	ok := 0
	targets := []string{"1.1.1.1:443", "8.8.8.8:443", "9.9.9.9:443"}
	if network == "tcp6" {
		targets = []string{"[2606:4700:4700::1111]:443", "[2001:4860:4860::8888]:443", "[2620:fe::fe]:443"}
	}
	for _, t := range targets {
		if c, err := dl.DialContext(ctx, network, t); err == nil {
			c.Close()
			ok++
		}
	}
	return ok >= 2
}

// zoneRecords lists the zones of the names (one listing per zone, however
// many names) and returns each name's records. A name whose zone could not
// be listed is missing.
func (d *DNSManager) zoneRecords(ctx context.Context, names []managedName, places map[string]string) (map[managedName][]cfRecord, error) {
	out := map[managedName][]cfRecord{}
	zoneNames := map[string][]managedName{}
	var firstErr error
	for _, n := range names {
		zid, err := d.cf.zoneFor(ctx, n.Name)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		zoneNames[zid] = append(zoneNames[zid], n)
	}
	for zid, ns := range zoneNames {
		recs, err := d.cf.listZone(ctx, zid)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, n := range ns {
			out[n] = []cfRecord{}
		}
		for _, r := range recs {
			if r.Type != "A" && r.Type != "AAAA" {
				continue
			}
			n := managedName{r.Name, r.Type}
			if _, ok := out[n]; ok {
				out[n] = append(out[n], r)
				continue
			}
		}
	}
	return out, firstErr
}

// removeDomain deletes all records of a domain the administrator removed.
func (d *DNSManager) removeDomain(ctx context.Context, name string) {
	v4, v6 := v4Name(name), v6Name(name)
	zid, err := d.cf.zoneFor(ctx, name)
	if err != nil {
		log.Printf("dns: remove %s: %v", name, err)
		return
	}
	recs, err := d.cf.listZone(ctx, zid)
	if err != nil {
		log.Printf("dns: remove %s: %v", name, err)
		return
	}
	for _, r := range recs {
		if (r.Type == "A" || r.Type == "AAAA") && (r.Name == name || r.Name == v4 || r.Name == v6) {
			d.cf.delete(ctx, r.Name, r.ID)
		}
	}
}

// checkDomain verifies the token can manage a domain before it is added.
func (d *DNSManager) checkDomain(ctx context.Context, name string) error {
	d.cf.mu.Lock()
	d.cf.zones = nil // pick up zones added to the token since
	d.cf.mu.Unlock()
	_, err := d.cf.zoneFor(ctx, name)
	return err
}
