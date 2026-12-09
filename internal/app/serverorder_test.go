package app

import (
	"sort"
	"testing"
)

func TestServerBefore(t *testing.T) {
	type s struct {
		grp          int
		region, name string
	}
	in := []s{
		{3, "hk", "香港-c"},
		{defaultGroup, "us", "美国-a"},
		{2, "jp", "日本-a"},
		{defaultGroup, "zz", "未知-a"},
		{defaultGroup, "hk", "香港-b"},
		{2, "hk", "香港-a"},
		{defaultGroup, "jp", "日本-b"},
		{defaultGroup, "hk", "香港-a"},
	}
	sort.SliceStable(in, func(i, j int) bool {
		return serverBefore(in[i].grp, in[i].region, in[i].name, in[j].grp, in[j].region, in[j].name)
	})
	want := []string{"香港-a", "香港-b", "日本-b", "美国-a", "未知-a", "香港-a", "日本-a", "香港-c"}
	wantGrp := []int{defaultGroup, defaultGroup, defaultGroup, defaultGroup, defaultGroup, 2, 2, 3}
	for i := range in {
		if in[i].name != want[i] || in[i].grp != wantGrp[i] {
			t.Fatalf("position %d: got group %d %s, want group %d %s (all: %v)", i, in[i].grp, in[i].name, wantGrp[i], want[i], in)
		}
	}
}
