package web

import (
	"context"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/turn"
)

// TestClientActions: what the portal left is checked again, then done once.
func TestClientActions(t *testing.T) {
	s, st, f, _ := liveServer(t)
	s.RestartWatch, s.RestartSettle = 50*time.Millisecond, time.Millisecond
	s.Jobs = &jobs.Runner{Store: st, Lock: s.actionLock(), Keys: &turn.Keys{}, Now: s.Now, Logf: t.Logf}
	s.RegisterJobs()
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); s.Jobs.Loop(ctx) }()
	t.Cleanup(func() { stop(); <-ended })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const customer = "clientxcms:main:1"
	must(st.SavePortalSettings(ctx, tenant.Settings{Open: true, Restart: true}))
	access := func(id string, r tenant.Rights) {
		must(st.CreateClientAccess(ctx, tenant.Access{ID: id, Account: id, Customer: customer, Rights: r, CreatedAt: s.Now()}))
	}
	mine := tenant.ID("clientxcms:main:101")
	access("alice", tenant.OwnerRights())
	access("reader", tenant.Rights{AllServices: true, Sections: []string{tenant.SecServices}})
	access("other-service", tenant.Rights{Services: []string{"clientxcms:main:102"}, Sections: []string{tenant.SecRestart}})
	access("helper", tenant.Rights{Services: []string{"clientxcms:main:101"}, Sections: []string{tenant.SecRestart}})
	access("gone", tenant.OwnerRights())
	must(st.RevokeClientAccess(ctx, "gone", s.Now()))

	n := 0
	ask := func(change func(*tenant.Entry)) tenant.Entry {
		t.Helper()
		n++
		now := s.Now()
		e := tenant.Entry{ID: "e" + string(rune('0'+n)), Customer: customer, Form: tenant.ActionRestart, Account: "alice", Access: "alice", Service: mine,
			State: tenant.EntryWaiting, CreatedAt: now, ExpiresAt: now.Add(tenant.EntryTTL)}
		change(&e)
		must(st.SendEntry(ctx, e))
		must(s.takeClientActions(ctx, st))
		for range 500 {
			if e, _ = st.EntryByID(ctx, e.ID); e.State != tenant.EntryRunning {
				return e
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("still running: %+v", e)
		return e
	}
	who := func(id string) func(*tenant.Entry) {
		return func(e *tenant.Entry) { e.Account, e.Access = id, id }
	}
	for name, change := range map[string]func(*tenant.Entry){
		"cannot restart":         who("reader"),
		"another service":        who("other-service"),
		"revoked":                who("gone"),
		"unknown access":         who("nobody"),
		"access of someone else": func(e *tenant.Entry) { e.Account = "reader" },
		"another customer":       func(e *tenant.Entry) { e.Customer = "clientxcms:main:2" },
		"unknown action":         func(e *tenant.Entry) { e.Form = "server.delete" },
		"unknown service":        func(e *tenant.Entry) { e.Service = "x" },
	} {
		if e := ask(change); e.State != tenant.EntryFailed || e.Message != tenant.RestartRefused || len(f.calls) != 0 {
			t.Errorf("%s: %+v, calls %v", name, e, f.calls)
		}
	}
	n = 20
	if e := ask(who("helper")); e.State != tenant.EntryDone || e.Message != tenant.RestartSeen || len(f.calls) != 1 {
		t.Fatalf("allowed: %+v, calls %v", e, f.calls)
	}
	ev, _ := st.ListAudit(ctx, store.AuditFilter{Target: "pterodactyl:eu:11"})
	if len(ev) == 0 || ev[0].Actor != "client:helper" || ev[0].Step != store.StepDone {
		t.Errorf("audit: %+v", ev)
	}
	// The portal looks at the pause; the console does not take its word for it.
	if e := ask(func(*tenant.Entry) {}); e.Message != tenant.RestartRefused || len(f.calls) != 1 {
		t.Errorf("again at once: %+v, calls %v", e, f.calls)
	}
	// Never done twice, even if someone starts the operation again.
	if err := s.runClientAction(ctx, "e"+string(rune('0'+21)), func(string) {}); err == nil || len(f.calls) != 1 {
		t.Errorf("done twice: %v, calls %v", err, f.calls)
	}
	// Taken by a console that stopped: told to the customer, not done.
	old := tenant.Entry{ID: "cut", Customer: customer, Form: tenant.ActionRestart, Service: mine, State: tenant.EntryWaiting, CreatedAt: s.Now(), ExpiresAt: s.Now().Add(time.Hour)}
	must(st.SendEntry(ctx, old))
	_, err := st.TakeEntry(ctx, true, s.Now())
	must(err)
	must(st.InterruptEntries(ctx, true, s.Now()))
	if err := s.runClientAction(ctx, "cut", func(string) {}); err == nil || len(f.calls) != 1 {
		t.Errorf("after a stop: %v, calls %v", err, f.calls)
	}
}
