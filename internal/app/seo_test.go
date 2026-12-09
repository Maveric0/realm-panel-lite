package app

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// The landing page shows the plans, the sitemap lists only the landing page,
// and the page carries the verification tags set by an admin.
func TestLandingAndSitemap(t *testing.T) {
	a := &App{cfg: &Config{Domain: "panel.example.com"}}
	a.store = newStore(a)
	a.store.snap = &Snapshot{
		Plans:    map[int]*Plan{1: {ID: 1, Name: "包月", Ports: 5, PriceFen: 1000, TrafficGB: 1024, Active: true}},
		Settings: map[string]string{"seo_google": "abc_DEF-123", "seo_bing": "bad code<>"},
	}
	h := a.routes()
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}

	page := get("/")
	body := page.Body.String()
	if page.Code != 200 || !strings.Contains(body, `<h3 class="price-name">包月</h3>`) {
		t.Fatalf("landing page: %d\n%s", page.Code, body)
	}
	if !strings.Contains(body, `<meta name="google-site-verification" content="abc_DEF-123">`) || strings.Contains(body, "msvalidate.01") {
		t.Error("verification tags: want Google only (the Bing code is malformed)")
	}

	sm := get("/sitemap.xml").Body.String()
	if strings.Count(sm, "<url>") != 1 || !strings.Contains(sm, "<loc>https://panel.example.com/</loc>") {
		t.Errorf("sitemap:\n%s", sm)
	}
}
