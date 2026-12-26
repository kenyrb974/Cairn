package web

import (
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

func TestCustomerRequests(t *testing.T) {
	s, st, p, _, to, wait := moveServer(t)
	p.files["away"], p.power["away"] = map[string]string{"a": "theirs"}, "offline"
	s.AccountBox, s.PortalBox = &secret.Box{Env: strings.Repeat("k", 40)}, &secret.Box{Env: strings.Repeat("p", 40)}
	var opened transfer.Outside
	s.Outside = func(o transfer.Outside) (core.Source, string, error) {
		opened = o
		return &movePlace{p, "away"}, "panel.example.net · away", nil
	}
	ctx := t.Context()
	ask := func(id string) tenant.Request {
		t.Helper()
		q := tenant.Request{ID: id, Customer: "clientxcms:main:1", Service: "clientxcms:main:1", Name: "mc", From: "panel.example.net", Note: "<b>vite</b>"}
		var err error
		if q.Access, err = s.PortalBox.Seal(`{"address":"https://panel.example.net/server/1a2b3c4d","key":"k3y"}`, q.AccessContext()); err != nil {
			t.Fatal(err)
		}
		if err := tenant.SendRequest(ctx, st, q, s.Now()); err != nil {
			t.Fatal(err)
		}
		return q
	}
	h := handler(t, s)
	ops, compta := loginAs(t, st, h, "ops"), loginAs(t, st, h, "compta")
	if _, body := ops.get(transfersPath); strings.Contains(body, "Demandes des clients") {
		t.Error("no request, yet shown")
	}
	ask("one")
	if _, body := ops.get(transfersPath); !strings.Contains(body, "?demande=one") {
		t.Error("the request is not shown")
	}
	if _, body := ops.get("/"); !strings.Contains(body, "Demandes de clients") {
		t.Error("not on the dashboard")
	}
	form := importPath + "?demande=one"
	if _, body := ops.get(form); strings.Contains(body, "k3y") || strings.Contains(body, "1a2b3c4d\"") && !strings.Contains(body, "placeholder") || strings.Contains(body, `name="key"`) || strings.Contains(body, "<b>vite") || !strings.Contains(body, "vite") {
		t.Error("the page of a request")
	}
	if res, _ := ops.get(importPath + "?demande=nope"); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown request: %d", res.StatusCode)
	}
	refuse := transfersPath + "/demandes/one/refuser"
	if res, _ := compta.post("/", refuse, url.Values{"answer": {"non"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("compta refuses: %d", res.StatusCode)
	}
	ops.post(form, refuse, url.Values{"answer": {" "}})
	if q, _ := st.ClientRequest(ctx, "one"); q.State != tenant.RequestWaiting {
		t.Error("refused without an answer")
	}
	start := func(id string) string {
		t.Helper()
		// What is typed never replaces what the customer gave.
		res, _ := ops.post(importPath+"?demande="+id, importPath, url.Values{"demande": {id}, "address": {"https://evil.example.net/x.zip"}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}})
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("start: %d", res.StatusCode)
		}
		wait(res.Header.Get("Location"))
		return res.Header.Get("Location")
	}
	page := start("one")
	if q, _ := st.ClientRequest(ctx, "one"); q.State != tenant.RequestAccepted || q.Access != "" || opened.Key != "k3y" || !strings.Contains(opened.Address, "panel.example.net") {
		t.Errorf("%+v, %+v", q, opened)
	}
	ops.post(page, page+"/garder", url.Values{})
	if q, _ := st.ClientRequest(ctx, "one"); q.State != tenant.RequestDone {
		t.Errorf("%+v", q)
	}

	ask("two")
	page = start("two")
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)
	if q, _ := st.ClientRequest(ctx, "two"); q.State != tenant.RequestFailed {
		t.Errorf("%+v", q)
	}
	if x, _ := st.Transfers(ctx, 1); x[0].State != store.TransferReturned {
		t.Errorf("%+v", x[0])
	}

	ask("three")
	ops.post(importPath+"?demande=three", transfersPath+"/demandes/three/refuser", url.Values{"answer": {"Trop gros."}})
	if q, _ := st.ClientRequest(ctx, "three"); q.State != tenant.RequestRefused || q.Answer != "Trop gros." || q.Access != "" {
		t.Errorf("%+v", q)
	}
	if res, _ := ops.get(importPath + "?demande=three"); res.StatusCode != http.StatusNotFound {
		t.Errorf("answered twice: %d", res.StatusCode)
	}
}
