package extension

import (
	"slices"
	"testing"

	"github.com/kenyrb974/cairn/internal/oidc"
)

func TestIdentity(t *testing.T) {
	site := Identity{ID: "site", OAuth: &oidc.OAuth{Authorize: "{url}/oauth/authorize", Token: "{url}/oauth/token", Profile: "https://api.example/me", Subject: "id"}}
	if err := site.check(); err != nil || !site.NeedsURL() || !slices.Equal(site.Hosts(), []string{"{url}", "api.example"}) {
		t.Errorf("%v %v", err, site.Hosts())
	}
	full, err := site.At(" https://shop.example/client/ ")
	if err != nil || full.OAuth.Token != "https://shop.example/client/oauth/token" || full.OAuth.Profile != "https://api.example/me" {
		t.Errorf("%+v %v", full.OAuth, err)
	}
	if site.OAuth.Token != "{url}/oauth/token" {
		t.Error("the description itself changed")
	}
	for _, base := range []string{"", "shop.example", "https://a:b@shop.example", "https://shop.example/?a=1", "https://shop.example/#a"} {
		if _, err := site.At(base); err == nil {
			t.Errorf("%q accepted", base)
		}
	}
	for name, bad := range map[string]Identity{
		"nothing":       {},
		"both":          {Issuer: "https://a.example", OAuth: site.OAuth},
		"plain http":    {Issuer: "http://a.example"},
		"host suffix":   {Issuer: "{url}.evil.example"},
		"in the middle": {Issuer: "https://a.example/{url}"},
		"password":      {Issuer: "https://a:b@a.example"},
	} {
		if bad.check() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := (Identity{Issuer: "{url}"}).check(); err != nil {
		t.Error(err)
	}
}
