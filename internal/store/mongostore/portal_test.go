package mongostore

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/passkey"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webpush"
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
	id.Email = "new@example.net"
	if err := s.FollowClientIdentity(ctx, acc.ID, "New", other.Email, id); !errors.Is(err, tenant.ErrEmailTaken) {
		t.Errorf("follow to an address taken: %v", err)
	}
	if err := s.FollowClientIdentity(ctx, other.ID, "New", "x@example.net", id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("follow the identity of another: %v", err)
	}
	check("follow", s.FollowClientIdentity(ctx, acc.ID, "New", id.Email, id))
	acc.Name, acc.Email = "New", id.Email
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
	check("alerts", s.SetClientAlerts(ctx, acc.ID, []tenant.UsageAlert{{Service: "s", Limits: map[string]int{tenant.AlertCPU: 80}}}))
	check("alarms", s.SetClientAlarms(ctx, acc.ID, []tenant.UsageAlarm{{Service: "s", What: tenant.AlertCPU, Limit: 80, Since: now}}))
	if l, err := s.ClientsToAlert(ctx); err != nil || len(l) != 1 || l[0].AlertOf("s")[tenant.AlertCPU] != 80 || len(l[0].UsageAlarms) != 1 || l[0].UsageAlarms[0].Until != nil {
		t.Errorf("to alert: %+v, %v", l, err)
	}
	check("alerts", s.SetClientAlerts(ctx, acc.ID, nil))
	check("alarms", s.SetClientAlarms(ctx, acc.ID, nil))
	if l, err := s.ClientsToAlert(ctx); err != nil || len(l) != 0 {
		t.Errorf("to alert, after: %+v, %v", l, err)
	}
	phone := tenant.PushDevice{ID: "d1", Subscription: webpush.Subscription{Endpoint: "https://web.push.apple.com/1", P256dh: "p", Auth: "a"}, Key: "k", Name: "iPhone", Lang: "fr", Stamp: "s", Since: now, Proven: now}
	check("device", s.SaveClientDevice(ctx, acc.ID, phone))
	moved := phone
	moved.Endpoint = "https://web.push.apple.com/2"
	check("device moved", s.SaveClientDevice(ctx, acc.ID, moved))
	again := moved
	again.ID = "d2"
	check("same endpoint", s.SaveClientDevice(ctx, acc.ID, again))
	check("push off", s.SetClientPushOff(ctx, acc.ID, []string{tenant.MailNews}))
	check("pushed", s.SetClientPushed(ctx, acc.ID, []string{"n1"}))
	if l, err := s.ClientsToPush(ctx); err != nil || len(l) != 1 {
		t.Errorf("to push: %+v, %v", l, err)
	} else {
		same("devices", l[0].Devices, []tenant.PushDevice{again})
		same("push off", l[0].PushOff, []string{tenant.MailNews})
		same("pushed", l[0].PushedKeys, []string{"n1"})
	}
	for i := range tenant.MaxDevices {
		more := phone
		more.ID, more.Endpoint = fmt.Sprint("m", i), fmt.Sprint("https://web.push.apple.com/m", i)
		check("one more device", s.SaveClientDevice(ctx, acc.ID, more))
	}
	if a, err := s.ClientByID(ctx, acc.ID); err != nil || len(a.Devices) != tenant.MaxDevices || a.Devices[0].ID != "m0" {
		t.Errorf("devices kept: %+v, %v", a.Devices, err)
	}
	for i := range tenant.MaxDevices {
		check("remove device", s.RemoveClientDevice(ctx, acc.ID, fmt.Sprint("m", i)))
	}
	check("push off", s.SetClientPushOff(ctx, acc.ID, nil))
	check("pushed", s.SetClientPushed(ctx, acc.ID, nil))
	if l, err := s.ClientsToPush(ctx); err != nil || len(l) != 0 {
		t.Errorf("to push, after: %+v, %v", l, err)
	}
	key := tenant.Passkey{ID: "p1", Credential: passkey.Credential{ID: "c", Key: []byte{4, 1}, Count: 1}, Name: "iPhone", Stamp: "s", Since: now, Proven: now}
	check("passkey", s.AddClientPasskey(ctx, acc.ID, key))
	key.Count, key.Used = 2, now
	check("passkey used", s.UpdateClientPasskey(ctx, acc.ID, key))
	gone := key
	gone.ID = "p2"
	if err := s.UpdateClientPasskey(ctx, acc.ID, gone); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a passkey that was removed came back: %v", err)
	}
	if a, err := s.ClientByID(ctx, acc.ID); err != nil {
		t.Error(err)
	} else {
		same("passkeys", a.Passkeys, []tenant.Passkey{key})
	}
	check("remove passkey", s.RemoveClientPasskey(ctx, acc.ID, key.ID))
	acc.Passkeys = []tenant.Passkey{}
	acc.Devices = []tenant.PushDevice{} // $pull leaves an empty list behind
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
	counted := func(when string, linked, only int) {
		t.Helper()
		if l, o, err := s.CountLinked(ctx, "sso"); err != nil || l != linked || o != only {
			t.Errorf("linked accounts, %s: %d and %d, %v", when, l, o, err)
		}
	}
	stored, err := s.ClientByID(ctx, acc.ID)
	check("read", err)
	check("no password", s.SetClientPassword(ctx, acc.ID, ""))
	counted("without a password", 1, 1)
	check("second identity", s.AddClientIdentity(ctx, acc.ID, tenant.Identity{Provider: "sso2", Subject: "s1"}))
	counted("with another provider", 1, 0)
	check("remove the second", s.RemoveClientIdentity(ctx, acc.ID, "sso2"))
	check("password", s.SetClientPassword(ctx, acc.ID, cmp.Or(stored.PasswordHash, "hash")))
	counted("with a password", 1, 0)
	check("remove identity", s.RemoveClientIdentity(ctx, acc.ID, "sso"))
	counted("unlinked", 0, 0)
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
	check("owner", s.CreateClientAccess(ctx, tenant.Access{ID: "a-own", Account: "nobody", Customer: "own", Rights: tenant.OwnerRights(), CreatedAt: now}))
	if err := s.SetClientAccessRights(ctx, "a-own", tenant.Rights{}, nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("rights of an owner changed: %v", err)
	}
	check("collaborator", s.CreateClientAccess(ctx, tenant.Access{ID: "a-col", Account: "nobody", Customer: "col", Rights: tenant.Rights{AllServices: true, Sections: []string{tenant.SecServices}}, CreatedAt: now, ExpiresAt: &until}))
	check("rights", s.SetClientAccessRights(ctx, "a-col", tenant.Rights{Services: []string{"x"}, Sections: []string{tenant.SecBackups}}, nil))
	if c, err := s.ClientAccess(ctx, "a-col"); err != nil || c.AllServices || len(c.Services) != 1 || c.Sections[0] != tenant.SecBackups || c.ExpiresAt != nil {
		t.Errorf("rights: %+v, %v", c, err)
	}
	check("rights until", s.SetClientAccessRights(ctx, "a-col", tenant.Rights{AllServices: true}, &until))
	check("revoke the collaborator", s.RevokeClientAccess(ctx, "a-col", now))
	if err := s.SetClientAccessRights(ctx, "a-col", tenant.Rights{}, nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("rights of an access that ended: %v", err)
	}
	if c, err := s.ClientAccess(ctx, "a-col"); err != nil || c.ExpiresAt == nil || !c.ExpiresAt.Equal(until) {
		t.Errorf("until: %+v, %v", c, err)
	}
	check("revoke", s.RevokeClientAccess(ctx, "a1", now))
	mine := tenant.Tickets{Customer: "z", Source: "a:b", List: []tenant.Ticket{{ID: "1", Subject: "S", Status: "waiting", URL: "https://x", OpenedAt: now, UpdatedAt: now}}, At: now, ExpiresAt: until}
	check("tickets", s.SaveClientTickets(ctx, tenant.Tickets{Customer: "z", Source: "a:b", At: now, ExpiresAt: until}))
	check("tickets replaced", s.SaveClientTickets(ctx, mine))
	check("tickets of another system", s.SaveClientTickets(ctx, tenant.Tickets{Customer: "z", Source: "c:d", At: now, ExpiresAt: until}))
	check("forget tickets", s.ForgetClientTickets(ctx, []string{"a:b"}))
	tickets, err := s.ClientTickets(ctx, "z")
	check("tickets", err)
	same("tickets", tickets, []tenant.Tickets{mine})
	check("forget all tickets", s.ForgetClientTickets(ctx, nil))
	if tickets, err := s.ClientTickets(ctx, "z"); err != nil || len(tickets) != 0 {
		t.Errorf("tickets forgotten: %+v %v", tickets, err)
	}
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

	check("token used", s.SetClientTokenUsed(ctx, tok.ID, now))
	for i := range tenant.MaxLogins + 5 {
		check("sign-in", s.AddClientLogin(ctx, acc.ID, tenant.Login{At: now.Add(time.Duration(i) * time.Second), How: tenant.LoginPassword, Device: fmt.Sprint(i)}))
	}
	check("refused", s.AddClientLogin(ctx, acc.ID, tenant.Login{At: now.Add(-tenant.LoginTTL), How: tenant.LoginCode, Refused: true}))
	if a, err := s.ClientByID(ctx, acc.ID); err != nil || len(a.Logins) != tenant.MaxLogins || a.Logins[tenant.MaxLogins-1].Device != fmt.Sprint(tenant.MaxLogins+4) || len(a.RefusedLogins) != 1 {
		t.Errorf("sign-ins: %+v, %v", a, err)
	}
	check("forget", s.ForgetClientLogins(ctx, now))
	if a, err := s.ClientByID(ctx, acc.ID); err != nil || len(a.Logins) != tenant.MaxLogins || len(a.RefusedLogins) != 0 {
		t.Errorf("sign-ins left: %+v, %v", a, err)
	}

	ses := tenant.Session{Hash: "h1", Account: acc.ID, Stamp: "s", Provider: "p", Created: now, Seen: now, Expires: until}
	check("session", s.CreateClientSession(ctx, ses))
	ses.Access, ses.Seen = "a1", now.Add(time.Minute)
	check("session", s.UpdateClientSession(ctx, ses))
	gotSession, err := s.ClientSession(ctx, "h1")
	check("session", err)
	same("session", gotSession, ses)
	if l, err := s.ClientSessions(ctx, acc.ID); err != nil || len(l) != 1 || l[0].Hash != "h1" {
		t.Errorf("sessions of the account: %+v, %v", l, err)
	}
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
	// Every kind of block comes back as it was.
	n := 1.5
	full := page("x", "d", "full", now)
	full.Views["fr"] = protocol.View{Blocks: []protocol.Block{{Type: "progress", Done: 1, Total: 2},
		{Type: "table", Columns: []string{"c"}, Rows: [][]string{{"a.b"}}, Table: &protocol.TableOptions{Name: "t", PageSize: 5, Tones: map[string]string{"a.b": "ok", "$x": "warn"}}},
		{Type: "chart", Chart: &protocol.Chart{Kind: "lines", Title: "t", Labels: []string{"1", "2"}, Series: []protocol.ChartSeries{{Name: "s", Values: []*float64{&n, nil}}}}}}}
	if err := s.SavePortalPage(ctx, full); err != nil {
		t.Fatal(err)
	}
	if list, err := s.PortalPages(ctx, "d"); err != nil || len(list) != 1 || !reflect.DeepEqual(list[0].Views, full.Views) {
		t.Errorf("full page: %+v %v", list, err)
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

	// Notices: once each, the newest first, for one customer.
	notice := func(ext, customer, key string, at time.Time) tenant.Notice {
		return tenant.Notice{ID: tenant.NoticeID(ext, customer, key), Extension: ext, Customer: customer, Title: map[string]string{"fr": key, "en": key}, Tone: "ok",
			Link: &protocol.Link{Portal: "services", Service: "s"}, At: at, ExpiresAt: later}
	}
	newest := notice("x", "a", "new", now)
	for _, n := range []tenant.Notice{notice("x", "a", "old", past), newest, notice("y", "a", "y", now.Add(-time.Second)), notice("x", "b", "new", now)} {
		if added, err := s.AddPortalNotice(ctx, n); err != nil || !added {
			t.Fatalf("%v %v", added, err)
		}
	}
	if added, err := s.AddPortalNotice(ctx, newest); err != nil || added {
		t.Errorf("told twice: %v %v", added, err)
	}
	if list, err := s.PortalNotices(ctx, "a"); err != nil || len(list) != 3 || !reflect.DeepEqual(list[0], newest) || list[2].Title["fr"] != "old" {
		t.Errorf("notices: %+v %v", list, err)
	}
	if err := s.PrunePortalNotices(ctx, []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.PortalNotices(ctx, "a"); len(list) != 2 {
		t.Errorf("notices of y stay: %+v", list)
	}
	if err := s.PrunePortalNotices(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.PortalNotices(ctx, "b"); len(list) != 0 {
		t.Errorf("notices without an extension: %+v", list)
	}

	// Forms: taken once, oldest first, and what was typed is erased.
	entry := func(id, customer string, at time.Time) tenant.Entry {
		return tenant.Entry{ID: id, Extension: "x", Customer: customer, Form: "f", Lang: "fr", Values: map[string]string{"k": "typed"}, State: tenant.EntryWaiting, CreatedAt: at, ExpiresAt: later}
	}
	for _, e := range []tenant.Entry{entry("e2", "a", now.Add(-time.Second)), entry("e1", "a", now.Add(-time.Minute)), entry("late", "a", past), entry("e3", "b", now)} {
		if err := s.SendEntry(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SendEntry(ctx, entry("e1", "b", now)); err == nil {
		t.Error("the same id twice")
	}
	if n, err := s.OpenEntries(ctx, "a", now); err != nil || n != 2 {
		t.Errorf("open: %d %v", n, err)
	}
	// Measures: one document for each service of a customer.
	cpu := 12.5
	for _, u := range []tenant.Usage{{Customer: "a", Service: "s"}, {Customer: "b", Service: "s"}, {Customer: "a", Service: "s", CPU: &cpu,
		Curves: []tenant.UsageCurve{{Period: "24h", Start: now, Points: []metrics.Point{{At: now, NetIn: &metrics.Value{Avg: 1, Max: 2}}}}}}} {
		u.At, u.ExpiresAt = now, later
		if err := s.SaveClientUsage(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := s.ClientUsage(ctx, "a"); err != nil || len(list) != 1 || *list[0].CPU != cpu || list[0].Curve("24h").Points[0].NetIn.Max != 2 {
		t.Errorf("measures: %+v %v", list, err)
	}
	// Actions of Cairn are apart from the forms of extensions.
	for i, id := range []string{"act1", "act2"} {
		if err := s.SendEntry(ctx, tenant.Entry{ID: id, Customer: "z", Form: tenant.ActionRestart, Service: "s", State: tenant.EntryWaiting,
			CreatedAt: now.Add(time.Duration(i-5) * time.Second), ExpiresAt: later}); err != nil {
			t.Fatal(err)
		}
	}
	if e, err := s.TakeEntry(ctx, true, now); err != nil || e.ID != "act1" || e.Service != "s" {
		t.Errorf("action taken: %+v %v", e, err)
	}
	if err := s.InterruptEntries(ctx, true, now); err != nil {
		t.Fatal(err)
	}
	if list, err := s.ActionsOf(ctx, "z"); err != nil || len(list) != 2 || list[0].ID != "act2" || list[1].State != tenant.EntryFailed {
		t.Errorf("actions: %+v %v", list, err)
	}
	for _, e := range []tenant.Event{{ID: "e1", Customer: "z", Kind: tenant.EventForm, State: tenant.EntryWaiting, At: now, ExpiresAt: later}, {ID: "e2", Customer: "z", State: tenant.EntryWaiting, At: now.Add(time.Second), ExpiresAt: later}, {ID: "other", Customer: "y", At: now, ExpiresAt: later}} {
		if err := s.AddClientEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		list, err := s.ClientEvents(ctx, "z")
		if err != nil || len(list) != 2 || list[0].ID != "e2" || list[0].State != tenant.EntryFailed || list[1].State != tenant.EntryDone || list[1].Message != "ok" || list[1].EndedAt == nil {
			t.Errorf("history: %+v %v", list, err)
		}
		if err := s.ForgetClientEvents(ctx); err != nil {
			t.Error(err)
		}
		if list, err := s.ClientEvents(ctx, "y"); err != nil || len(list) != 0 {
			t.Errorf("history erased: %+v %v", list, err)
		}
	}()
	one, err := s.TakeEntry(ctx, false, now)
	if err != nil || one.ID != "e1" || one.Values["k"] != "typed" || one.State != tenant.EntryRunning {
		t.Fatalf("taken: %+v %v", one, err)
	}
	one.State, one.Message, one.Errors, one.EndedAt = tenant.EntryDone, "ok", map[string]string{"k": "no"}, &now
	if err := s.EndEntry(ctx, one); err != nil {
		t.Fatal(err)
	}
	if e, err := s.EntryByID(ctx, "e1"); err != nil || e.State != tenant.EntryDone || e.Values != nil || e.Errors["k"] != "no" || !e.ExpiresAt.Equal(later) {
		t.Errorf("ended: %+v %v", e, err)
	}
	if two, err := s.TakeEntry(ctx, false, now); err != nil || two.ID != "e2" {
		t.Errorf("second: %+v %v", two, err)
	}
	if err := s.InterruptEntries(ctx, false, now); err != nil {
		t.Fatal(err)
	}
	if three, err := s.TakeEntry(ctx, false, now); err != nil || three.ID != "e3" {
		t.Errorf("third: %+v %v", three, err)
	}
	if _, err := s.TakeEntry(ctx, false, now); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("none left: %v", err)
	}
	for _, id := range []string{"e2", "late"} {
		if e, err := s.EntryByID(ctx, id); err != nil || e.State != tenant.EntryFailed || e.Values != nil {
			t.Errorf("%s: %+v %v", id, e, err)
		}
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
	if _, err := s.PortalCustomer(ctx, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no inventory: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	ref := func(id string) core.SourceRef { return core.SourceRef{System: "clientxcms", Instance: "main", ID: id} }
	save := func(at time.Time, service string) {
		t.Helper()
		if err := s.SaveInventory(ctx, &core.Inventory{CollectedAt: at, Customers: []core.Customer{{Ref: ref("1"), Name: "Alice", Email: "alice@example.net"}},
			Services: []core.Service{{Ref: ref("100"), CustomerID: "1", Name: service}},
			Tunnels:  []core.Tunnel{{Ref: ref("t"), RoutesRead: true, Routes: []core.TunnelRoute{{Hostname: "play.example.org", Service: "http://10.0.0.1"}}}}}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(what, service string, hosts int) {
		t.Helper()
		ix, err := s.PortalCustomer(ctx, ref("1").String())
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
	if _, err := index.UpdateMany(ctx, bson.D{}, bson.D{{Key: "$set", Value: bson.D{{Key: "json", Value: `{"format":99}`}}}}); err != nil {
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
	if n, err := s.Count(ctx, "portal_index"); err != nil || n != 2 { // Alice, and all of them
		t.Errorf("published: %d, %v", n, err)
	}
}

// TestPortalPerCustomer: what the portal reads for one customer holds nothing
// of another, whoever writes and in any order.
func TestPortalPerCustomer(t *testing.T) {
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
	ref := func(id string) core.SourceRef { return core.SourceRef{System: "clientxcms", Instance: "main", ID: id} }
	save := func(at time.Time, names ...string) {
		t.Helper()
		inv := &core.Inventory{CollectedAt: at}
		for _, n := range names {
			inv.Customers = append(inv.Customers, core.Customer{Ref: ref(n), Name: n, Email: n[:3] + "@example.net"})
			inv.Services = append(inv.Services, core.Service{Ref: ref("s-" + n), CustomerID: n, Name: "service of " + n})
		}
		if err := s.SaveInventory(ctx, inv); err != nil {
			t.Fatal(err)
		}
	}
	has := func(what, n string, want bool) {
		t.Helper()
		ix, err := s.PortalCustomer(ctx, ref(n).String())
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := ix.MarshalJSON()
		for _, other := range []string{"alice", "bob", "eve-1", "eve-2"} {
			if strings.Contains(string(raw), other) != (want && other == n) {
				t.Errorf("%s: %s reads %s", what, n, raw)
			}
		}
	}
	email := func(address, want string) {
		t.Helper()
		if want != "" {
			want = ref(want).String()
		}
		if got, err := s.PortalCustomerByEmail(ctx, address); err != nil || got != want {
			t.Errorf("%s: %q, %v", address, got, err)
		}
	}
	save(now, "alice", "bob", "eve-1", "eve-2")
	has("saved", "alice", true)
	has("saved", "bob", true)
	has("never seen", "carol", false)
	email("BOB@example.net ", "bob")
	email("eve@example.net", "") // two customers
	email("carol@example.net", "")
	email("", "")

	save(now.Add(time.Minute), "alice", "eve-1")
	has("left", "bob", false)
	email("bob@example.net", "")
	email("eve@example.net", "eve-1")
	save(now, "bob", "alice") // a slow console
	has("an older inventory", "bob", false)
	has("an older inventory", "eve-1", true)

	// Several at once: the last inventory stays whole.
	var all sync.WaitGroup
	for range 6 {
		all.Go(func() {
			if err := s.PublishPortal(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	has("published by several", "alice", true)
	has("published by several", "eve-1", true)

	// Back to an older console: it writes the whole index alone, and what is
	// left of the customers is not believed.
	inv := &core.Inventory{CollectedAt: now.Add(time.Hour), Customers: []core.Customer{{Ref: ref("bob"), Name: "bob", Email: "bob@example.net"}}}
	d, err := pack(inv.CollectedAt, tenant.NewIndex(inv, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Collection("portal_index").ReplaceOne(ctx, by("_id", portalIndexID), d); err != nil {
		t.Fatal(err)
	}
	has("older console", "alice", false)
	has("older console", "bob", true)
	email("bob@example.net", "bob")
}

// TestPortalRights: the rights checked at startup are those that
// deploy/mongo-portal.js gives.
func TestPortalRights(t *testing.T) {
	js, err := os.ReadFile("../../../deploy/mongo-portal.js")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, m := range regexp.MustCompile(`(?m)^  on\((.+)\),\r?$`).FindAllStringSubmatch(string(js), -1) {
		var words []string
		for w := range strings.SplitSeq(m[1], ",") {
			words = append(words, strings.Trim(w, ` "`))
		}
		got[words[0]] = words[1:]
	}
	if !reflect.DeepEqual(got, portalRights) {
		t.Errorf("script %v\n  code %v", got, portalRights)
	}
}

func TestPortalReach(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" || strings.Contains(uri, "@") {
		t.Skip("needs CAIRN_TEST_MONGO_URI, on a server that lets anyone create accounts")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	name := fmt.Sprintf("cairn_test_%d", time.Now().UnixNano())
	s, err := Open(ctx, Options{URI: uri, Database: name})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.RunCommand(ctx, bson.D{{Key: "dropAllUsersFromDatabase", Value: 1}}).Err()
		_ = s.db.RunCommand(ctx, bson.D{{Key: "dropAllRolesFromDatabase", Value: 1}}).Err()
		_ = s.db.Drop(ctx)
		_ = s.Close(ctx)
	}()
	if r, err := s.PortalReach(ctx); err != nil || !r.Open {
		t.Errorf("no account: %+v, %v", r, err)
	}
	narrow := bson.A{}
	for _, coll := range append([]string{"portal_usage"}, slices.Sorted(maps.Keys(portalRights))...) {
		if len(narrow) > 0 && coll == "portal_usage" {
			continue
		}
		actions := portalRights[coll]
		narrow = append(narrow, bson.D{{Key: "resource", Value: bson.D{{Key: "db", Value: name}, {Key: "collection", Value: coll}}}, {Key: "actions", Value: actions}})
	}
	on := func(coll, action string) bson.D {
		return bson.D{{Key: "resource", Value: bson.D{{Key: "db", Value: name}, {Key: "collection", Value: coll}}}, {Key: "actions", Value: bson.A{action}}}
	}
	for i, tc := range []struct {
		what  string
		less  bool // without portal_usage, the first
		more  bson.A
		roles bson.A
		want  Reach
	}{
		{what: "as the script makes it"},
		{what: "as an older script", more: bson.A{on("inventories", "find")}, want: Reach{Inventories: true}},
		{what: "one more collection", more: bson.A{on("ledger", "find")}, want: Reach{Extra: []string{"find on ledger"}}},
		{what: "before a right was added", less: true, want: Reach{Missing: []string{"find on portal_usage"}}},
		{what: "a newer script", more: bson.A{on("portal_of_later", "find")}},
		{what: "one more action", more: bson.A{on("audit", "find")}, want: Reach{Extra: []string{"find on audit"}}},
		{what: "another database", roles: bson.A{bson.D{{Key: "role", Value: "read"}, {Key: "db", Value: "other"}}}},
		{what: "read and write", roles: bson.A{"readWrite"}},
		{what: "administrator", roles: bson.A{bson.D{{Key: "role", Value: "root"}, {Key: "db", Value: "admin"}}}},
	} {
		id, rights := fmt.Sprint("u", i), narrow
		if tc.less {
			rights = rights[1:]
		}
		if err := s.db.RunCommand(ctx, bson.D{{Key: "createRole", Value: id}, {Key: "privileges", Value: append(slices.Clone(rights), tc.more...)}, {Key: "roles", Value: bson.A{}}}).Err(); err != nil {
			t.Fatal(err)
		}
		if err := s.db.RunCommand(ctx, bson.D{{Key: "createUser", Value: id}, {Key: "pwd", Value: "p"}, {Key: "roles", Value: append(bson.A{id}, tc.roles...)}}).Err(); err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(uri)
		if err != nil {
			t.Fatal(err)
		}
		u.User, u.Path = url.UserPassword(id, "p"), "/"+name
		p, err := Open(ctx, Options{URI: u.String(), Database: name, Portal: true})
		if err != nil {
			t.Fatal(err)
		}
		r, err := p.accountReach(ctx)
		if err != nil || r.Open {
			t.Errorf("%s: %+v, %v", tc.what, r, err)
		}
		if len(tc.roles) > 0 {
			if len(r.Extra) == 0 {
				t.Errorf("%s: nothing found", tc.what)
			}
		} else if !reflect.DeepEqual(r, tc.want) {
			t.Errorf("%s: %+v", tc.what, r)
		}
		// This server lets anyone in: narrow rights do not hide it.
		if r, err := p.PortalReach(ctx); err != nil || len(tc.roles)+len(tc.more) == 0 && !r.Open {
			t.Errorf("%s: not enforced, yet %+v, %v", tc.what, r, err)
		}
		_ = p.Close(ctx)
	}
}
