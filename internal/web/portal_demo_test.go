package web

import (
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
// (account holder) and her collaborator see it.
func demoPortal(t *testing.T, s *Server, st *memory.Store, addr string) {
	ctx, now := context.Background(), time.Now().UTC()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	s.PortalBox = &secret.Box{Env: strings.Repeat("demo", 10)}
	must(st.SavePortalSettings(ctx, tenant.Settings{Open: true, Title: "Hébergeur démo", PublicURL: "http://" + addr, Support: "aide@example.net"}))
	hash, err := store.HashPassword("demo-cairn-2026")
	must(err)
	for _, a := range []struct {
		id, name, parent string
		rights           tenant.Rights
	}{
		{"alice", "Alice Martin", "", tenant.OwnerRights()},
		{"lea", "Léa Martin", "alice", tenant.Rights{Sections: []string{tenant.SecServices, tenant.SecBackups}, Services: []string{"clientxcms:main:101"}}},
	} {
		must(st.CreateClient(ctx, tenant.Account{ID: a.id, Email: a.id + "@example.net", Name: a.name, PasswordHash: hash, CreatedAt: now}))
		must(st.CreateClientAccess(ctx, tenant.Access{ID: a.id, Account: a.id, Customer: "clientxcms:main:1", Parent: a.parent, Rights: a.rights, CreatedAt: now, CreatedBy: "demo"}))
	}
	p := &portal.Server{Store: st, Loc: s.Loc, Version: "demo", Box: s.PortalBox, Logf: t.Logf}
	h, err := p.Handler()
	must(err)
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil {
			t.Errorf("portal: %v", err)
		}
	}()
	fmt.Printf("Espace client de démonstration : http://%s  (alice@example.net ou lea@example.net ; mot de passe demo-cairn-2026)\n", addr)
}
