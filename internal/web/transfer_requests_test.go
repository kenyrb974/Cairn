package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/transfer"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestCustomerRequests(t *testing.T) {
	s, st, p, _, to, wait := moveServer(t)
	p.files["away"], p.power["away"] = map[string]string{"a": "theirs"}, "offline"
	s.AccountBox, s.PortalBox = &secret.Box{Env: strings.Repeat("k", 40)}, &secret.Box{Env: strings.Repeat("p", 40)}
	var opened atomic.Pointer[transfer.Outside] // the copy opens it too, while the test reads
	s.Outside = func(o transfer.Outside) (core.Source, string, error) {
		opened.Store(&o)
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
	// The link of a service is not lost because its panel is silent.
	kept := &core.Inventory{Kept: &core.Kept{Links: []core.Link{{Service: core.SourceRef{System: "clientxcms", Instance: "main", ID: "1"}, Server: to.Ref, Method: core.LinkExternalID}}}}
	q := tenant.Request{Service: "clientxcms:main:1"}
	if row := s.requestRow(kept, q); !row.Silent || row.Target != "" {
		t.Errorf("silent panel: %+v", row)
	}
	if row := s.requestRow(&core.Inventory{}, q); row.Silent {
		t.Error("no link, yet called silent")
	}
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
	if q, _ := st.ClientRequest(ctx, "one"); q.State != tenant.RequestAccepted || q.Access != "" || opened.Load().Key != "k3y" || !strings.Contains(opened.Load().Address, "panel.example.net") {
		t.Errorf("%+v, %+v", q, *opened.Load())
	}
	told, err := s.tellTransfers(ctx)
	if err != nil || len(told.Transfers) != 1 || len(told.Requests) != 1 {
		t.Fatalf("%+v, %v", told, err)
	}
	if x, q := told.Transfers[0], told.Requests[0]; x.Request != "one" || !x.External || x.State != protocol.TransferReady || q.ID != "one" || q.State != tenant.RequestAccepted || q.Service != "clientxcms:main:1" || q.Customer != "clientxcms:main:1" {
		t.Errorf("%+v", told)
	}
	if raw, _ := json.Marshal(told); strings.Contains(string(raw), "example.net") || strings.Contains(string(raw), "k3y") || strings.Contains(string(raw), "vite") {
		t.Errorf("told too much: %s", raw)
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

	// By SFTP: the fingerprint a customer did not give is compared here.
	var show string
	open := s.Outside
	s.Outside = func(o transfer.Outside) (core.Source, string, error) {
		if o.HostKey != "SHA256:good" {
			return nil, "", &transfer.HostKeyError{Shown: "SHA256:good", Expected: o.HostKey}
		}
		src, name, err := open(o)
		return struct{ core.Source }{src}, name, err // files, and no settings
	}
	for id, given := range map[string]string{"sftp": "", "sftp-bad": "SHA256:bad", "sftp-good": "SHA256:good"} {
		q := tenant.Request{ID: id, Customer: "clientxcms:main:" + id, Service: "clientxcms:main:1", Name: "mc", From: "SFTP · files.example.net"}
		var err error
		if q.Access, err = s.PortalBox.Seal(`{"address":"sftp://me@files.example.net","key":"k3y","ssh_key":"pr1v","folder":"srv/mc","host_key":"`+given+`"}`, q.AccessContext()); err != nil {
			t.Fatal(err)
		}
		if err := tenant.SendRequest(ctx, st, q, s.Now()); err != nil {
			t.Fatal(err)
		}
		_, show = ops.get(importPath + "?demande=" + id)
		if strings.Contains(show, `name="host_key"`) != (given == "") || !strings.Contains(show, `value="srv/mc"`) || strings.Contains(show, "k3y") || strings.Contains(show, "pr1v") {
			t.Errorf("%s: the page of a request by SFTP", id)
		}
		f := url.Values{"demande": {id}, "folder": {"srv/mc"}, "host_key": {"SHA256:good"}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID},
			"variables": {"1"}, "schedules": {"1"}, "databases": {"1"}} // ticked by default
		if given == "" {
			f.Del("host_key")
			res, body := ops.post(importPath+"?demande="+id, importPath, f)
			if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `name="host_key" value="SHA256:good"`) || strings.Contains(body, "me@files") {
				t.Errorf("the fingerprint to compare: %d", res.StatusCode)
			}
			f.Set("host_key", "SHA256:good")
		}
		res, body := ops.post(importPath+"?demande="+id, importPath, f)
		if given == "SHA256:bad" { // what we type never replaces what they gave
			if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "autre empreinte") {
				t.Errorf("a wrong fingerprint: %d", res.StatusCode)
			}
			continue
		}
		if o := opened.Load(); res.StatusCode != http.StatusSeeOther || o.SSHKey != "pr1v" || o.Folder != "srv/mc" {
			t.Fatalf("%s: %d, %+v", id, res.StatusCode, *o)
		}
		page = res.Header.Get("Location")
		wait(page)
		if x, _ := st.Transfers(ctx, 1); x[0].State != store.TransferReady {
			t.Errorf("%s: %+v", id, x[0])
		}
		ops.post(page, page+"/garder", url.Values{})
	}
	s.Outside = open

	ask("three")
	ops.post(importPath+"?demande=three", transfersPath+"/demandes/three/refuser", url.Values{"answer": {"Trop gros."}})
	if q, _ := st.ClientRequest(ctx, "three"); q.State != tenant.RequestRefused || q.Answer != "Trop gros." || q.Access != "" {
		t.Errorf("%+v", q)
	}
	if res, _ := ops.get(importPath + "?demande=three"); res.StatusCode != http.StatusNotFound {
		t.Errorf("answered twice: %d", res.StatusCode)
	}
}
