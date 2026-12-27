package oidc_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/oidc/oidctest"
)

const verifier = "a-long-enough-random-verifier-0123456789abcdef"

// signIn does the visitor's part and gives the code.
func signIn(t *testing.T, c *oidc.Client, cfg oidc.Config, nonce string) string {
	t.Helper()
	to, err := c.AuthURL(context.Background(), cfg, "state", nonce, verifier)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get(to)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	back, err := url.Parse(res.Header.Get("Location"))
	if err != nil || back.Query().Get("state") != "state" || back.Query().Get("code") == "" {
		t.Fatalf("back to %q, %v", res.Header.Get("Location"), err)
	}
	return back.Query().Get("code")
}

func setup(t *testing.T) (*oidctest.Provider, *oidc.Client, oidc.Config) {
	p := oidctest.New()
	t.Cleanup(p.Close)
	p.SignIn(oidctest.Person{Subject: "s-1", Email: "Alice@Example.net", Name: "Alice", Verified: true})
	return p, &oidc.Client{}, oidc.Config{Issuer: p.URL, ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret, RedirectURL: "http://127.0.0.1/retour"}
}

func TestSignIn(t *testing.T) {
	_, c, cfg := setup(t)
	if err := c.Check(context.Background(), cfg.Issuer); err != nil {
		t.Fatal(err)
	}
	code := signIn(t, c, cfg, "n1")
	who, err := c.Exchange(context.Background(), cfg, code, "n1", verifier)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(who, oidc.Claims{Subject: "s-1", Email: "alice@example.net", EmailVerified: true, Name: "Alice"}) {
		t.Fatalf("claims: %+v", who)
	}
	if _, err := c.Exchange(context.Background(), cfg, code, "n1", verifier); err == nil {
		t.Fatal("a code was used twice")
	}
	if _, err := c.Exchange(context.Background(), cfg, signIn(t, c, cfg, "n1"), "n1", "another verifier"); err == nil {
		t.Fatal("wrong PKCE verifier accepted")
	}
}

// Every token that is not exactly the expected one is refused.
func TestRefusedTokens(t *testing.T) {
	set := func(k string, v any) func(h, c map[string]any) { return func(_, c map[string]any) { c[k] = v } }
	part := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	cases := map[string]struct {
		change func(h, c map[string]any)
		tamper func(string) string
		want   string
	}{
		"nonce":        {change: set("nonce", "other"), want: "nonce"},
		"no nonce":     {change: set("nonce", ""), want: "nonce"},
		"audience":     {change: set("aud", "someone-else"), want: "another application"},
		"two parties":  {change: set("aud", []string{oidctest.ClientID, "x"}), want: "azp"},
		"wrong azp":    {change: set("azp", "x"), want: "azp"},
		"issuer":       {change: set("iss", "https://evil.example"), want: "issuer"},
		"expired":      {change: set("exp", time.Now().Add(-time.Hour).Unix()), want: "expired"},
		"no expiry":    {change: set("exp", 0), want: "expired"},
		"future":       {change: set("iat", time.Now().Add(time.Hour).Unix()), want: "future"},
		"no subject":   {change: set("sub", ""), want: "subject"},
		"unknown key":  {change: func(h, _ map[string]any) { h["kid"] = "k2" }, want: "signature"},
		"hmac":         {change: func(h, _ map[string]any) { h["alg"] = "HS256" }, want: "not accepted"},
		"alg mismatch": {change: func(h, _ map[string]any) { h["alg"] = "ES256" }, want: "signature"},
		"none": {tamper: func(s string) string {
			return part(`{"alg":"none"}`) + "." + strings.Split(s, ".")[1] + "."
		}, want: "not accepted"},
		"other body": {tamper: func(s string) string {
			p := strings.Split(s, ".")
			body, _ := base64.RawURLEncoding.DecodeString(p[1])
			return p[0] + "." + part(strings.Replace(string(body), "s-1", "s-2", 1)) + "." + p[2]
		}, want: "signature"},
		"garbage": {tamper: func(string) string { return "x" }, want: "malformed"},
		"empty":   {tamper: func(string) string { return "" }, want: "missing"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, c, cfg := setup(t)
			p.Change, p.Tamper = tc.change, tc.tamper
			who, err := c.Exchange(context.Background(), cfg, signIn(t, c, cfg, "n1"), "n1", verifier)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("claims %+v, error %v, want %q", who, err, tc.want)
			}
		})
	}
}

func TestIssuerAddress(t *testing.T) {
	p, c, _ := setup(t)
	for _, issuer := range []string{"http://sso.example.com", "ftp://127.0.0.1", "", "https://user:pw@example.com", p.URL + "/"} {
		if err := c.Check(context.Background(), issuer); err == nil {
			t.Errorf("issuer %q accepted", issuer)
		}
	}
}

// A provider that sends its answer elsewhere is not followed: the client
// secret would leave with it.
func TestNoRedirect(t *testing.T) {
	good, c, _ := setup(t)
	bad := httptest.NewServer(http.RedirectHandler(good.URL+"/.well-known/openid-configuration", http.StatusTemporaryRedirect))
	defer bad.Close()
	if err := c.Check(context.Background(), bad.URL); err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Fatalf("redirect: %v", err)
	}
}
