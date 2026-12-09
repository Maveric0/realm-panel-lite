package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUASummary(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36":                "Chrome · macOS",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile Safari/604.1": "Safari · iOS",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 Edg/131.0":            "Edge · Windows",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Mobile Safari/537.36":                         "Chrome · Android",
		"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0":                                                           "Firefox · Linux",
		"curl/8.0": "未知",
		"":         "未知",
	}
	for ua, want := range cases {
		if got := uaSummary(ua); got != want {
			t.Errorf("uaSummary(%q) = %q, want %q", ua, got, want)
		}
	}
}

func TestTGPatterns(t *testing.T) {
	code := strings.Repeat("a1", 16)
	if m := tgPayloadRe.FindStringSubmatch("l_" + code); m == nil || m[1] != "l" || m[2] != code {
		t.Fatalf("login payload not matched: %v", m)
	}
	for _, bad := range []string{"x_" + code, "l_" + code[:31], "l_" + strings.ToUpper(code), "l_" + code + "0"} {
		if tgPayloadRe.MatchString(bad) {
			t.Errorf("payload %q should not match", bad)
		}
	}
	if len("l_"+code) > 64 {
		t.Error("start payload longer than Telegram allows")
	}
	if m := tgCbRe.FindStringSubmatch("x:" + code); m == nil || m[1] != "x" {
		t.Fatalf("callback not matched")
	}
	if !tgTokenRe.MatchString("123456789:" + strings.Repeat("A", 35)) {
		t.Error("a real-looking token is refused")
	}
	if tgTokenRe.MatchString("123456789:short") || tgTokenRe.MatchString(" 123456789:"+strings.Repeat("A", 35)) {
		t.Error("a bad token is accepted")
	}
}

// Errors must never carry the token, which is part of the URL.
func TestTGCallKeepsTokenOut(t *testing.T) {
	token := "123456789:" + strings.Repeat("S", 35)
	defer func(old string) { tgAPI = old }(tgAPI)

	tgAPI = "http://127.0.0.1:1" // nothing listens
	err := newTGState().call(context.Background(), token, "getMe", map[string]any{}, nil)
	if err == nil || strings.Contains(err.Error(), token) || strings.Contains(tgProblem(err), token) {
		t.Fatalf("error leaks the token or is missing: %v", err)
	}

	var gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			w.Write([]byte(`{"ok":true,"result":{"id":42,"is_bot":true,"first_name":"Panel","username":"panel_bot"}}`))
			return
		}
		w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
	}))
	defer srv.Close()
	tgAPI = srv.URL

	var me tgUser
	if err := newTGState().call(context.Background(), token, "getMe", map[string]any{}, &me); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/bot"+token+"/getMe" || gotBody != "{}" || !me.IsBot || me.Username != "panel_bot" || me.display() != "@panel_bot" {
		t.Fatalf("path %q body %q me %+v", gotPath, gotBody, me)
	}
	err = newTGState().call(context.Background(), token, "getUpdates", map[string]any{"offset": 0}, nil)
	if err == nil || !strings.Contains(tgProblem(err), "不认这个 token") {
		t.Fatalf("401 not explained: %v", err)
	}
}

func TestTGDisplay(t *testing.T) {
	if got := (tgUser{ID: 7, FirstName: "张", LastName: "三"}).display(); got != "张 三" {
		t.Errorf("got %q", got)
	}
	if got := (tgUser{ID: 7}).display(); got != "7" {
		t.Errorf("got %q", got)
	}
	if got := (tgUser{ID: 7, FirstName: strings.Repeat("长", 100)}).display(); len([]rune(got)) != 60 {
		t.Errorf("long name not cut: %d runes", len([]rune(got)))
	}
}
