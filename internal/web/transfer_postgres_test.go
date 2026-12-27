package web

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/transfer"
)

func TestTransferCopiesPostgres(t *testing.T) {
	s, ops, p, from, to, wait, last := setupServer(t)
	d := &databasePanel{closed: map[string]error{}, broken: map[string]error{}, filled: map[string]string{}, list: map[string][]core.Database{}}
	p.data, s.Copier = d, d
	const form = transfersPath + "/nouveau"
	if _, body := ops.get(form + "?source=" + url.QueryEscape(from.Ref.String()) + "&target=" + url.QueryEscape(to.Ref.String())); !strings.Contains(body, `name="pg_to"`) {
		t.Error("not offered")
	}
	full := url.Values{"source": {from.Ref.String()}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID},
		"pg_from": {"postgres://me@db.lan/shop"}, "pg_from_password": {"fr-m.pw"}, "pg_to": {"postgres://new@db.lan/shop2"}, "pg_to_password": {"t-o.pw"}}
	send := func(key, value string) (*http.Response, string) {
		f := maps.Clone(full)
		if key != "" {
			f[key] = []string{value}
		}
		return ops.post(form, form, f)
	}
	for _, c := range [][3]string{{"pg_from", "db.lan/shop", "postgres://"}, {"pg_from", "", "postgres://"}, {"pg_from", "postgres://me:fr-m.pw@db.lan/shop", "postgres://"}, {"pg_to_password", "", "postgres://"}, {"pg_to", "postgres://x@DB.lan:5432/shop", "la même base"}} {
		if res, body := send(c[0], c[1]); res.StatusCode != 422 || !strings.Contains(body, c[2]) || strings.Contains(body, "fr-m.pw") || strings.Contains(body, "t-o.pw") {
			t.Errorf("%s=%s: %d", c[0], c[1], res.StatusCode)
		}
	}
	d.taken = "shop2"
	if res, body := send("", ""); res.StatusCode != 422 || !strings.Contains(body, "pas vide") || !strings.Contains(body, `value="postgres://me@db.lan/shop"`) {
		t.Errorf("a target that holds something: %d", res.StatusCode)
	}
	d.taken = ""
	start := func() string {
		t.Helper()
		res, _ := send("", "")
		page := res.Header.Get("Location")
		if page == "" {
			t.Fatalf("start: %d", res.StatusCode)
		}
		wait(page)
		return page
	}
	page := start()
	x := last()
	if x.State != store.TransferReady || !x.Postgres.Done || len(x.Report.Copied) != 1 || x.Report.Copied[0].Rows != 1234 || x.Report.Copied[0].Host != "db.lan:5432" || x.Report.Alone() != 0 || len(x.Left) != 1 || !secret.Sealed(x.Access) || d.last.Public {
		t.Fatalf("%+v, %+v, %+v", x, x.Postgres, x.Report)
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)
	if x := last(); x.State != store.TransferReturned || x.Access != "" || len(x.Left) != 1 || !strings.Contains(x.Left[0].Name, "shop2") {
		t.Errorf("%+v", x)
	}

	// One that fails is told, and the files are good.
	d.broken["shop"] = errors.New("table y : odd")
	page = start()
	if x := last(); x.State != store.TransferReady || x.Postgres.Done || len(x.Report.Copied) != 0 || x.Report.Alone() != 1 || len(x.Left) != 1 || !strings.Contains(x.Left[0].Why, "odd") {
		t.Errorf("%+v, %+v", x, x.Report)
	}
	ops.post(page, page+"/garder", url.Values{})
	if x := last(); x.State != store.TransferAccepted || x.Access != "" {
		t.Errorf("%+v", x)
	}
}

// A customer says where theirs is; we give the empty one.
func TestRequestPostgres(t *testing.T) {
	s, st, p, _, to, wait := moveServer(t)
	p.files["away"], p.power["away"] = map[string]string{"a": "theirs"}, "offline"
	d := &databasePanel{filled: map[string]string{}, list: map[string][]core.Database{}}
	p.data, s.Copier = d, d
	s.AccountBox, s.PortalBox = &secret.Box{Env: strings.Repeat("k", 40)}, &secret.Box{Env: strings.Repeat("p", 40)}
	s.Outside = func(transfer.Outside) (core.Source, string, error) { return &movePlace{p, "away"}, "away", nil }
	q := tenant.Request{ID: "one", Customer: "clientxcms:main:1", Service: "clientxcms:main:1", Name: "mc", From: "panel.example.net"}
	var err error
	if q.Access, err = s.PortalBox.Seal(`{"address":"https://panel.example.net/server/1a2b3c4d","key":"k3y","postgres":{"from":{"Name":"shop","Host":"sql.example.net","Port":5432,"User":"me","Password":"fr-m.pw","Postgres":true}}}`, q.AccessContext()); err != nil {
		t.Fatal(err)
	}
	if err := tenant.SendRequest(context.Background(), st, q, s.Now()); err != nil {
		t.Fatal(err)
	}
	ops := loginAs(t, st, handler(t, s), "ops")
	form := importPath + "?demande=one"
	if _, body := ops.get(form); !strings.Contains(body, ">shop<") || strings.Contains(body, `name="pg_from"`) || strings.Contains(body, "fr-m.pw") {
		t.Error("the page of the request")
	}
	res, _ := ops.post(form, importPath, url.Values{"demande": {"one"}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}, "pg_from": {"postgres://evil@db.lan/x"}, "pg_from_password": {"x"}, "pg_to": {"postgres://new@db.lan/shop2"}, "pg_to_password": {"t-o.pw"}})
	page := res.Header.Get("Location")
	if page == "" {
		t.Fatal(res.StatusCode)
	}
	if d.last.Name != "shop" || d.last.Password != "fr-m.pw" || !d.last.Public {
		t.Errorf("%+v", d.last)
	}
	wait(page)
	if x, _ := st.Transfers(t.Context(), 1); !x[0].Postgres.Done || x[0].Report.Copied[0].From != "shop" {
		t.Errorf("%+v", x[0])
	}
}
