package web

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLabelTables(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"cells": {
			`a<table class="table"><thead><tr><th>Nom</th><th class="num"><a href="/x">Prix "net"</a></th><th><span class="sr-only">Actions</span></th></tr></thead><tbody><tr><td>x</td><td class="num">1 <b>2</b></td><td>go</td></tr></tbody></table>b`,
			`a<table class="table table-cards"><thead><tr><th>Nom</th><th class="num"><a href="/x">Prix "net"</a></th><th><span class="sr-only">Actions</span></th></tr></thead><tbody><tr><td>x</td><td class="num" data-label="Prix &#34;net&#34;">1 <b>2</b></td><td>go</td></tr></tbody></table>b`,
		},
		"colspan": {
			`<table class="table"><thead><tr><th>A</th><th>B</th><th>C</th></tr></thead><tr><td colspan="2">x</td><td>y</td></tr></table>`,
			`<table class="table table-cards"><thead><tr><th>A</th><th>B</th><th>C</th></tr></thead><tr><td colspan="2">x</td><td data-label="C">y</td></tr></table>`,
		},
		"figures": {`<table class="table table-num"><thead><tr><th>A</th></tr></thead></table>`, `<table class="table table-num"><thead><tr><th>A</th></tr></thead></table>`},
		"no head": {`<table class="table"><tbody><tr><td>x</td></tr></tbody></table>`, `<table class="table table-cards"><tbody><tr><td>x</td></tr></tbody></table>`},
		"fields": {
			`<table class="table table-form"><thead><tr><th>A</th></tr></thead><tr><td><input></td></tr></table>`,
			`<table class="table table-cards table-form"><thead><tr><th>A</th></tr></thead><tr><td data-label="A"><input></td></tr></table>`,
		},
		"logs": {`<table class="table log-table"><thead><tr><th>A</th></tr></thead></table>`, `<table class="table log-table"><thead><tr><th>A</th></tr></thead></table>`},
		"cut":  {`<table class="table"><thead>`, `<table class="table"><thead>`},
	} {
		if got := string(labelTables([]byte(c.in))); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, c.want)
		}
	}
}

// A phone reaches the whole menu, the account and the way out, and can put
// the console on its home screen, without a script.
func TestConsoleOnAPhone(t *testing.T) {
	s, st := demoServer(t)
	h := handler(t, s)
	res, body := get(t, h, "/facturation/clients")
	for _, want := range []string{`class="menu-check"`, `for="menu"`, `rel="manifest" href="/app.webmanifest" crossorigin="use-credentials"`, `rel="apple-touch-icon"`, `data-label="Source"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page without %s", want)
		}
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "manifest-src 'self'") {
		t.Errorf("CSP = %q", csp)
	}

	loginAs(t, st, h, "mobile", "admin") // from now on, pages ask for an account
	res, body = get(t, h, "/app.webmanifest")
	var m struct {
		Name, Display string
		Icons         []struct{ Src string }
	}
	if err := json.Unmarshal([]byte(body), &m); err != nil || res.StatusCode != 200 || m.Name != "Cairn" || m.Display != "standalone" || len(m.Icons) != 4 {
		t.Fatalf("manifest: %d %v %s", res.StatusCode, err, body)
	}
	for _, i := range m.Icons {
		if res, body := get(t, h, i.Src); res.StatusCode != 200 || !strings.HasPrefix(body, "\x89PNG") {
			t.Errorf("%s: %d", i.Src, res.StatusCode)
		}
	}
	if _, body := get(t, h, "/admin/app.webmanifest"); !strings.Contains(body, `"start_url":"/admin/"`) || !strings.Contains(body, `"src":"/admin/app/icone/192`) {
		t.Errorf("manifest under /admin: %s", body)
	}
	if res, _ := get(t, h, "/app/icone/7"); res.StatusCode != 404 {
		t.Errorf("unknown size: %d", res.StatusCode)
	}
}
