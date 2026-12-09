package app

import "strings"

// Region: where a group of forwarding servers is. Each entry domain belongs
// to one region and resolves to that region's servers only; each rule lists
// the regions it runs in.
type Region struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// regionList: the regions an admin can pick, in display order.
var regionList = []Region{
	{"hk", "香港"},
	{"jp", "日本"},
	{"sg", "新加坡"},
	{"kr", "韩国"},
	{"tw", "台湾"},
	{"us", "美国"},
	{"de", "德国"},
	{"uk", "英国"},
}

func validRegion(code string) bool {
	for _, r := range regionList {
		if r.Code == code {
			return true
		}
	}
	return false
}

// regionRank: where a region is in regionList; unknown ones after them all.
func regionRank(code string) int {
	for i, r := range regionList {
		if r.Code == code {
			return i
		}
	}
	return len(regionList)
}

func regionName(code string) string {
	for _, r := range regionList {
		if r.Code == code {
			return r.Name
		}
	}
	return code
}

// knownRegion: s as a region code this panel knows, or "" (none sent, or one
// it does not know).
func knownRegion(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if validRegion(s) {
		return s
	}
	return ""
}

// parseRegions: "hk,jp" → [hk jp], known codes only, in display order.
func parseRegions(s string) []string {
	want := map[string]bool{}
	for _, c := range strings.Split(s, ",") {
		want[strings.TrimSpace(c)] = true
	}
	return orderRegions(want)
}

func orderRegions(want map[string]bool) []string {
	out := []string{}
	for _, r := range regionList {
		if want[r.Code] {
			out = append(out, r.Code)
		}
	}
	return out
}

func hasRegion(list []string, code string) bool {
	for _, c := range list {
		if c == code {
			return true
		}
	}
	return false
}

// ruleRegions: where a rule runs; a rule with no known region runs in the
// default region.
func (a *App) ruleRegions(r *Rule) []string {
	if len(r.Regions) == 0 {
		return []string{a.cfg.DefaultRegion}
	}
	return r.Regions
}
