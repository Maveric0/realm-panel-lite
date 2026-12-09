package app

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

//go:embed web
var webFS embed.FS

type ctxKey int

const userKey ctxKey = 1

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web")
	files := noCache(http.FileServerFS(static))
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.html", "/app.html": // templates and the app shell have their own routes
			http.Redirect(w, r, "/", http.StatusMovedPermanently)
			return
		case "/probe.html", "/probe/":
			http.Redirect(w, r, "/probe", http.StatusMovedPermanently)
			return
		}
		files.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /{$}", a.handleLanding)
	mux.HandleFunc("GET /app", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/app/", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /app/{$}", a.handleApp)
	mux.HandleFunc("GET /robots.txt", a.handleRobots)
	mux.HandleFunc("GET /sitemap.xml", a.handleSitemap)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /dl/{file}", a.handleDownload) // installer and agent binary (dl.go)

	// The probe page: its own password, no panel account (probe.go).
	mux.HandleFunc("GET /probe", a.handleProbePage)
	mux.HandleFunc("GET /api/probe/state", a.handleProbeState)
	mux.HandleFunc("POST /api/probe/login", a.handleProbeLogin)
	mux.HandleFunc("POST /api/probe/logout", a.handleProbeLogout)
	mux.HandleFunc("GET /api/probe/data", a.probeOnly(a.handleProbeData))
	mux.HandleFunc("GET /api/probe/stream", a.probeOnly(a.handleProbeStream))

	mux.HandleFunc("POST /api/register", a.handleRegister)
	mux.HandleFunc("GET /api/register", a.handleRegisterStatus)
	mux.HandleFunc("POST /api/login", a.handleLogin)
	mux.HandleFunc("POST /api/logout", a.handleLogout)
	mux.HandleFunc("GET /api/me", a.auth(a.handleMe))
	mux.HandleFunc("POST /api/password", a.auth(a.handlePassword))
	mux.HandleFunc("GET /api/tg", a.handleTGInfo)
	mux.HandleFunc("POST /api/tg/login", a.handleTGLogin)
	mux.HandleFunc("POST /api/tg/poll", a.handleTGPoll)
	mux.HandleFunc("POST /api/tg/bind", a.auth(a.handleTGBind))
	mux.HandleFunc("DELETE /api/tg/bind", a.auth(a.handleTGUnbind))
	mux.HandleFunc("GET /api/plans", a.handlePlans)
	mux.HandleFunc("GET /api/entries", a.auth(a.handleEntries))
	mux.HandleFunc("POST /api/entry-names", a.auth(a.handleEntryNameAdd))
	mux.HandleFunc("GET /api/regions", a.auth(a.handleRegions))

	mux.HandleFunc("GET /api/rules", a.auth(a.handleRules))
	mux.HandleFunc("POST /api/rules", a.auth(a.handleRuleCreate))
	mux.HandleFunc("GET /api/rules/export", a.auth(a.handleRulesExport))
	mux.HandleFunc("POST /api/rules/import", a.auth(a.handleRulesImport))
	mux.HandleFunc("POST /api/rules/batch", a.auth(a.handleRulesBatch))
	mux.HandleFunc("POST /api/rules/test", a.auth(a.handleRuleTest))
	mux.HandleFunc("GET /api/rules/test/{id}", a.auth(a.handleRuleTestGet))
	mux.HandleFunc("POST /api/rules/stats/clear", a.auth(a.handleRuleStatsClear))
	mux.HandleFunc("GET /api/traffic/summary", a.auth(a.handleTrafficSummary))
	mux.HandleFunc("PUT /api/rules/{id}", a.auth(a.handleRuleUpdate))
	mux.HandleFunc("DELETE /api/rules/{id}", a.auth(a.handleRuleDelete))

	mux.HandleFunc("GET /api/pay/types", a.auth(a.handlePayTypes))
	mux.HandleFunc("POST /api/orders", a.auth(a.handleOrderCreate))
	mux.HandleFunc("POST /api/orders/reset", a.auth(a.handleResetOrder))
	mux.HandleFunc("POST /api/orders/traffic", a.auth(a.handleTrafficOrder))
	mux.HandleFunc("GET /api/orders", a.auth(a.handleOrders))
	mux.HandleFunc("GET /api/orders/{id}", a.auth(a.handleOrder))
	mux.HandleFunc("POST /api/orders/{id}/qrcode", a.auth(a.handleOrderQR))
	mux.HandleFunc("POST /api/orders/{id}/usdt-claim", a.auth(a.handleUSDTClaim))
	mux.HandleFunc("POST /api/quote", a.auth(a.handleQuote))
	mux.HandleFunc("GET /pay/notify", a.handleNotify)
	mux.HandleFunc("POST /pay/notify", a.handleNotify)
	mux.HandleFunc("GET /pay/return", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/app/#/orders", http.StatusFound)
	})

	mux.HandleFunc("GET /api/monitor", a.auth(a.handleMonitor))
	mux.HandleFunc("GET /api/monitor/history", a.auth(a.handleHistory))
	mux.HandleFunc("GET /api/monitor/stream", a.auth(a.handleMonitorStream))

	mux.HandleFunc("GET /api/agent/rules", a.handleAgentRules)
	mux.HandleFunc("POST /api/agent/report", a.handleAgentReport)
	mux.HandleFunc("POST /api/agent/live", a.handleAgentLive)
	mux.HandleFunc("GET /api/agent/tests", a.handleAgentTests)
	mux.HandleFunc("POST /api/agent/tests", a.handleAgentTestResult)

	mux.HandleFunc("GET /api/admin/plans", a.admin(a.handleAdminPlans))
	mux.HandleFunc("POST /api/admin/plans", a.admin(a.handleAdminPlanSave))
	mux.HandleFunc("PUT /api/admin/plans/{id}", a.admin(a.handleAdminPlanSave))
	mux.HandleFunc("GET /api/admin/users", a.admin(a.handleAdminUsers))
	mux.HandleFunc("PUT /api/admin/users/{id}", a.admin(a.handleAdminUserUpdate))
	mux.HandleFunc("POST /api/admin/users", a.admin(a.handleAdminUserCreate))
	mux.HandleFunc("PUT /api/admin/register", a.admin(a.handleAdminRegister))
	mux.HandleFunc("POST /api/admin/users/group", a.admin(a.handleAdminUsersGroup))
	mux.HandleFunc("POST /api/admin/servers/{id}/move", a.admin(a.handleAdminServerMove))
	mux.HandleFunc("GET /api/admin/users/live", a.admin(a.handleAdminUsersLive))
	mux.HandleFunc("GET /api/admin/groups", a.admin(a.handleAdminGroups))
	mux.HandleFunc("POST /api/admin/groups", a.admin(a.handleAdminGroupSave))
	mux.HandleFunc("PUT /api/admin/groups/{id}", a.admin(a.handleAdminGroupSave))
	mux.HandleFunc("DELETE /api/admin/groups/{id}", a.admin(a.handleAdminGroupDelete))
	mux.HandleFunc("PUT /api/admin/servers/{id}/group", a.admin(a.handleAdminServerGroup))
	mux.HandleFunc("GET /api/admin/domains", a.admin(a.handleAdminDomains))
	mux.HandleFunc("POST /api/admin/domains", a.admin(a.handleAdminDomainAdd))
	mux.HandleFunc("DELETE /api/admin/domains/{id}", a.admin(a.handleAdminDomainDelete))
	mux.HandleFunc("PUT /api/admin/domains/{id}", a.admin(a.handleAdminDomainRegion))
	mux.HandleFunc("PUT /api/admin/servers/{id}/region", a.admin(a.handleAdminServerRegion))
	mux.HandleFunc("PUT /api/admin/servers/{id}/dns", a.admin(a.handleAdminServerDNS))
	mux.HandleFunc("POST /api/admin/servers/{id}/remove", a.admin(a.handleAdminServerRemove))
	mux.HandleFunc("POST /api/admin/servers/{id}/allow", a.admin(a.handleAdminServerAllow))
	mux.HandleFunc("GET /api/admin/settings", a.admin(a.handleAdminSettings))
	mux.HandleFunc("PUT /api/admin/settings", a.admin(a.handleAdminSettingsSave))
	mux.HandleFunc("PUT /api/admin/tg", a.admin(a.handleAdminTG))
	mux.HandleFunc("GET /api/admin/probe", a.admin(a.handleAdminProbe))
	mux.HandleFunc("PUT /api/admin/probe", a.admin(a.handleAdminProbeSave))
	mux.HandleFunc("POST /api/admin/probe/revoke", a.admin(a.handleAdminProbeRevoke))
	mux.HandleFunc("PUT /api/admin/new-user-group", a.admin(a.handleAdminNewUserGroup))
	mux.HandleFunc("GET /api/admin/servers", a.admin(a.handleAdminServers))
	mux.HandleFunc("GET /api/admin/traffic-today", a.admin(a.handleAdminTrafficToday))
	mux.HandleFunc("GET /api/admin/orders", a.admin(a.handleAdminOrders))
	mux.HandleFunc("POST /api/admin/orders/{id}/paid", a.admin(a.handleAdminOrderPaid))
	return a.guard(mux)
}

func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}

// guard adds security headers and blocks cross-site writes: every state
// change must come from our own script (custom header + same-site cookie).
func (a *App) guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Referrer-Policy", "same-origin")
		hd.Set("Strict-Transport-Security", "max-age=31536000")
		if p := r.URL.Path; len(p) >= 4 && (p[:4] == "/api" || p[:4] == "/pay") {
			hd.Set("X-Robots-Tag", "noindex, nofollow")
		}
		hd.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; frame-ancestors 'none'")
		if r.Method != http.MethodGet && r.Method != http.MethodHead && strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Header.Get("X-Requested-With") != "realm-panel" {
				writeErr(w, userErr(403, "请求来源不对"))
				return
			}
		}
		limit := int64(64 << 10)
		switch r.URL.Path {
		case "/api/agent/report":
			limit = 16 << 20 // traffic of many rules after a long outage
		case "/api/agent/live", "/api/agent/tests":
			limit = 1 << 20
		case "/api/rules/import":
			limit = maxImportBytes + 4<<10
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		h.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	if e, ok := isAPIError(err); ok {
		writeJSON(w, e.Status, map[string]string{"error": e.Msg})
		return
	}
	log.Printf("internal error: %v", err)
	writeJSON(w, 500, map[string]string{"error": "服务器内部错误，请稍后再试"})
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return userErr(400, "请求格式不对")
	}
	return nil
}

// clientIP: the reverse proxy on this machine passes the visitor's address
// in X-Real-IP. Anything else is a direct connection.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.IsLoopback() {
		if v, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
			return v.Unmap().String()
		}
	}
	return host
}

// serve: plain HTTP on 127.0.0.1 for the reverse proxy (nginx, OpenResty,
// Caddy, …), which terminates HTTPS for the panel domain.
func (a *App) serve(ctx context.Context) error {
	srv := &http.Server{
		Addr:              a.cfg.Listen,
		Handler:           a.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      70 * time.Second, // agents long-poll for 50 seconds
		IdleTimeout:       120 * time.Second,
		ErrorLog:          log.New(discard{}, "", 0),
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	log.Printf("panel listening on http://%s", a.cfg.Listen)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
