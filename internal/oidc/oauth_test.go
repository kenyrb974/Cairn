package oidc_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/oidc"
)

func TestOAuth(t *testing.T) {
	profile, token := "", "the-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if r.FormValue("client_secret") != "s3" || r.FormValue("code") != "c" || r.FormValue("code_verifier") != "v" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"access_token": token})
		case "/me":
			if r.Header.Get("Authorization") != "Bearer the-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Write([]byte(profile))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	o := oidc.OAuth{Authorize: srv.URL + "/auth", Token: srv.URL + "/token", Profile: srv.URL + "/me", Scopes: []string{"identify", "email"},
		Subject: "data.id", Email: "data.email", Verified: "data.checked", Name: "data.name"}
	cfg := oidc.Config{ClientID: "id", ClientSecret: "s3", RedirectURL: "https://p.example/retour", OAuth: &o}
	c := &oidc.Client{}

	if err := c.CheckConfig(t.Context(), cfg); err != nil {
		t.Errorf("a provider that refuses is there: %v", err)
	}
	gone := o
	gone.Profile = srv.URL + "/gone"
	if c.CheckConfig(t.Context(), oidc.Config{OAuth: &gone}) == nil {
		t.Error("a wrong address passes")
	}
	to, err := c.AuthURL(t.Context(), cfg, "st", "", "v")
	u, _ := url.Parse(to)
	if q := u.Query(); err != nil || q.Get("scope") != "identify email" || q.Get("state") != "st" || q.Get("code_challenge") != oidc.Challenge("v") {
		t.Errorf("%s %v", to, err)
	}

	for name, x := range map[string]struct {
		profile string
		want    oidc.Claims // none: refused
	}{
		"text":         {`{"data":{"id":"abc","email":" A@B.example","checked":true,"name":"Al"}}`, oidc.Claims{Subject: "abc", Email: "a@b.example", EmailVerified: true, Name: "Al"}},
		"long number":  {`{"data":{"id":98765432109876543210,"checked":true}}`, oidc.Claims{Subject: "98765432109876543210"}},
		"date":         {`{"data":{"id":1,"email":"a@b.example","checked":"2026-01-02T03:04:05Z"}}`, oidc.Claims{Subject: "1", Email: "a@b.example", EmailVerified: true}},
		"not verified": {`{"data":{"id":1,"email":"a@b.example","checked":null}}`, oidc.Claims{Subject: "1", Email: "a@b.example"}},
		"said no":      {`{"data":{"id":1,"email":"a@b.example","checked":"false"}}`, oidc.Claims{Subject: "1", Email: "a@b.example"}},
		"no subject":   {`{"data":{"email":"a@b.example"}}`, oidc.Claims{}},
		"empty":        {`{"data":{"id":""}}`, oidc.Claims{}},
		"object":       {`{"data":{"id":{"a":1}}}`, oidc.Claims{}},
		"list":         {`[1]`, oidc.Claims{}},
	} {
		profile = x.profile
		got, err := c.Exchange(t.Context(), cfg, "c", "", "v")
		if !reflect.DeepEqual(got, x.want) || (err != nil) != (x.want.Subject == "") {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	token = ""
	if _, err := c.Exchange(t.Context(), cfg, "c", "", "v"); err == nil {
		t.Error("signed in without a token")
	}
	if _, err := c.Exchange(t.Context(), cfg, "wrong", "", "v"); err == nil || strings.Contains(err.Error(), "s3") {
		t.Errorf("a refused code: %v", err)
	}
}

func TestOAuthDescription(t *testing.T) {
	good := oidc.OAuth{Authorize: "https://a.example/a", Token: "https://a.example/t", Profile: "https://a.example/me", Subject: "id"}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	other := good
	other.Subject = "username"
	if good.Issuer() == other.Issuer() {
		t.Error("two ways to name people, one identity")
	}
	for name, change := range map[string]func(*oidc.OAuth){
		"plain http":             func(o *oidc.OAuth) { o.Token = "http://a.example/t" },
		"query":                  func(o *oidc.OAuth) { o.Authorize += "?client_id=other" },
		"no subject":             func(o *oidc.OAuth) { o.Subject = "" },
		"path":                   func(o *oidc.OAuth) { o.Email = "a..b" },
		"verified without email": func(o *oidc.OAuth) { o.Verified = "ok" },
		"scope":                  func(o *oidc.OAuth) { o.Scopes = []string{"a b"} },
	} {
		o := good
		change(&o)
		if o.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
