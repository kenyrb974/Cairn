package overdue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/turn"
)

var now = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

type world struct {
	status    map[string]core.ServiceStatus
	suspended map[string]bool
	propagate bool // billing suspend also suspends the panel server
	link      map[string]string
	writes    []string
	due       map[string]time.Time // what the billing system says now
	down      bool
}

type billing struct{ w *world }
type panel struct{ w *world }

func (b billing) Suspend(_ context.Context, id string) error {
	b.w.writes = append(b.w.writes, "billing suspend "+id)
	b.w.status[id] = core.StatusSuspended
	if b.w.propagate {
		b.w.suspended[b.w.link[id]] = true
	}
	return nil
}
func (b billing) Unsuspend(context.Context, string) error { panic("unexpected unsuspend") }
func (b billing) Service(_ context.Context, id string) (core.Service, error) {
	if b.w.down {
		return core.Service{}, errors.New("timeout")
	}
	return core.Service{Ref: core.SourceRef{System: "clientxcms", Instance: "main", ID: id}, Status: b.w.status[id], DueDate: b.w.due[id]}, nil
}
func (p panel) Suspend(_ context.Context, id string) error {
	p.w.writes = append(p.w.writes, "panel suspend "+id)
	p.w.suspended[id] = true
	return nil
}
func (p panel) Unsuspend(context.Context, string) error { panic("unexpected unsuspend") }
func (p panel) Server(_ context.Context, id string) (core.Server, error) {
	return core.Server{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: id}, Suspended: p.w.suspended[id]}, nil
}

// fixture builds n overdue services (due 10+i days ago), each linked to a
// server, plus a few that must never be candidates.
func fixture(n int) (*core.Inventory, *world) {
	w := &world{status: map[string]core.ServiceStatus{}, suspended: map[string]bool{}, link: map[string]string{}, due: map[string]time.Time{}, propagate: true}
	inv := &core.Inventory{Sources: []core.SourceInfo{
		{Name: "main", System: "clientxcms", Kind: core.KindBilling, OK: true},
		{Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: true},
	}}
	add := func(id string, st core.ServiceStatus, due time.Time, email, product string, linked bool) {
		ref := core.SourceRef{System: "clientxcms", Instance: "main", ID: id}
		inv.Services = append(inv.Services, core.Service{Ref: ref, Name: "svc " + id, Status: st, DueDate: due, CustomerEmail: email, Product: product})
		w.status[id], w.due[id] = st, due
		if linked {
			srv := core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "s" + id}
			inv.Servers = append(inv.Servers, core.Server{Ref: srv, Name: "srv " + id})
			inv.Links = append(inv.Links, core.Link{Service: ref, Server: srv, Method: core.LinkExternalID})
			w.link[id] = "s" + id
		}
	}
	for i := 0; i < n; i++ {
		add(fmt.Sprint(100+i), core.StatusActive, now.AddDate(0, 0, -10-i), "c@example.com", "Minecraft", true)
	}
	add("200", core.StatusActive, now.AddDate(0, 0, -3), "c@example.com", "Minecraft", true)     // within grace
	add("201", core.StatusSuspended, now.AddDate(0, 0, -30), "c@example.com", "Minecraft", true) // already suspended
	add("202", core.StatusActive, time.Time{}, "c@example.com", "Minecraft", true)               // no due date
	add("203", core.StatusPending, now.AddDate(0, 0, -30), "c@example.com", "Minecraft", true)   // pending
	return inv, w
}

func runner(w *world, st store.Store) *Runner {
	return &Runner{Store: st, Actor: "cairn:overdue", Now: func() time.Time { return now },
		Resolve: func(name string) (any, bool) {
			switch name {
			case "main":
				return billing{w}, true
			case "eu":
				return panel{w}, true
			}
			return nil, false
		}}
}

func TestSelect(t *testing.T) {
	inv, _ := fixture(3)
	inv.Services[0].CustomerEmail = "VIP@example.com"
	p := Policy{GraceDays: 7, ExcludeCustomers: []string{"vip@example.com"}, ExcludeProducts: []string{"lifetime"}}
	cands, ex := Select(inv, p, now)
	if len(cands) != 2 || cands[0].Service.Ref.ID != "102" || cands[0].DaysOverdue != 12 || cands[1].Service.Ref.ID != "101" {
		t.Fatalf("candidates = %+v", cands)
	}
	if len(ex) != 1 || ex[0].Service.ID != "100" || ex[0].Reason != "client exclu" {
		t.Fatalf("excluded = %+v", ex)
	}

	// A billing source that failed is never evaluated.
	inv.Sources[0].OK = false
	if cands, _ := Select(inv, p, now); len(cands) != 0 {
		t.Fatalf("failed source gave candidates: %+v", cands)
	}
}

func TestSimulationWritesNothing(t *testing.T) {
	inv, w := fixture(3)
	st := memory.New()
	res, err := runner(w, st).Run(context.Background(), inv, Policy{})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.writes) != 0 {
		t.Fatalf("simulation wrote: %v", w.writes)
	}
	if res.Count(WouldSuspend) != 3 || res.Apply {
		t.Fatalf("result: %s", res.Summary())
	}
	if ev, _ := st.ListAudit(context.Background(), store.AuditFilter{}); len(ev) != 0 {
		t.Fatalf("simulation audited: %+v", ev)
	}
	var b bytes.Buffer
	res.WriteText(&b, time.UTC)
	if !strings.Contains(b.String(), "Mode simulation") || !strings.Contains(b.String(), "clientxcms:main:102") {
		t.Fatal(b.String())
	}
}

func TestApplyRespectsCap(t *testing.T) {
	inv, w := fixture(4)
	st := memory.New()
	res, err := runner(w, st).Run(context.Background(), inv, Policy{Apply: true, MaxPerRun: 2})
	if err != nil {
		t.Fatal(err)
	}
	if res.Count(Suspended) != 2 || res.Count(Deferred) != 2 {
		t.Fatalf("result: %s", res.Summary())
	}
	// Oldest first: 103 then 102.
	if strings.Join(w.writes, ",") != "billing suspend 103,billing suspend 102" {
		t.Fatalf("writes: %v", w.writes)
	}
	ev, _ := st.ListAudit(context.Background(), store.AuditFilter{})
	var run, suspend int
	for _, e := range ev {
		if e.Actor != "cairn:overdue" {
			t.Fatalf("actor: %+v", e)
		}
		switch e.Action {
		case "overdue.run":
			run++
		case "suspend":
			suspend++
		}
	}
	if run != 2 || suspend != 4 { // run intent+done, 2 x (intent+done)
		t.Fatalf("audit: run=%d suspend=%d %+v", run, suspend, ev)
	}
}

func TestCircuitBreaker(t *testing.T) {
	inv, w := fixture(6)
	res, err := runner(w, memory.New()).Run(context.Background(), inv, Policy{Apply: true, MaxPerRun: 2, AbortAbove: 5})
	if err != nil {
		t.Fatal(err)
	}
	if res.Aborted == "" || len(w.writes) != 0 || res.Count(Deferred) != 6 {
		t.Fatalf("breaker did not stop: %s %v", res.Summary(), w.writes)
	}
}

func TestPanelDidNotFollow(t *testing.T) {
	inv, w := fixture(1)
	w.propagate = false
	res, err := runner(w, memory.New()).Run(context.Background(), inv, Policy{Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Count(BillingOnly) != 1 || len(w.writes) != 1 {
		t.Fatalf("without panel_fallback: %s %v", res.Summary(), w.writes)
	}

	inv, w = fixture(1)
	w.propagate = false
	res, _ = runner(w, memory.New()).Run(context.Background(), inv, Policy{Apply: true, PanelFallback: true})
	if res.Count(Suspended) != 1 || strings.Join(w.writes, ",") != "billing suspend 100,panel suspend s100" {
		t.Fatalf("with panel_fallback: %s %v", res.Summary(), w.writes)
	}
}

func TestUnlinkedIsSkippedAndDoesNotUseTheCap(t *testing.T) {
	inv, w := fixture(2)
	inv.Links = inv.Links[1:] // service 100 loses its link
	res, _ := runner(w, memory.New()).Run(context.Background(), inv, Policy{Apply: true, MaxPerRun: 1})
	if res.Count(Skipped) != 1 || res.Count(Suspended) != 1 || w.writes[0] != "billing suspend 101" {
		t.Fatalf("%s %v", res.Summary(), w.writes)
	}
}

type failingAudit struct{ *memory.Store }

func (failingAudit) AppendAudit(context.Context, store.AuditEvent) error {
	return fmt.Errorf("mongo down")
}

func TestNoAuditNoAction(t *testing.T) {
	inv, w := fixture(2)
	if _, err := runner(w, failingAudit{memory.New()}).Run(context.Background(), inv, Policy{Apply: true}); err == nil || len(w.writes) != 0 {
		t.Fatalf("err=%v writes=%v", err, w.writes)
	}
}

func TestValidate(t *testing.T) {
	for _, p := range []Policy{
		{GraceDays: -1, MaxPerRun: 5, AbortAbove: 20},
		{GraceDays: 7, MaxPerRun: 500, AbortAbove: 600},
		{GraceDays: 7, MaxPerRun: 10, AbortAbove: 5},
		{GraceDays: 7, MaxPerRun: 5, AbortAbove: 20, MaxDaysOverdue: 3},
	} {
		if err := p.Validate(); err == nil {
			t.Errorf("accepted %+v", p)
		}
	}
	p := Policy{}
	p.Defaults()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}

// A service typed in the console is never suspended, whatever its due date
// and even linked to a real server.
func TestTypedServiceIsNeverSelected(t *testing.T) {
	inv, _ := fixture(0)
	inv.Servers = append(inv.Servers, core.Server{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "900"}})
	inv = core.WithManual(inv, core.Manual{Services: []core.Service{{Ref: core.ManualRef("a"), Name: "a", Status: core.StatusActive,
		DueDate: now.AddDate(0, -2, 0), HostRef: "pterodactyl:eu:900"}}})
	cands, _ := Select(inv, Policy{}, now)
	for _, c := range cands {
		if c.Service.Ref.Manual() {
			t.Errorf("selected: %+v", c)
		}
	}
}

func TestServerInUseWaitsForTheNextRun(t *testing.T) {
	inv, w := fixture(1)
	r := runner(w, memory.New())
	k := &turn.Keys{}
	held, _ := k.Take(context.Background(), inv.Servers[0].Ref.String())
	r.Take = k.Take
	res, err := r.Run(context.Background(), inv, Policy{Apply: true, MaxPerRun: 2})
	if err != nil || res.Count(Skipped) != 1 || res.Count(Failed) != 0 || len(w.writes) != 0 {
		t.Fatalf("%v, %s, writes %v", err, res.Summary(), w.writes)
	}
	held()
	if res, err = r.Run(context.Background(), inv, Policy{Apply: true, MaxPerRun: 2}); err != nil || res.Count(Suspended) != 1 {
		t.Fatalf("%v, %s", err, res.Summary())
	}
}

// What an extension says is never enough to suspend with nobody looking.
func TestExtensionServicesAreLeftToPeople(t *testing.T) {
	inv, _ := fixture(1)
	inv.Sources = append(inv.Sources, core.SourceInfo{Name: "com.example.x/billing", System: core.SystemExtension, Kind: core.KindBilling, OK: true})
	s := inv.Services[0]
	s.Ref = core.SourceRef{System: core.SystemExtension, Instance: "com.example.x/billing", ID: "1"}
	inv.Services = []core.Service{s}
	p := Policy{Sources: []string{"com.example.x/billing"}}
	p.Defaults()
	if c, ex := Select(inv, p, now); len(c) != 0 || len(ex) != 1 {
		t.Errorf("%+v %+v", c, ex)
	}
}

// The inventory may be hours old: a customer who paid since is left alone.
func TestPaidSinceTheLastReading(t *testing.T) {
	inv, w := fixture(3) // 102 is the oldest, then 101, then 100
	w.due["102"] = now.AddDate(0, 1, 0)
	w.status["101"] = core.StatusCancelled
	res, err := runner(w, memory.New()).Run(context.Background(), inv, Policy{Apply: true, MaxPerRun: 1})
	if err != nil || res.Count(Skipped) != 2 || res.Count(Suspended) != 1 || strings.Join(w.writes, ",") != "billing suspend 100" {
		t.Fatalf("%v, %s, writes %v", err, res.Summary(), w.writes)
	}

	inv, w = fixture(2)
	w.down = true
	res, err = runner(w, memory.New()).Run(context.Background(), inv, Policy{Apply: true})
	if err != nil || res.Count(Failed) != 1 || res.Count(Deferred) != 1 || len(w.writes) != 0 {
		t.Fatalf("billing unreadable: %v, %s, writes %v", err, res.Summary(), w.writes)
	}
}
