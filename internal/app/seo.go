package app

import (
	"bytes"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The public landing page is rendered on the server so search engines see
// the service description and current prices without running JavaScript.
// The panel itself lives under /app/ and is kept out of search results.

type landingPlan struct {
	Name      string
	Ports     int
	PriceFen  int
	PriceYuan string // yuan: no decimals when whole, else two
	Traffic   string // "1 TB" per month; "" = no limit
	TrafficTB string // the number alone, "1"
	Reset     string // price of one traffic reset, in yuan; "" = no reset sold
	RateCap   int    // Mbps for all rules together; 0 = no cap
	Tiers     []landingTier
	Free      bool
	Featured  bool // highlighted card
	Metered   bool // PriceYuan is per TB of traffic
}

// landingTier: a bulk price for bought traffic.
type landingTier struct {
	MinTB int
	Yuan  string
}

type landingData struct {
	Domain    string
	Entry     string // example entry domain; never a real one
	ResetYuan string // traffic reset price per TB
	FromYuan  string // cheapest monthly plan
	PriceLine string // the prices in one phrase, e.g. "包月 ¥X/月起，也可按流量 ¥Y/TB 购买"; "" when nothing is on sale
	PlanCount int
	URL       string
	Year      int
	Plans     []landingPlan
	JSONLD    template.JS
	Verify    template.HTML // search engine verification tags
}

var landingTmpl = template.Must(template.ParseFS(webFS, "web/index.html"))

var verifyCodeRe = regexp.MustCompile(`^[A-Za-z0-9_.=-]{4,128}$`)

// verifyMeta: the search engine site-verification tags set in the admin
// settings (Google, Bing, Baidu), for the landing page.
func (a *App) verifyMeta() template.HTML {
	s := a.store.Get()
	if s == nil {
		return ""
	}
	var b strings.Builder
	for _, x := range []struct{ key, name string }{
		{"seo_google", "google-site-verification"},
		{"seo_bing", "msvalidate.01"},
		{"seo_baidu", "baidu-site-verification"},
	} {
		if v := s.Settings[x.key]; verifyCodeRe.MatchString(v) {
			b.WriteString(`  <meta name="` + x.name + `" content="` + template.HTMLEscapeString(v) + `">` + "\n")
		}
	}
	return template.HTML(b.String())
}

func yuanString(fen int) string {
	if fen%100 == 0 {
		return strconv.Itoa(fen / 100)
	}
	return money(fen)
}

func (a *App) landingPlans() []landingPlan {
	snap := a.store.Get()
	perTB := a.resetFenPerTB(snap)
	var plans []Plan
	if s := a.store.Get(); s != nil {
		for _, p := range s.Plans {
			// The metered plan is on sale only with a per-TB price.
			if p.Active && (!p.Metered || perTB > 0) {
				plans = append(plans, *p)
			}
		}
	} else {
		for _, p := range seedPlans {
			if p.Active {
				plans = append(plans, p)
			}
		}
	}
	// The metered plan first, then the rest in the administrator's order.
	sort.Slice(plans, func(i, j int) bool {
		if plans[i].Metered != plans[j].Metered {
			return plans[i].Metered
		}
		return plans[i].Sort < plans[j].Sort || (plans[i].Sort == plans[j].Sort && plans[i].ID < plans[j].ID)
	})
	out := make([]landingPlan, 0, len(plans))
	paid := 0
	for _, p := range plans {
		lp := landingPlan{Name: p.Name, Ports: p.Ports, PriceFen: p.PriceFen, PriceYuan: yuanString(p.PriceFen), Free: p.PriceFen == 0 && !p.Metered, Traffic: trafficLabel(p.TrafficGB), RateCap: p.RateCapMbps}
		if p.Metered {
			lp.Metered, lp.PriceFen, lp.PriceYuan, lp.Traffic = true, perTB, yuanString(perTB), ""
			for _, t := range trafficTiers(snap) {
				if t.FenPerTB < perTB {
					lp.Tiers = append(lp.Tiers, landingTier{t.MinTB, yuanString(t.FenPerTB)})
				}
			}
		}
		if p.TrafficGB > 0 {
			lp.TrafficTB = strings.TrimSuffix(lp.Traffic, " TB")
			if strings.HasSuffix(lp.Traffic, " GB") {
				lp.TrafficTB = strconv.FormatFloat(float64(p.TrafficGB)/1024, 'f', 2, 64)
			}
			if fen := a.planResetFen(snap, &p); fen > 0 {
				lp.Reset = yuanString(fen)
			}
		}
		if !lp.Free {
			paid++
			lp.Featured = paid == 2 // the second paid plan is highlighted
		}
		out = append(out, lp)
	}
	return out
}

// priceLine: the prices in one phrase, for descriptions and calls to action.
func priceLine(plans []landingPlan) string {
	from, meter := "", ""
	for _, p := range plans {
		if p.Metered {
			meter = p.PriceYuan
		} else if !p.Free && from == "" {
			from = p.PriceYuan
		}
	}
	switch {
	case from != "" && meter != "":
		return "包月 ¥" + from + "/月起，也可按流量 ¥" + meter + "/TB 购买"
	case meter != "":
		return "按流量 ¥" + meter + "/TB 购买，没有月费"
	case from != "":
		return "套餐 ¥" + from + "/月起"
	}
	return ""
}

func trafficLabel(gb int) string {
	switch {
	case gb <= 0:
		return ""
	case gb%1024 == 0:
		return strconv.Itoa(gb/1024) + " TB"
	case gb >= 1024:
		return strconv.FormatFloat(float64(gb)/1024, 'f', 1, 64) + " TB"
	}
	return strconv.Itoa(gb) + " GB"
}

func (a *App) handleLanding(w http.ResponseWriter, r *http.Request) {
	url := "https://" + a.cfg.Domain + "/"
	plans := a.landingPlans()
	offers := []map[string]any{}
	from := ""
	for _, p := range plans {
		if !p.Free && !p.Metered && from == "" {
			from = p.PriceYuan
		}
		desc := strconv.Itoa(p.Ports) + " 个转发端口，同时支持 TCP 和 UDP"
		if p.Free {
			desc = "0 个端口，只能查看服务器带宽监控"
		} else if p.Metered {
			desc += "，没有月费，流量按 TB 购买，0.5 TB 起，30 天内有效"
		} else if p.Traffic != "" {
			desc += "，每月 " + p.Traffic + " 流量"
		} else {
			desc += "，不限流量"
		}
		if p.RateCap > 0 {
			desc += "，限速 " + strconv.Itoa(p.RateCap) + " Mbps"
		}
		offer := map[string]any{
			"@type": "Offer", "name": p.Name, "price": money(p.PriceFen), "priceCurrency": "CNY",
			"description":  desc,
			"url":          url + "#pricing",
			"availability": "https://schema.org/InStock",
		}
		if p.Metered {
			offer["priceSpecification"] = map[string]any{
				"@type": "UnitPriceSpecification", "price": money(p.PriceFen), "priceCurrency": "CNY",
				"referenceQuantity": map[string]any{"@type": "QuantitativeValue", "value": 1, "unitText": "TB"},
			}
		} else if !p.Free {
			offer["priceSpecification"] = map[string]any{
				"@type": "UnitPriceSpecification", "price": money(p.PriceFen), "priceCurrency": "CNY",
				"referenceQuantity": map[string]any{"@type": "QuantitativeValue", "value": 1, "unitCode": "MON"},
			}
		}
		offers = append(offers, offer)
	}
	ld, _ := json.Marshal(map[string]any{
		"@context": "https://schema.org", "@type": "Service",
		"name": "Realm 转发 · TCP/UDP 端口转发", "serviceType": "TCP/UDP 端口转发、流量转发",
		"description":       "TCP/UDP 端口转发：多台中转服务器同时转发 TCP 和 UDP，每条规则提供双栈、仅 IPv4、仅 IPv6 三个入口，改动 1 分钟内生效，可自设限速并查看实时带宽和本月流量。",
		"availableLanguage": "zh-CN",
		"provider":          map[string]any{"@type": "Organization", "name": "Realm 转发", "url": url},
		"url":               url, "offers": offers,
	})
	var buf bytes.Buffer
	// Visitors see an example entry only: the real entry domains (and so the
	// servers behind them) are shown after logging in.
	entry := "fwd.example.com"
	s := a.store.Get()
	err := landingTmpl.Execute(&buf, landingData{Domain: a.cfg.Domain, Entry: entry, FromYuan: from, PriceLine: priceLine(plans), PlanCount: len(plans), ResetYuan: yuanString(a.resetFenPerTB(s)), URL: url, Year: time.Now().Year(), Plans: plans, JSONLD: template.JS(ld), Verify: a.verifyMeta()})
	if err != nil {
		log.Printf("landing page: %v", err)
		http.Error(w, "页面暂时无法显示", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Write(buf.Bytes())
}

func (a *App) handleApp(w http.ResponseWriter, r *http.Request) {
	b, err := webFS.ReadFile("web/app.html")
	if err != nil {
		http.Error(w, "missing", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Write(b)
}

func (a *App) handleRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("User-agent: *\nAllow: /$\nDisallow: /app/\nDisallow: /probe\nDisallow: /api/\nDisallow: /pay/\n\nSitemap: https://" + a.cfg.Domain + "/sitemap.xml\n"))
}

func (a *App) handleSitemap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <url><loc>https://` + a.cfg.Domain + `/</loc><changefreq>weekly</changefreq><priority>1.0</priority></url>
</urlset>
`))
}
