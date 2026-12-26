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
	"github.com/kenyrb974/cairn/sdk/protocol"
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
	want := tenant.Settings{Open: true, Title: "T", PublicURL: "https://c.example", Links: []tenant.Shortcut{}, Providers: []tenant.Provider{{ID: "sso", Label: "SSO", Issuer: "https://i.example", ClientID: "c", SealedSecret: "v1:x", MatchEmail: true}}}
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
	check("mail", s.SetClientMail(ctx, acc.ID, []string{"news"}, "fr", []string{"k1"}))
	check("mailed", s.SetClientMailed(ctx, acc.ID, []string{"k1", "k2"}))
	toMail, err := s.ClientsToMail(ctx)
	if check("to mail", err); len(toMail) != 1 || toMail[0].ID != acc.ID || toMail[0].MailLang != "fr" || len(toMail[0].MailedKeys) != 2 {
		t.Errorf("to mail: %+v", toMail)
	}
	check("no mail", s.SetClientMail(ctx, acc.ID, nil, "", nil))
	if toMail, err = s.ClientsToMail(ctx); err != nil || len(toMail) != 0 {
		t.Errorf("to mail, after: %+v, %v", toMail, err)
	}
	check("2fa", s.SetClientTOTP(ctx, acc.ID, "v1:x", &now, []string{"r1", "r2"}))
	for n, c := range []struct {
		step int64
		want bool
	}{{10, true}, {10, false}, {9, false}, {11, true}} {
		if ok, err := s.UseClientTOTPStep(ctx, acc.ID, c.step); err != nil || ok != c.want {
			t.Errorf("step %d: %v, %v", n, ok, err)
		}
	}
	for n, want := range []bool{true, false} {
		if ok, err := s.UseClientRecoveryCode(ctx, acc.ID, "r1"); err != nil || ok != want {
			t.Errorf("recovery code, time %d: %v, %v", n+1, ok, err)
		}
	}
	secured := acc
	secured.TOTPSecret, secured.TOTPSince, secured.TOTPLastStep, secured.RecoveryCodes = "v1:x", &now, 11, []string{"r3"}
	check("new codes", s.SetClientRecoveryCodes(ctx, acc.ID, []string{"r3"}))
	gotAcc, err := s.ClientByID(ctx, acc.ID)
	check("2fa", err)
	same("2fa", gotAcc, secured)
	if gotAcc.Stamp() != secured.Stamp() || gotAcc.Stamp() == acc.Stamp() {
		t.Error("stamp once read back")
	}
	check("2fa off", s.SetClientTOTP(ctx, acc.ID, "", nil, nil))
	gotAcc, err = s.ClientByID(ctx, acc.ID)
	check("2fa off", err)
	same("2fa off", gotAcc, acc)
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

	ses := tenant.Session{Hash: "h1", Account: acc.ID, Stamp: "s", Provider: "p", Created: now, Seen: now, Expires: until}
	check("session", s.CreateClientSession(ctx, ses))
	ses.Access, ses.Seen = "a1", now.Add(time.Minute)
	check("session", s.UpdateClientSession(ctx, ses))
	gotSession, err := s.ClientSession(ctx, "h1")
	check("session", err)
	same("session", gotSession, ses)
	check("end session", s.DeleteClientSession(ctx, "h1"))
	check("end session twice", s.DeleteClientSession(ctx, "h1"))
	if err := s.UpdateClientSession(ctx, ses); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an ended session came back: %v", err)
	}
	if _, err := s.ClientSession(ctx, "h1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ended session: %v", err)
	}

	for _, e := range []tenant.SessionEnd{{Provider: "p", ProviderSession: "1"}, {Provider: "p", Account: "a"}, {Provider: "p", ProviderSession: "1", Account: "a"}, {Provider: "p"}, {Account: "a"}} {
		var all []tenant.Session
		for i, x := range []tenant.Session{{Provider: "p", ProviderSession: "1", Account: "a"}, {Provider: "p", ProviderSession: "2", Account: "a"}, {Provider: "p", Account: "a"},
			{Provider: "p", ProviderSession: "3", Account: "b"}, {Provider: "q", ProviderSession: "1", Account: "a"}, {Account: "a"}} {
			x.Hash, x.Stamp, x.Created, x.Seen, x.Expires = fmt.Sprint("end", i), "s", now, now, until
			check("session", s.CreateClientSession(ctx, x))
			all = append(all, x)
		}
		check("end sessions", s.EndClientSessions(ctx, e))
		for _, x := range all {
			if _, err := s.ClientSession(ctx, x.Hash); errors.Is(err, store.ErrNotFound) != e.Ends(x) {
				t.Errorf("%+v on %+v: %v", e, x, err)
			}
			check("end session", s.DeleteClientSession(ctx, x.Hash))
		}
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

// Pages of extensions: the console writes them, the portal reads those of
// one customer.
func TestPortalPagesStore(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.Drop(ctx)
		_ = s.Close(ctx)
	}()
	now := time.Now().UTC().Truncate(time.Millisecond)
	past, later := now.Add(-time.Hour), now.Add(time.Hour)
	owner := tenant.OwnerRights()
	for i, a := range []tenant.Access{
		{Customer: "a", Rights: owner}, {Customer: "a", Rights: owner}, {Customer: "b", Rights: owner, ExpiresAt: &later},
		{Customer: "expired", Rights: owner, ExpiresAt: &past}, {Customer: "revoked", Rights: owner, RevokedAt: &past}, {Customer: "guest", Rights: tenant.Rights{AllServices: true}},
	} {
		a.ID = fmt.Sprint(i)
		if err := s.CreateClientAccess(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.OwnedCustomers(ctx, now); err != nil || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("customers: %v, %v", got, err)
	}

	page := func(ext, customer, text string, at time.Time) tenant.Page {
		return tenant.Page{Extension: ext, Customer: customer, Label: "L", At: at, Views: map[string]protocol.View{"fr": {Title: "T", Blocks: []protocol.Block{
			{Type: "text", Text: text}, {Type: "table", Columns: []string{"c"}, Rows: [][]string{{"1"}}}, {Type: "stats", Stats: []protocol.Stat{{Label: "l", Value: "v", Tone: "ok"}}}}}}}
	}
	want := page("x", "a", "new", now)
	for _, p := range []tenant.Page{page("x", "a", "old", now), want, page("x", "b", "bob", now), page("y", "a", "gone", now), page("x", "c", "stale", past)} {
		if err := s.SavePortalPage(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PrunePortalPages(ctx, []string{"x"}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := s.PortalPages(ctx, "a")
	if err != nil || len(got) != 1 || fmt.Sprintf("%+v", got[0]) != fmt.Sprintf("%+v", want) {
		t.Errorf("pages of a: %+v, %v", got, err)
	}
	if got, _ := s.PortalPages(ctx, "c"); len(got) != 0 {
		t.Errorf("stale: %+v", got)
	}
	if err := s.PrunePortalPages(ctx, nil, past); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.PortalPages(ctx, "b"); len(got) != 0 {
		t.Errorf("no extension left: %+v", got)
	}
}

// The portal reads what the console prepared, and an older console or an
// older MongoDB account does not stop it.
func TestPortalIndex(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.Drop(ctx)
		_ = s.Close(ctx)
	}()
	if err := s.PublishPortal(ctx); err != nil {
		t.Fatalf("no inventory: %v", err)
	}
	if _, err := s.PortalIndex(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no inventory: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	ref := func(id string) core.SourceRef { return core.SourceRef{System: "clientxcms", Instance: "main", ID: id} }
	save := func(at time.Time, service string) {
		t.Helper()
		if err := s.SaveInventory(ctx, &core.Inventory{CollectedAt: at, Customers: []core.Customer{{Ref: ref("1"), Name: "Alice"}},
			Services: []core.Service{{Ref: ref("100"), CustomerID: "1", Name: service}},
			Tunnels:  []core.Tunnel{{Ref: ref("t"), RoutesRead: true, Routes: []core.TunnelRoute{{Hostname: "play.example.org", Service: "http://10.0.0.1"}}}}}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what, service string, hosts int) {
		t.Helper()
		ix, err := s.PortalIndex(ctx)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		v, err := ix.View(tenant.Access{Customer: ref("1").String(), Rights: tenant.OwnerRights()}, now)
		if err != nil || len(v.Services) != 1 || v.Services[0].Name != service || len(v.Services[0].Hosts) != hosts {
			t.Fatalf("%s: %+v, %v", what, v, err)
		}
	}
	save(now, "new")
	check("saved", "new", 0)
	save(now.Add(-time.Hour), "old")
	check("an older inventory saved late", "new", 0)
	if err := s.SetHostLink(ctx, store.HostLink{Host: "play.example.org", Service: ref("100").String(), At: now}); err != nil {
		t.Fatal(err)
	}
	check("hostname attached", "new", 1)
	if err := s.DeleteHostLink(ctx, "play.example.org"); err != nil {
		t.Fatal(err)
	}
	check("hostname taken back", "new", 0)
	if err := s.SavePortalSettings(ctx, tenant.Settings{Panels: []tenant.Panel{{Source: "pterodactyl:main", URL: "https://panel.example.com"}}}); err != nil {
		t.Fatal(err)
	}
	check("panel address saved", "new", 0)

	index := s.db.Collection("portal_index")
	if _, err := index.UpdateOne(ctx, bson.D{}, bson.D{{Key: "$set", Value: bson.D{{Key: "json", Value: `{"format":99}`}}}}); err != nil {
		t.Fatal(err)
	}
	check("written by another version", "new", 0)
	if err := index.Drop(ctx); err != nil {
		t.Fatal(err)
	}
	check("never written", "new", 0)
	if err := s.PublishPortal(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Count(ctx, "portal_index"); err != nil || n != 1 {
		t.Errorf("published: %d, %v", n, err)
	}
}
