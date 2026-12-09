package app

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Monitor (panel side) serves the bandwidth pages from the agents' reports
// and the history and monthly totals stored in the database.
type Monitor struct {
	a *App

	histMu   sync.Mutex
	hist     map[int]histCache // by group; 0: every server (administrators)
	trafMu   sync.Mutex
	trafAt   time.Time
	trafData map[int64][2]uint64
}

type ServerRow struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	IPv4     string    `json:"ipv4"`
	IPv6     string    `json:"ipv6"`
	LastSeen time.Time `json:"last_seen"`
}

type histCache struct {
	at   time.Time
	data any
}

func newMonitor(a *App) *Monitor { return &Monitor{a: a, hist: map[int]histCache{}} }

// monthTraffic: this month's totals per rule (cached 5 minutes).
func (m *Monitor) monthTraffic(ctx context.Context) map[int64][2]uint64 {
	m.trafMu.Lock()
	defer m.trafMu.Unlock()
	if time.Since(m.trafAt) < 5*time.Minute && m.trafData != nil {
		return m.trafData
	}
	rows, err := m.a.db.QueryContext(ctx, `SELECT rule_id, in_bytes, out_bytes FROM traffic WHERE month=?`, monthKey(time.Now()))
	if err != nil {
		return m.trafData
	}
	defer rows.Close()
	out := map[int64][2]uint64{}
	for rows.Next() {
		var id int64
		var in, o uint64
		if rows.Scan(&id, &in, &o) == nil {
			out[id] = [2]uint64{in, o}
		}
	}
	m.trafData, m.trafAt = out, time.Now()
	return out
}

func (a *App) handleMonitor(w http.ResponseWriter, r *http.Request, u *authUser) {
	a.wantLiveRules()
	writeJSON(w, 200, a.monitorView(r.Context(), u, true))
}

type monitorServer struct {
	ID           string   `json:"id,omitempty"` // admins only
	Name         string   `json:"name"`
	Region       string   `json:"region"`      // region name, e.g. 香港
	RegionCode   string   `json:"region_code"` // e.g. hk (shown as a flag)
	Online       bool     `json:"online"`
	RxBps        uint64   `json:"rx_bps"`
	TxBps        uint64   `json:"tx_bps"`
	CapacityMbps int      `json:"capacity_mbps"`
	EphemeralPct float64  `json:"ephemeral_pct,omitempty"`
	IPv4         string   `json:"ipv4,omitempty"`
	IPv6         string   `json:"ipv6,omitempty"`
	Load         *sysLoad `json:"load,omitempty"`       // nil: no reading (offline, or /proc cannot be read)
	Group        string   `json:"group,omitempty"`      // admins only
	V4Blocked    bool     `json:"v4_blocked,omitempty"` // admins only: blocked from mainland China
	V4Kept       bool     `json:"v4_kept,omitempty"`    // admins only: blocked, but a name's last record
	V6Blocked    bool     `json:"v6_blocked,omitempty"` // admins only

	grp int    // for the order (serverBefore)
	sid string // the server id, for every caller in the panel (ID is for administrators)
}

type monitorRule struct {
	ID       int64  `json:"id"`
	Port     int    `json:"port"`
	Remark   string `json:"remark"`
	InBps    uint64 `json:"in_bps"`
	OutBps   uint64 `json:"out_bps"`
	MonthIn  uint64 `json:"month_in"`
	MonthOut uint64 `json:"month_out"`
}

type monitorData struct {
	Servers []monitorServer `json:"servers"`
	Rules   []monitorRule   `json:"rules"`
	At      int64           `json:"at"` // unix milliseconds
}

// monitorView: what u may see on the monitor page: administrators every
// server, users the servers of their group. month adds this month's
// traffic per rule (a database read; the live stream leaves it out).
func (a *App) monitorView(ctx context.Context, u *authUser, month bool) monitorData {
	type srv = monitorServer
	type ruleBW = monitorRule
	resp := monitorData{Servers: []srv{}, Rules: []ruleBW{}, At: time.Now().UnixMilli()}
	snap := a.store.Get()
	g := snap.userGroup(u.ID)
	shown := func(id string) bool { return u.Admin || a.hub.groupOf(id) == g }
	live := a.hub.online()
	byID := map[string]bool{}
	for _, s := range live {
		byID[s.ServerID] = true
		if !shown(s.ServerID) {
			continue
		}
		reg := a.hub.regionOf(s.ServerID, s.Region)
		x := srv{Name: s.Name, Region: regionName(reg), RegionCode: reg, Online: true, RxBps: s.RxBps, TxBps: s.TxBps, CapacityMbps: s.CapacityMbps,
			IPv4: s.IPv4, IPv6: s.IPv6, Load: s.Load, grp: a.hub.groupOf(s.ServerID), sid: s.ServerID}
		if u.Admin {
			x.ID, x.EphemeralPct, x.Group = s.ServerID, s.EphemeralPct, snap.groupName(a.hub.groupOf(s.ServerID))
			x.V4Blocked = s.v4Blocked()
			x.V4Kept = x.V4Blocked && a.dns.keptBlocked(s.IPv4)
			x.V6Blocked = s.v6Blocked()
		}
		resp.Servers = append(resp.Servers, x)
	}
	// Servers silent now show as offline, until an admin removes them.
	for _, s := range a.hub.servers() {
		if !byID[s.ID] && shown(s.ID) {
			reg := a.hub.regionOf(s.ID, "")
			x := srv{Name: s.Name, Region: regionName(reg), RegionCode: reg, grp: a.hub.groupOf(s.ID), sid: s.ID}
			x.IPv4, x.IPv6 = a.hub.addrOf(s.ID)
			if u.Admin {
				x.ID, x.Group = s.ID, snap.groupName(a.hub.groupOf(s.ID))
			}
			resp.Servers = append(resp.Servers, x)
		}
	}
	sort.SliceStable(resp.Servers, func(i, j int) bool {
		x, y := resp.Servers[i], resp.Servers[j]
		return serverBefore(x.grp, x.RegionCode, x.Name, y.grp, y.RegionCode, y.Name)
	})
	mine := snap.UserRules(u.ID)
	if len(mine) > 0 {
		var traffic map[int64][2]uint64
		if month {
			traffic = a.mon.monthTraffic(ctx)
		}
		for _, x := range mine {
			b := ruleBW{ID: x.ID, Port: x.Port, Remark: x.Remark, MonthIn: traffic[x.ID][0], MonthOut: traffic[x.ID][1]}
			for _, s := range live {
				v := s.Rules[x.ID]
				b.InBps += v[0]
				b.OutBps += v[1]
			}
			resp.Rules = append(resp.Rules, b)
		}
	}
	if !a.canSeeEntries(snap, u) {
		for i := range resp.Servers {
			resp.Servers[i].IPv4, resp.Servers[i].IPv6 = "", ""
		}
	}
	return resp
}

// handleHistory: the last 24 hours of bandwidth, the servers added up:
// every server for administrators, those of their group for users. The
// agents record 5-minute windows on the same boundaries, so points with the
// same time belong together.
func (a *App) handleHistory(w http.ResponseWriter, r *http.Request, u *authUser) {
	m := a.mon
	g := 0
	if !u.Admin {
		g = a.store.Get().userGroup(u.ID)
	}
	m.histMu.Lock()
	defer m.histMu.Unlock()
	if c := m.hist[g]; time.Since(c.at) < 5*time.Minute && c.data != nil {
		writeJSON(w, 200, c.data)
		return
	}
	q := `SELECT ts, CAST(SUM(rx_bps) AS SIGNED), CAST(SUM(tx_bps) AS SIGNED) FROM bw_history
		WHERE ts > UTC_TIMESTAMP() - INTERVAL 24 HOUR`
	var args []any
	if g > 0 {
		// The group's servers now (a server that moved counts where it is).
		ids := map[string]bool{}
		for _, s := range a.hub.servers() {
			ids[s.ID] = true
		}
		for _, s := range a.hub.online() {
			ids[s.ServerID] = true
		}
		for id := range ids {
			if a.hub.groupOf(id) == g {
				args = append(args, id)
			}
		}
		if len(args) == 0 {
			args = append(args, "")
		}
		q += ` AND server_id IN (?` + strings.Repeat(",?", len(args)-1) + `)`
	}
	rows, err := a.db.QueryContext(r.Context(), q+` GROUP BY ts ORDER BY ts`, args...)
	if err != nil {
		writeErr(w, errDB)
		return
	}
	defer rows.Close()
	type point struct {
		T  int64 `json:"t"`
		Rx int64 `json:"rx"`
		Tx int64 `json:"tx"`
	}
	// One series; the page draws one chart per name, so it shows just this.
	pts := []point{}
	for rows.Next() {
		var ts time.Time
		var p point
		if rows.Scan(&ts, &p.Rx, &p.Tx) == nil {
			p.T = ts.Unix()
			pts = append(pts, p)
		}
	}
	series := map[string][]point{"全部服务器": pts}
	m.hist[g] = histCache{time.Now(), series}
	writeJSON(w, 200, series)
}
