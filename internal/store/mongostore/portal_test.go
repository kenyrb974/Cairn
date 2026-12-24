package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The portal on a real MongoDB, opened as `cairn portal` does. Same
// condition as TestMongoStore. The rights of deploy/mongo-portal.js are
// tried apart: see docs/PORTAL.md.
func TestPortalStore(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db := fmt.Sprintf("cairn_test_%d", time.Now().UnixNano())
	if s, err := Open(ctx, Options{URI: uri, Database: db, Portal: true}); err == nil {
		s.Close(ctx)
		t.Fatal("the portal opened a database no console has prepared")
	}
	console, err := Open(ctx, Options{URI: uri, Database: db})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = console.db.Drop(ctx)
		_ = console.Close(ctx)
	}()
	s, err := Open(ctx, Options{URI: uri, Database: db, Portal: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)

	now := time.Now().UTC().Truncate(time.Millisecond)
	until := now.Add(time.Hour)
	check := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	same := func(what string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
		}
	}

	if set, err := s.PortalSettings(ctx); err != nil || set.Open {
		t.Fatalf("never saved: %+v, %v", set, err)
	}
	want := tenant.Settings{Open: true, Title: "T", PublicURL: "https://c.example", Providers: []tenant.Provider{{ID: "sso", Label: "SSO", Issuer: "https://i.example", ClientID: "c", SealedSecret: "v1:x", MatchEmail: true}}}
	check("save settings", console.SavePortalSettings(ctx, want))
	set, err := s.PortalSettings(ctx)
	check("settings", err)
	same("settings", set, want)

	acc := tenant.Account{ID: "acc1", Email: "alice@example.net", Name: "Alice", PasswordHash: "h", CreatedAt: now}
	check("create", s.CreateClient(ctx, acc))
	if err := s.CreateClient(ctx, tenant.Account{ID: "acc2", Email: acc.Email}); !errors.Is(err, tenant.ErrEmailTaken) {
		t.Errorf("same address: %v", err)
	}
	id := tenant.Identity{Provider: "sso", Subject: "s1", Email: "a@x", Since: now}
	check("add identity", s.AddClientIdentity(ctx, acc.ID, id))
	other := tenant.Account{ID: "acc3", Email: "carol@example.net", CreatedAt: now}
	if err := s.CreateClient(ctx, tenant.Account{ID: "acc4", Email: "d@example.net", Identities: []tenant.Identity{id}}); !errors.Is(err, tenant.ErrIdentityTaken) {
		t.Errorf("same identity, new account: %v", err)
	}
	check("create without identity", s.CreateClient(ctx, other))
	if err := s.AddClientIdentity(ctx, other.ID, id); !errors.Is(err, tenant.ErrIdentityTaken) {
		t.Errorf("same identity: %v", err)
	}
	check("read keys", s.SetClientReadKeys(ctx, acc.ID, []string{"k"}))
	check("password", s.SetClientPassword(ctx, acc.ID, "h2"))
	acc.Identities, acc.ReadKeys, acc.PasswordHash = []tenant.Identity{id}, []string{"k"}, "h2"
	for name, find := range map[string]func() (tenant.Account, error){
		"id":       func() (tenant.Account, error) { return s.ClientByID(ctx, acc.ID) },
		"email":    func() (tenant.Account, error) { return s.ClientByEmail(ctx, acc.Email) },
		"identity": func() (tenant.Account, error) { return s.ClientByIdentity(ctx, "sso", "s1") },
	} {
		got, err := find()
		check(name, err)
		same("by "+name, got, acc)
	}
	if _, err := s.ClientByIdentity(ctx, "other", "s1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("subject of another provider: %v", err)
	}
	check("remove identity", s.RemoveClientIdentity(ctx, acc.ID, "sso"))
	if _, err := s.ClientByIdentity(ctx, "sso", "s1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("removed identity: %v", err)
	}
	if err := s.SetClientPassword(ctx, "nobody", "h"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown account: %v", err)
	}

	a := tenant.Access{ID: "a1", Account: acc.ID, Customer: "c:m:1", Parent: "a0", CreatedAt: now, CreatedBy: "t", ExpiresAt: &until,
		Rights: tenant.Rights{Services: []string{"c:m:10"}, Sections: []string{tenant.SecBackups}}}
	check("access", s.CreateClientAccess(ctx, a))
	got, err := s.ClientAccess(ctx, "a1")
	check("access", err)
	same("access", got, a)
	list, err := s.AccessesToCustomer(ctx, a.Customer)
	check("to customer", err)
	same("to customer", list, []tenant.Access{a})
	check("revoke", s.RevokeClientAccess(ctx, "a1", now))
	check("revoke twice", s.RevokeClientAccess(ctx, "a1", until))
	list, err = s.AccessesOfClient(ctx, acc.ID)
	if check("of client", err); len(list) != 1 || list[0].RevokedAt == nil || !list[0].RevokedAt.Equal(now) {
		t.Errorf("revoked: %+v", list)
	}
	if err := s.RevokeClientAccess(ctx, "nope", now); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown access: %v", err)
	}

	_, i, err := tenant.NewInvite("x@example.net", "c:m:1", tenant.OwnerRights(), "", "t", now)
	check("invite", err)
	check("invite", s.CreateClientInvite(ctx, i))
	found, err := s.ClientInviteByHash(ctx, i.Hash)
	check("invite", err)
	same("invite", found, i)
	for n, want := range []bool{true, false} {
		if ok, err := s.CloseClientInvite(ctx, i.ID, now); err != nil || ok != want {
			t.Errorf("closing, time %d: %v, %v", n+1, ok, err)
		}
	}
	_, tok, err := tenant.NewToken(tenant.Access{ID: "a1", Account: acc.ID, Rights: tenant.OwnerRights()}, "bot", []string{tenant.SecServices}, 3, now)
	check("token", err)
	check("token", s.CreateClientToken(ctx, tok))
	byHash, err := s.ClientTokenByHash(ctx, tok.Hash)
	check("token", err)
	same("token", byHash, tok)
	check("revoke token", s.RevokeClientToken(ctx, tok.ID, now))
	if l, err := s.TokensOfAccess(ctx, "a1"); err != nil || len(l) != 1 || l[0].Active(now) {
		t.Errorf("revoked token: %+v, %v", l, err)
	}

	// What the page reads elsewhere, through the customer number.
	check("inventory", console.SaveInventory(ctx, &core.Inventory{CollectedAt: now, Services: []core.Service{{Name: "s", CustomerID: "42"}}}))
	if inv, err := s.LatestInventory(ctx); err != nil || inv.Services[0].CustomerID != "42" {
		t.Errorf("customer number lost: %+v, %v", inv, err)
	}
	if n, err := console.db.Collection("portal_accounts").CountDocuments(ctx, bson.D{}); err != nil || n != 2 {
		t.Errorf("%d accounts, %v", n, err)
	}
}
