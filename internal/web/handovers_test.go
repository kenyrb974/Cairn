package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestHandovers(t *testing.T) {
	s, st, _, h := liveServer(t)
	ctx := t.Context()
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A service of the demo and two customers of its billing system.
	var sv core.Service
	var from, to core.Customer
	for _, x := range inv.Services {
		for _, c := range inv.Customers {
			if c.Ref.System != x.Ref.System || c.Ref.Instance != x.Ref.Instance {
				continue
			}
			if c.Email == x.CustomerEmail {
				sv, from = x, c
			} else {
				to = c
			}
		}
		if from.Ref.ID != "" && to.Ref.ID != "" {
			break
		}
	}
	if from.Ref.ID == "" || to.Ref.ID == "" {
		t.Fatalf("the demo has no such service: %+v %+v %+v", sv, from, to)
	}
	agree := func() tenant.Handover {
		t.Helper()
		if _, err := tenant.Offer(ctx, st, tenant.Handover{Service: sv.Ref.String(), Name: "mc", From: from.Ref.String(), FromName: "<b>Ana"}, s.Now()); err != nil {
			t.Fatal(err)
		}
		list, _ := st.Handovers(ctx, 1)
		q := list[0].Accept(tenant.Access{Customer: to.Ref.String()}, tenant.Account{ID: "b", Name: "Ben", Email: "ben@example.net"}, s.Now())
		for _, next := range []tenant.Handover{q, q.Confirm(s.Now())} {
			if ok, err := st.MoveHandover(ctx, next, list[0].State); err != nil || !ok {
				t.Fatalf("%v, %v", ok, err)
			}
			list[0] = next
		}
		return list[0]
	}
	compta, ops := loginAs(t, st, h, "compta"), loginAs(t, st, h, "ops")
	if _, body := compta.get("/"); strings.Contains(body, handoversPath) {
		t.Error("nothing to do, yet on the dashboard")
	}
	one := agree()
	if _, body := compta.get("/"); !strings.Contains(body, handoversPath) {
		t.Error("not on the dashboard")
	}
	if res, _ := ops.get(handoversPath); res.StatusCode != http.StatusForbidden {
		t.Errorf("ops reads it: %d", res.StatusCode)
	}
	if _, body := compta.get(handoversPath); !strings.Contains(body, "ben@example.net") || strings.Contains(body, "<b>Ana") || !strings.Contains(body, `name="sure"`) {
		t.Errorf("the page: %s", body)
	}
	done, refuse := handoversPath+"/"+one.ID+"/faite", handoversPath+"/"+one.ID+"/refuser"
	if res, _ := ops.post("/", done, url.Values{"sure": {"1"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("ops closes it: %d", res.StatusCode)
	}
	state := func(id string) tenant.Handover {
		q, err := st.Handover(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	// What Cairn checked, with one unpaid invoice then with none.
	checked := func(when string, invoices []finance.OpenInvoice, want string) {
		t.Helper()
		if err := st.SaveReceivables(ctx, finance.Receivables{Source: sv.Ref.System + ":" + sv.Ref.Instance, ReadAt: s.Now(), Invoices: invoices}); err != nil {
			t.Fatal(err)
		}
		if _, body := compta.get(handoversPath); !strings.Contains(body, want) {
			t.Errorf("%s: missing %q", when, want)
		}
	}
	if _, body := compta.get(handoversPath); !strings.Contains(body, "Cairn ne le sait pas") {
		t.Error("never read, and not said")
	}
	checked("unpaid", []finance.OpenInvoice{{Services: []string{sv.Ref.String()}, Amount: 100}}, "Il reste une facture impayée")
	checked("paid", []finance.OpenInvoice{{Services: []string{"clientxcms:main:other"}, Amount: 100}}, "Aucune facture impayée connue")
	// Neither an empty answer nor a service that has not moved.
	compta.post(handoversPath, refuse, url.Values{"answer": {" "}})
	compta.post(handoversPath, done, url.Values{})
	if q := state(one.ID); q.State != tenant.HandoverConfirmed {
		t.Fatalf("%+v", q)
	}
	compta.post(handoversPath, refuse, url.Values{"answer": {"Facture impayée"}})
	if q := state(one.ID); q.State != tenant.HandoverRefused || q.Answer != "Facture impayée" || q.ClosedBy != "compta" {
		t.Errorf("%+v", q)
	}
	if res, _ := compta.post(handoversPath, done, url.Values{"sure": {"1"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("closed twice: %d", res.StatusCode)
	}

	// The billing system now gives it to the other one: no box to tick.
	two := agree()
	for i := range inv.Services {
		if inv.Services[i].Ref == sv.Ref {
			inv.Services[i].CustomerID, inv.Services[i].CustomerEmail = to.Ref.ID, to.Email
		}
	}
	inv.CollectedAt = s.Now()
	if err := st.SaveInventory(ctx, inv); err != nil {
		t.Fatal(err)
	}
	if _, body := compta.get(handoversPath); !strings.Contains(body, "Déjà au nouveau client") || strings.Contains(body, `name="sure"`) {
		t.Error("the change is not seen")
	}
	compta.post(handoversPath, handoversPath+"/"+two.ID+"/faite", url.Values{})
	if q := state(two.ID); q.State != tenant.HandoverDone {
		t.Errorf("%+v", q)
	}
	events, err := st.ListAudit(ctx, store.AuditFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range events {
		seen[e.Action] = true
	}
	if !seen["handover.done"] || !seen["handover.refuse"] {
		t.Errorf("audit: %v", seen)
	}
}
