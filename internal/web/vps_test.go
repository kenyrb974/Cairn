package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

const vpsRef, infraRef = "proxmox:pve:200", "proxmox:pve:100"

// vpsOperator adds the hypervisor of the demo and follows the links made in
// the console, as a real collection does.
type vpsOperator struct {
	fakeOperator
	s *Server
}

func (o vpsOperator) Collect(ctx context.Context) *core.Inventory {
	inv := o.fakeOperator.Collect(ctx)
	for i := range inv.VMs {
		inv.VMs[i].Restart = true
	}
	if o.s.Settings != nil {
		inv.VMLinks = core.LinkVMs(inv, o.s.Settings.State().Links)
	}
	return inv
}

func (o vpsOperator) CollectServices(ctx context.Context) *core.Inventory { return o.Collect(ctx) }

func (o vpsOperator) Adapter(name string) (any, bool) {
	if name == "pve" {
		return fakeHypervisor{o.f}, true
	}
	return o.fakeOperator.Adapter(name)
}

type fakeHypervisor struct{ f *fakeSources }

func (h fakeHypervisor) Server(_ context.Context, id string) (core.Server, error) {
	if id != "200" {
		return core.Server{}, errors.New("no")
	}
	return core.Server{Ref: ref("proxmox", "pve", id), Name: "backup"}, nil
}
func (h fakeHypervisor) PowerState(ctx context.Context, s core.Server) (core.PowerState, error) {
	return fakePanel(h).PowerState(ctx, s)
}
func (h fakeHypervisor) Restart(ctx context.Context, s core.Server) error {
	return fakePanel(h).Restart(ctx, s)
}

func TestVPS(t *testing.T) {
	s, st, f, h := liveServer(t)
	withConsoleSettings(t, s, st)
	s.Operator = vpsOperator{fakeOperator{f}, s}
	s.RestartWatch, s.RestartSettle = 50*time.Millisecond, time.Millisecond
	admin := &browser{t: t, h: h}
	admin.login("keny", testPassword)
	refresh := func() {
		t.Helper()
		if err := st.SaveInventory(context.Background(), s.Operator.Collect(context.Background())); err != nil {
			t.Fatal(err)
		}
	}
	refresh()

	// A machine that is no VPS is never restarted from here.
	infra, vps := "/infra/nodes/"+url.PathEscape(infraRef), "/infra/nodes/"+url.PathEscape(vpsRef)
	for _, p := range []string{infra, vps} {
		if _, body := admin.get(p); strings.Contains(body, "/redemarrer") {
			t.Errorf("restart offered on %s", p)
		}
	}
	if res, _ := admin.get("/infra/serveurs/" + url.PathEscape(infraRef) + "/redemarrer"); res.StatusCode != http.StatusNotFound {
		t.Errorf("a machine that is no VPS: %d", res.StatusCode)
	}

	// The form offers the machines without a node of a panel, nor template.
	svc := servicesPath + "/clientxcms:main:104"
	_, body := admin.get(svc)
	if !strings.Contains(body, `value="`+vpsRef+`"`) || strings.Contains(body, `value="`+infraRef+`"`) || strings.Contains(body, `value="proxmox:pve:9000"`) {
		t.Fatal("wrong machines in the form")
	}
	admin.post(svc, svc+"/lien", url.Values{"server": {infraRef}})
	if len(s.Settings.State().Links) != 0 {
		t.Fatal("linked to a machine of the host")
	}
	admin.post(svc, svc+"/lien", url.Values{"server": {vpsRef}})
	if s.Settings.State().Links["clientxcms:main:104"] != vpsRef {
		t.Fatalf("links: %v", s.Settings.State().Links)
	}
	refresh()
	if _, body = admin.get(svc); !strings.Contains(body, vps) || strings.Contains(body, svc+"/suspendre") || strings.Contains(body, "Aucun lien") {
		t.Error("the page of the service does not lead to its VPS, or offers to suspend it")
	}
	if _, body = admin.get(servicesPath + "/clientxcms:main:106"); strings.Contains(body, `value="`+vpsRef+`"`) {
		t.Error("a VPS already taken is offered")
	}

	// Restarted by the team.
	form := "/infra/serveurs/" + url.PathEscape(vpsRef) + "/redemarrer"
	if _, body = admin.get(vps); !strings.Contains(body, form) {
		t.Error("no restart button on the page of the VPS")
	}
	if res, _ := admin.post(form, form, url.Values{"confirm": {"200"}}); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != vps {
		t.Errorf("restart: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if len(f.calls) != 1 || f.calls[0] != "restart 200" {
		t.Fatalf("calls: %v", f.calls)
	}

	// Restarted by its customer, and by nobody else.
	ctx := t.Context()
	if err := st.SavePortalSettings(ctx, tenant.Settings{Open: true, Restart: true}); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	ask := func(id, customer string) tenant.Entry {
		t.Helper()
		now := s.Now()
		if err := errors.Join(st.CreateClientAccess(ctx, tenant.Access{ID: id, Account: id, Customer: customer, Rights: tenant.OwnerRights(), CreatedAt: now}),
			st.SendEntry(ctx, tenant.Entry{ID: id, Customer: customer, Form: tenant.ActionRestart, Account: id, Access: id, Service: tenant.ID("clientxcms:main:104"),
				State: tenant.EntryWaiting, CreatedAt: now, ExpiresAt: now.Add(tenant.EntryTTL)})); err != nil {
			t.Fatal(err)
		}
		if _, err := st.TakeEntry(ctx, true, now); err != nil {
			t.Fatal(err)
		}
		_ = s.runClientAction(ctx, id, func(string) {})
		e, err := st.EntryByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	if e := ask("alice", "clientxcms:main:1"); e.State != tenant.EntryFailed || len(f.calls) != 0 {
		t.Errorf("someone else: %+v, calls %v", e, f.calls)
	}
	if e := ask("david", "clientxcms:main:4"); e.State != tenant.EntryDone || len(f.calls) != 1 || f.calls[0] != "restart 200" {
		t.Errorf("its customer: %+v, calls %v", e, f.calls)
	}
	if ev, _ := st.ListAudit(ctx, store.AuditFilter{Target: vpsRef}); len(ev) == 0 || ev[0].Actor != "client:david" {
		t.Errorf("audit: %+v", ev)
	}
}
