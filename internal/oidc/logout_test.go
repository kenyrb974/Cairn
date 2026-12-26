package oidc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/oidc"
)

func TestLogoutToken(t *testing.T) {
	set := func(k string, v any) func(h, c map[string]any) { return func(_, c map[string]any) { c[k] = v } }
	drop := func(k string) func(h, c map[string]any) { return func(_, c map[string]any) { delete(c, k) } }
	cases := map[string]struct {
		sub, sid string
		change   func(h, c map[string]any)
		want     string // "" when accepted
	}{
		"person":            {sub: "s-1"},
		"session":           {sid: "x"},
		"both":              {sub: "s-1", sid: "x"},
		"without expiry":    {sub: "s-1", change: drop("exp")},
		"nobody":            {want: "nobody"},
		"nonce":             {sub: "s-1", change: set("nonce", "n"), want: "nonce"},
		"empty nonce":       {sub: "s-1", change: set("nonce", ""), want: "nonce"},
		"no event":          {sub: "s-1", change: drop("events"), want: "not a logout token"},
		"other event":       {sub: "s-1", change: set("events", map[string]any{"x": map[string]any{}}), want: "not a logout token"},
		"no id":             {sub: "s-1", change: drop("jti"), want: "token id"},
		"other issuer":      {sub: "s-1", change: set("iss", "https://evil.example"), want: "issuer"},
		"other application": {sub: "s-1", change: set("aud", "x"), want: "another application"},
		"expired":           {sub: "s-1", change: set("exp", time.Now().Add(-time.Hour).Unix()), want: "expired"},
		"old, no expiry": {sub: "s-1", change: func(_, c map[string]any) {
			delete(c, "exp")
			c["iat"] = time.Now().Add(-time.Hour).Unix()
		}, want: "expired"},
		"no issue time": {sub: "s-1", change: drop("iat"), want: "issue time"},
		"future":        {sub: "s-1", change: set("iat", time.Now().Add(time.Hour).Unix()), want: "future"},
		"unsigned":      {sub: "s-1", change: func(h, _ map[string]any) { h["alg"] = "none" }, want: "not accepted"},
		"unknown key":   {sub: "s-1", change: func(h, _ map[string]any) { h["kid"] = "k2" }, want: "signature"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, c, cfg := setup(t)
			got, err := c.VerifyLogout(context.Background(), cfg, p.Logout(tc.sub, tc.sid, tc.change))
			if tc.want == "" && (err != nil || got != oidc.Logout{Subject: tc.sub, SessionID: tc.sid}) {
				t.Fatalf("%+v, %v", got, err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("%+v, %v, want %q", got, err, tc.want)
			}
		})
	}
}

// A logout token must not sign anyone in.
func TestLogoutTokenIsNoSignIn(t *testing.T) {
	p, c, cfg := setup(t)
	p.Tamper = func(string) string { return p.Logout("s-1", "", nil) }
	if who, err := c.Exchange(context.Background(), cfg, signIn(t, c, cfg, "n1"), "n1", verifier); err == nil {
		t.Fatalf("signed in as %+v", who)
	}
}

func TestServeLogout(t *testing.T) {
	p, c, cfg := setup(t)
	post := func(token string) (*httptest.ResponseRecorder, int) {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"logout_token": {token}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w, ended := httptest.NewRecorder(), 0
		c.ServeLogout(w, r, cfg, func(oidc.Logout) error { ended++; return nil })
		return w, ended
	}
	for _, tc := range []struct {
		token       string
		code, ended int
	}{{p.Logout("s-1", "", nil), 200, 1}, {"", 400, 0}, {p.Logout("s-1", "", nil) + strings.Repeat("A", 64<<10), 400, 0}} {
		if w, ended := post(tc.token); w.Code != tc.code || ended != tc.ended || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%d, %d ended, %v; want %d, %d", w.Code, ended, w.Header(), tc.code, tc.ended)
		}
	}
}

func TestLogoutEnds(t *testing.T) {
	for _, tc := range []struct {
		l        oidc.Logout
		sub, sid string
		want     bool
	}{
		{oidc.Logout{Subject: "a"}, "a", "1", true},
		{oidc.Logout{Subject: "a"}, "b", "1", false},
		{oidc.Logout{SessionID: "1"}, "a", "1", true},
		{oidc.Logout{SessionID: "1"}, "a", "2", false},
		{oidc.Logout{SessionID: "1"}, "a", "", false},
		{oidc.Logout{Subject: "a", SessionID: "1"}, "a", "2", false},
		{oidc.Logout{Subject: "a", SessionID: "1"}, "a", "", true},
		{oidc.Logout{SessionID: "1"}, "", "", false},
	} {
		if tc.l.Ends(tc.sub, tc.sid) != tc.want {
			t.Errorf("%+v on %q %q: want %v", tc.l, tc.sub, tc.sid, tc.want)
		}
	}
}
