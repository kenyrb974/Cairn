package mongostore

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

// Integration test against a real MongoDB. Skipped unless
// CAIRN_TEST_MONGO_URI is set, e.g. mongodb://localhost:27017.
// It uses a throwaway database and drops it afterwards.
func TestMongoStore(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// A throwaway database, or CAIRN_TEST_MONGO_DB when the account may only
	// write to a given one (it must start with cairn_test and be empty).
	db := fmt.Sprintf("cairn_test_%d", time.Now().UnixNano())
	if v := os.Getenv("CAIRN_TEST_MONGO_DB"); v != "" {
		if !strings.HasPrefix(v, "cairn_test") {
			t.Fatalf("CAIRN_TEST_MONGO_DB=%q: the test empties it, its name must start with cairn_test", v)
		}
		db = v
	}
	s, err := Open(ctx, Options{URI: uri, Database: db})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		// Dropping collections only needs readWrite (dropping the database needs more).
		names, _ := s.db.ListCollectionNames(ctx, bson.D{})
		for _, n := range names {
			_ = s.db.Collection(n).Drop(ctx)
		}
		_ = s.Close(ctx)
	}()

	if _, err := s.LatestInventory(ctx); err != store.ErrNotFound {
		t.Fatalf("empty store: err = %v", err)
	}
	if _, err := s.InventoryAt(ctx, time.Now()); err != store.ErrNotFound {
		t.Fatalf("empty history: err = %v", err)
	}
	inv := &core.Inventory{CollectedAt: time.Now().UTC().Truncate(time.Millisecond), Servers: []core.Server{{Name: "a"}}}
	if err := s.SaveInventory(ctx, inv); err != nil {
		t.Fatal(err)
	}
	got, err := s.LatestInventory(ctx)
	if err != nil || len(got.Servers) != 1 || !got.CollectedAt.Equal(inv.CollectedAt) {
		t.Fatalf("latest = %+v, %v", got, err)
	}
	older := &core.Inventory{CollectedAt: inv.CollectedAt.Add(-48 * time.Hour), Servers: []core.Server{{Name: "old"}}}
	if err := s.SaveInventory(ctx, older); err != nil {
		t.Fatal(err)
	}
	for ago, want := range map[time.Duration]string{0: "a", time.Hour: "old", 48 * time.Hour: "old", 720 * time.Hour: "old"} {
		if got, err := s.InventoryAt(ctx, inv.CollectedAt.Add(-ago)); err != nil || got.Servers[0].Name != want {
			t.Errorf("inventory %s ago = %+v, %v, want %s", ago, got, err, want)
		}
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	for i, step := range []store.AuditStep{store.StepIntent, store.StepDone} {
		e := store.AuditEvent{Time: now.Add(time.Duration(i) * time.Second), Actor: "t", Action: "suspend", Target: "x:y:1", Step: step, OpID: "op"}
		if err := s.AppendAudit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.ListAudit(ctx, store.AuditFilter{Actor: "t", Step: store.StepDone}); err != nil || len(got) != 1 {
		t.Errorf("by author: %d, %v", len(got), err)
	}
	if got, err := s.ListAudit(ctx, store.AuditFilter{Actor: "u"}); err != nil || len(got) != 0 {
		t.Errorf("by another author: %d, %v", len(got), err)
	}
	testBills(t, ctx, s)
	testGrowth(t, ctx, s)
	testRoomMarks(t, ctx, s)
	// Ledger: chain, idempotent import, round-trip keeps hashes valid.
	l := &finance.Ledger{Store: s, Now: time.Now, Actor: "t"}
	e := finance.Entry{Kind: finance.Receipt, Date: finance.DayIn(time.Now(), time.UTC), Amount: 800, Party: "A", Method: "card", Reference: "F1", Source: "x:y", ExternalID: "1"}
	if _, err := l.Append(ctx, e); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(ctx, e); err != finance.ErrDuplicate {
		t.Fatalf("duplicate import: %v", err)
	}
	e.ExternalID = ""
	if _, err := l.Append(ctx, e); err != nil {
		t.Fatal(err)
	}
	all, err := s.Entries(ctx, finance.EntryFilter{})
	if err != nil || len(all) != 2 {
		t.Fatalf("entries = %d, %v", len(all), err)
	}
	if err := finance.Verify(all); err != nil {
		t.Fatalf("chain after round-trip: %v", err)
	}

	ev, err := s.ListAudit(ctx, store.AuditFilter{Target: "x:y:1", Limit: 10})
	if err != nil || len(ev) != 2 || ev[0].Step != store.StepDone {
		t.Fatalf("audit = %+v, %v", ev, err)
	}
	before, err := s.ListAudit(ctx, store.AuditFilter{Target: "x:y:1", Until: ev[1].Time.Add(-time.Millisecond)})
	if err != nil || len(before) != 0 {
		t.Errorf("until: %+v, %v", before, err)
	}
	intents, err := s.ListAudit(ctx, store.AuditFilter{Step: store.StepIntent, Since: ev[1].Time, Until: ev[1].Time})
	if err != nil || len(intents) != 1 || intents[0].Step != store.StepIntent {
		t.Errorf("step and until: %+v, %v", intents, err)
	}

	// API tokens: hash only, round-trip, revocation.
	secret, tok, err := store.NewToken("t", []string{store.ScopeInfra}, "t", time.Now(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateToken(ctx, tok); err != nil {
		t.Fatal(err)
	}
	_, plain, _ := store.ParseToken(secret)
	tk, err := s.TokenByID(ctx, tok.ID)
	if err != nil || !tk.Matches(plain) || !tk.Active(time.Now()) {
		t.Fatalf("token round-trip: %+v %v", tk, err)
	}
	if err := s.RevokeToken(ctx, tok.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if tk, _ = s.TokenByID(ctx, tok.ID); tk.Active(time.Now()) {
		t.Fatal("token still active after revocation")
	}
	if err := s.RevokeToken(ctx, "00000000", time.Now()); err != store.ErrNotFound {
		t.Fatalf("revoke unknown: %v", err)
	}

	// Console accounts: unique names, hash kept, disable.
	u, err := store.NewUser("keny", "un mot de passe de test", []string{store.RoleAdmin}, "t", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateUser(ctx, u); err != store.ErrUserExists {
		t.Fatalf("duplicate account: %v", err)
	}
	acc, err := s.UserByName(ctx, "keny")
	if err != nil || !store.CheckPassword(acc.PasswordHash, "un mot de passe de test") || !acc.Can(store.RoleBilling) {
		t.Fatalf("account round-trip: %+v %v", acc, err)
	}
	h2, _ := store.HashPassword("un autre mot de passe")
	if err := s.SetPassword(ctx, "keny", h2); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRoles(ctx, "keny", []string{store.RoleAccountant, store.RoleTech}); err != nil {
		t.Fatal(err)
	}
	if acc, _ := s.UserByName(ctx, "keny"); acc.Can(store.RoleAdmin) || !acc.Can(store.PermFinance) || !acc.Can(store.PermNetwork) {
		t.Errorf("roles after the change: %v", acc.Roles)
	}
	if err := s.SetRoles(ctx, "nobody", []string{store.RoleTech}); err != store.ErrNotFound {
		t.Errorf("roles of an unknown account: %v", err)
	}
	if err := s.DisableUser(ctx, "keny", time.Now()); err != nil {
		t.Fatal(err)
	}
	acc, _ = s.UserByName(ctx, "keny")
	if acc.DisabledAt == nil || acc.Can(store.RoleBilling) || !store.CheckPassword(acc.PasswordHash, "un autre mot de passe") {
		t.Fatalf("after disable: %+v", acc)
	}
	if list, err := s.ListUsers(ctx); err != nil || len(list) != 1 {
		t.Fatalf("list: %d %v", len(list), err)
	}
	if _, err := s.UserByName(ctx, "nobody"); err != store.ErrNotFound {
		t.Fatalf("unknown account: %v", err)
	}

	// Two-factor login: on, steps only move forward, recovery codes once, off.
	since := time.Now().UTC().Truncate(time.Millisecond)
	if err := s.SetTOTP(ctx, "keny", "JBSWY3DPEHPK3PXP", &since, []string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	acc, _ = s.UserByName(ctx, "keny")
	if !acc.HasTOTP() || acc.TOTPSince == nil || !acc.TOTPSince.Equal(since) || len(acc.RecoveryCodes) != 2 {
		t.Fatalf("2FA round-trip: %+v", acc)
	}
	for step, want := range []bool{true, false, true} { // steps 100, 100, 101
		ok, err := s.UseTOTPStep(ctx, "keny", int64(100+max(step-1, 0)))
		if err != nil || ok != want {
			t.Fatalf("UseTOTPStep #%d: %v %v, want %v", step, ok, err, want)
		}
	}
	if ok, _ := s.UseTOTPStep(ctx, "keny", 99); ok {
		t.Fatal("an older step was accepted")
	}
	if ok, err := s.UseRecoveryCode(ctx, "keny", "h1"); !ok || err != nil {
		t.Fatalf("recovery code: %v %v", ok, err)
	}
	if ok, _ := s.UseRecoveryCode(ctx, "keny", "h1"); ok {
		t.Fatal("a recovery code worked twice")
	}
	for _, old := range []string{"changed meanwhile", "JBSWY3DPEHPK3PXP"} { // only the second is still there
		if err := s.SealTOTP(ctx, "keny", old, "sealed over "+old); err != nil {
			t.Fatal(err)
		}
	}
	if acc, _ = s.UserByName(ctx, "keny"); acc.TOTPSecret != "sealed over JBSWY3DPEHPK3PXP" || acc.TOTPLastStep == 0 || acc.TOTPSince == nil {
		t.Errorf("sealing the secret: %+v", acc)
	}
	if err := s.SetTOTP(ctx, "keny", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	acc, _ = s.UserByName(ctx, "keny")
	if acc.HasTOTP() || acc.TOTPSince != nil || len(acc.RecoveryCodes) != 0 || acc.TOTPLastStep != 0 {
		t.Fatalf("after 2FA off: %+v", acc)
	}

	// External sign-in: one per provider and account, one account per identity.
	mia, _ := store.NewUser("mia", "un mot de passe de test", []string{store.RoleTech}, "t", since)
	if err := s.CreateUser(ctx, mia); err != nil { // two accounts without identity: the index lets them be
		t.Fatal(err)
	}
	id := store.Identity{Issuer: "https://sso.example.com", Subject: "s1", Email: "k@example.com", Since: since}
	if err := s.AddIdentity(ctx, "keny", id); err != nil {
		t.Fatal(err)
	}
	second := id
	second.Subject = "s2"
	for name, err := range map[string]error{"another account": s.AddIdentity(ctx, "mia", id), "second of the provider": s.AddIdentity(ctx, "keny", second)} {
		if err != store.ErrIdentityTaken {
			t.Errorf("identity, %s: %v", name, err)
		}
	}
	if err := s.AddIdentity(ctx, "nobody", second); err != store.ErrNotFound {
		t.Errorf("identity of an unknown account: %v", err)
	}
	if err := s.AddIdentity(ctx, "mia", second); err != nil {
		t.Fatal(err)
	}
	if u, err := s.UserByIdentity(ctx, id.Issuer, "s1"); err != nil || u.Name != "keny" || len(u.Identities) != 1 || u.Identities[0] != id {
		t.Errorf("identity round-trip: %+v, %v", u.Identities, err)
	}
	if err := s.RemoveIdentity(ctx, "keny", id.Issuer); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserByIdentity(ctx, id.Issuer, "s1"); err != store.ErrNotFound {
		t.Errorf("after the removal: %v", err)
	}

	// Network space: linked Cloudflare accounts and hostname links.
	at := time.Now().UTC().Truncate(time.Millisecond)
	acct := store.CloudflareAccount{Name: "cf", SealedToken: "v1:x", Accounts: []string{"A"}, Zones: []string{"example.com"}, Tunnels: true, CreatedAt: at, CreatedBy: "keny"}
	if err := s.AddCloudflareAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	if err := s.AddCloudflareAccount(ctx, acct); err != store.ErrAccountExists {
		t.Fatalf("duplicate account: %v", err)
	}
	if list, err := s.CloudflareAccounts(ctx); err != nil || len(list) != 1 || list[0].SealedToken != "v1:x" || !list[0].CreatedAt.Equal(at) || len(list[0].Zones) != 1 {
		t.Fatalf("accounts = %+v, %v", list, err)
	}
	if err := s.DeleteCloudflareAccount(ctx, "cf"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCloudflareAccount(ctx, "cf"); err != store.ErrNotFound {
		t.Fatalf("second delete: %v", err)
	}
	for _, svc := range []string{"clientxcms:main:1", "clientxcms:main:2"} { // the second replaces the first
		if err := s.SetHostLink(ctx, store.HostLink{Host: "a.example.com", Service: svc, By: "keny", At: at}); err != nil {
			t.Fatal(err)
		}
	}
	if links, err := s.HostLinks(ctx); err != nil || len(links) != 1 || links[0].Service != "clientxcms:main:2" {
		t.Fatalf("links = %+v, %v", links, err)
	}
	if err := s.DeleteHostLink(ctx, "a.example.com"); err != nil {
		t.Fatal(err)
	}
	if links, _ := s.HostLinks(ctx); len(links) != 0 {
		t.Fatalf("links after delete = %+v", links)
	}
}
