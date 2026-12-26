package web

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/portal"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// demoPortal serves the customer portal next to the demo console, as Alice
// (account holder), her collaborator and another customer see it.
func demoPortal(t *testing.T, s *Server, st *memory.Store, addr string) {
	ctx, now := context.Background(), time.Now().UTC()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	s.PortalBox = &secret.Box{Env: strings.Repeat("demo", 10)}
	title := cmp.Or(s.Distribution.Look().Name, "Hébergeur démo")
	must(st.SavePortalSettings(ctx, tenant.Settings{Open: true, Title: title, PublicURL: "http://" + addr, Support: "aide@example.net", Handovers: true, Restart: true,
		Panels: []tenant.Panel{{Source: "pterodactyl:eu", URL: "https://panel.example.com"}}}))
	hash, err := store.HashPassword("demo-cairn-2026")
	must(err)
	for _, a := range []struct {
		id, name, customer, parent string
		rights                     tenant.Rights
	}{
		{"alice", "Alice Martin", "clientxcms:main:1", "", tenant.OwnerRights()},
		{"lea", "Léa Martin", "clientxcms:main:1", "alice", tenant.Rights{Sections: []string{tenant.SecServices, tenant.SecBackups}, Services: []string{"clientxcms:main:101"}}},
		{"bob", "Bob Leroy", "clientxcms:main:2", "", tenant.OwnerRights()}, // may receive a service of Alice
	} {
		must(st.CreateClient(ctx, tenant.Account{ID: a.id, Email: a.id + "@example.net", Name: a.name, PasswordHash: hash, CreatedAt: now}))
		must(st.CreateClientAccess(ctx, tenant.Access{ID: a.id, Account: a.id, Customer: a.customer, Parent: a.parent, Rights: a.rights, CreatedAt: now, CreatedBy: "demo"}))
	}
	p := &portal.Server{Store: st, Loc: s.Loc, Version: "demo", Box: s.PortalBox, Logf: t.Logf, Brand: s.Brand, Defaults: s.Distribution.Portal()}
	h, err := p.Handler()
	must(err)
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil {
			t.Errorf("portal: %v", err)
		}
	}()
	fmt.Printf("Espace client de démonstration : http://%s  (alice@example.net, lea@example.net ou bob@example.net ; mot de passe demo-cairn-2026)\n", addr)
}
