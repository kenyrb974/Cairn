package extension

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func (b *bench) notices(customer string) []tenant.Notice {
	b.t.Helper()
	list, err := b.st.PortalNotices(b.t.Context(), customer)
	if err != nil {
		b.t.Fatal(err)
	}
	return list
}

func TestNotify(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.customers()
	id := b.running("", perms(PermNotify), portalPage)
	tell := func(n protocol.CustomerNotice) string {
		t.Helper()
		raw, _ := json.Marshal(n)
		return b.ask(id, "call", protocol.MethodNotify+" "+string(raw))
	}
	inv, err := b.st.LatestInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	service := func(i int) string { return tenant.ID(inv.Services[i].Ref.String()) }
	done := protocol.CustomerNotice{Customer: alice, Key: "job-1", Title: map[string]string{"fr": "Copie finie", "en": "Copy done"}, Body: map[string]string{"fr": "Tout y est."},
		Tone: "ok", Service: service(0)}
	if got := tell(done); got != `ok: {"new":true}` {
		t.Fatal(got)
	}
	if got := tell(done); got != `ok: {"new":false}` {
		t.Errorf("the same key: %s", got)
	}
	list := b.notices(alice)
	if len(list) != 1 || len(b.notices(bob)) != 0 {
		t.Fatalf("Alice %+v, Bob %+v", list, b.notices(bob))
	}
	if n := list[0]; n.Extension != id || n.Title["en"] != "Copy done" || n.Body["en"] != "Tout y est." || n.Tone != "ok" || !n.ExpiresAt.Equal(n.At.Add(tenant.NoticeTTL)) {
		t.Errorf("%+v", n)
	}

	text := map[string]string{"fr": "x"}
	for name, c := range map[string]struct {
		n    protocol.CustomerNotice
		code int
	}{
		"no access":            {protocol.CustomerNotice{Customer: carol, Key: "k", Title: text}, protocol.CodeNotFound},
		"unknown":              {protocol.CustomerNotice{Customer: "x", Key: "k", Title: text}, protocol.CodeNotFound},
		"service of another":   {protocol.CustomerNotice{Customer: alice, Key: "k", Title: text, Service: service(1)}, protocol.CodeNotFound},
		"no key":               {protocol.CustomerNotice{Customer: alice, Title: text}, protocol.CodeInvalidParams},
		"no title":             {protocol.CustomerNotice{Customer: alice, Key: "k", Title: map[string]string{"fr": " "}}, protocol.CodeInvalidParams},
		"language":             {protocol.CustomerNotice{Customer: alice, Key: "k", Title: map[string]string{"de": "x"}}, protocol.CodeInvalidParams},
		"long":                 {protocol.CustomerNotice{Customer: alice, Key: "k", Title: map[string]string{"fr": strings.Repeat("é", 121)}}, protocol.CodeInvalidParams},
		"tone":                 {protocol.CustomerNotice{Customer: alice, Key: "k", Title: text, Tone: "bad"}, protocol.CodeInvalidParams},
		"address":              {protocol.CustomerNotice{Customer: alice, Key: "k", Title: text, Link: &protocol.Link{Path: "https://example.org"}}, protocol.CodeInvalidParams},
		"page not in manifest": {protocol.CustomerNotice{Customer: alice, Key: "k", Title: text, Link: &protocol.Link{Path: "other"}}, protocol.CodeInvalidParams},
		"place":                {protocol.CustomerNotice{Customer: alice, Key: "k", Title: text, Link: &protocol.Link{Portal: "admin"}}, protocol.CodeInvalidParams},
	} {
		if got := tell(c.n); !strings.Contains(got, fmt.Sprintf("(%d)", c.code)) {
			t.Errorf("%s: %s", name, got)
		}
	}
	if n := len(b.notices(alice)); n != 1 {
		t.Errorf("%d notices", n)
	}

	for i := range noticesDaily - 1 {
		if got := tell(protocol.CustomerNotice{Customer: alice, Key: fmt.Sprint("n", i), Title: text, Link: &protocol.Link{Portal: protocol.PlaceBackups}}); got != `ok: {"new":true}` {
			t.Fatal(got)
		}
	}
	if got := tell(protocol.CustomerNotice{Customer: alice, Key: "more", Title: text}); !strings.Contains(got, fmt.Sprint(protocol.CodeRateLimited)) {
		t.Errorf("too many: %s", got)
	}
	if got := tell(protocol.CustomerNotice{Customer: bob, Key: "job-1", Title: text}); got != `ok: {"new":true}` {
		t.Errorf("Bob: %s", got)
	}

	set, _ := b.st.PortalSettings(t.Context())
	set.Open = false
	if err := b.st.SavePortalSettings(t.Context(), set); err != nil {
		t.Fatal(err)
	}
	if got := tell(protocol.CustomerNotice{Customer: bob, Key: "closed", Title: text}); !strings.Contains(got, fmt.Sprint(protocol.CodeUnavailable)) {
		t.Errorf("closed: %s", got)
	}

	// Switched off: what it said goes away.
	if err := b.a.Disable(t.Context(), "keny", id); err != nil {
		t.Fatal(err)
	}
	b.until("no notice", func() bool { return len(b.notices(alice))+len(b.notices(bob)) == 0 })
}

func TestNotifyForbidden(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.customers()
	id := b.running("", portalPage)
	if got := b.ask(id, "call", protocol.MethodNotify+` {"customer":"`+alice+`","key":"k","title":{"fr":"x"}}`); !strings.Contains(got, fmt.Sprint(protocol.CodeForbidden)) || len(b.notices(alice)) != 0 {
		t.Errorf("without the permission: %s", got)
	}
}

// Who sends a form is read again from their access, never from the entry.
func TestCollaboratorForms(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.customers()
	id := b.running("entries", perms(PermPropose), forms, func(m *Manifest) {
		m.UI.PortalShared = true
		m.UI.PortalPages = []PortalPageDecl{{Path: "open", Label: "Open"}, {Path: "bills", Label: "Bills", OwnerOnly: true}}
	})
	b.until("the page", func() bool { return len(b.pages(alice)) == 1 })
	if p := b.pages(alice)[0]; !p.Shared || !p.Forms || p.More[0].OwnerOnly || !p.More[1].OwnerOnly {
		t.Errorf("page: %+v", p)
	}
	see, send := tenant.SeePage(id), tenant.SendPage(id)
	ended := time.Now().Add(-time.Hour)
	access := func(id string, edit func(*tenant.Access)) {
		a := tenant.Access{ID: id, Account: id, Customer: alice, Parent: "a", Rights: tenant.Rights{AllServices: true, Sections: []string{see, send}}, CreatedAt: time.Now()}
		edit(&a)
		if err := b.st.CreateClientAccess(t.Context(), a); err != nil {
			t.Fatal(err)
		}
	}
	access("sends", func(*tenant.Access) {})
	access("restarts", func(a *tenant.Access) { a.Sections = append(a.Sections, tenant.SecRestart) })
	access("saves", func(a *tenant.Access) { a.Sections = append(a.Sections, tenant.SecBackupMake) })
	access("reads", func(a *tenant.Access) { a.Sections = []string{see} })
	access("only sends", func(a *tenant.Access) { a.Sections = []string{send} })
	access("some services", func(a *tenant.Access) {
		a.AllServices, a.Services = false, []string{"clientxcms:main:101"}
	})
	access("ended", func(a *tenant.Access) { a.RevokedAt = &ended })
	access("orphan", func(a *tenant.Access) { a.Parent = "b" })
	access("elsewhere", func(a *tenant.Access) { a.Customer, a.Parent = bob, "b" })
	by := func(who, path, what string) tenant.Entry {
		t.Helper()
		now := time.Now()
		e := tenant.Entry{ID: tenant.NewID(), Extension: id, Customer: alice, Path: path, Form: "order", Lang: "fr", Values: order(what), Account: who, Access: who,
			State: tenant.EntryWaiting, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
		if err := b.st.SendEntry(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		b.until("the answer", func() bool {
			got, err := b.st.EntryByID(t.Context(), e.ID)
			e = got
			return err == nil && e.Over(time.Now())
		})
		return e
	}
	for who, want := range map[string]string{"sends": "true []", "restarts": "true [restart]", "a": "false []"} {
		if e := by(who, "", "who"); e.State != tenant.EntryDone || e.Message != want {
			t.Errorf("%s: %+v", who, e)
		}
	}
	if e := by("sends", "open", "who"); e.State != tenant.EntryDone {
		t.Errorf("another page: %+v", e)
	}
	if e := by("a", "bills", "who"); e.State != tenant.EntryDone {
		t.Errorf("the owner: %+v", e)
	}
	if e := by("sends", "bills", "who"); e.State != tenant.EntryFailed {
		t.Errorf("a page for the owner: %+v", e)
	}
	for _, who := range []string{"reads", "only sends", "some services", "ended", "orphan", "elsewhere", "unknown"} {
		if e := by(who, "", "who"); e.State != tenant.EntryFailed || e.Written {
			t.Errorf("%s: %+v", who, e)
		}
	}
	// An extension does not lend them what the owner did not give.
	if e := by("sends", "", "restart"); !strings.HasPrefix(e.Message, fmt.Sprintf(",false,%d", protocol.CodeForbidden)) {
		t.Errorf("restart without the right: %+v", e)
	}
	for _, who := range []string{"sends", "restarts"} {
		if e := by(who, "", "backup"); !strings.HasPrefix(e.Message, fmt.Sprintf(",false,%d", protocol.CodeForbidden)) {
			t.Errorf("backup by %s, without the right: %+v", who, e)
		}
	}
	if e := by("saves", "", "backup"); !strings.HasPrefix(e.Message, store.ProposalOpen+",true,0") {
		t.Errorf("backup: %+v", e)
	}
	if e := by("restarts", "", "restart"); !strings.HasPrefix(e.Message, store.ProposalOpen+",true,0") {
		t.Errorf("restart: %+v", e)
	}
}

// The form that asks for the key of another hoster is Cairn's, on a page of
// the portal only.
func TestTransferRequestBlock(t *testing.T) {
	ask := protocol.Block{Type: protocol.BlockTransferRequest, Service: "abc"}
	page := func(b ...protocol.Block) *protocol.View { return &protocol.View{Blocks: b} }
	if err := checkPortalView(page(ask), false, true, nil); err != nil {
		t.Error(err)
	}
	if checkPortalView(page(ask), true, false, nil) == nil {
		t.Error("without the permission")
	}
	if checkView(page(ask)) == nil {
		t.Error("in the console")
	}
	if checkPortalView(page(ask, ask), true, true, nil) == nil {
		t.Error("twice")
	}
	if checkPortalView(page(protocol.Block{Type: protocol.BlockTransferRequest}), true, true, nil) == nil {
		t.Error("without a service")
	}
	if !portalPerm(PermRequests, nil) {
		t.Error("the permission does not reach the program of a customer")
	}
	if err := probeManifest(func(m *Manifest) { m.Permissions = append(m.Permissions, PermRequests) }).Validate(); err == nil || !strings.Contains(err.Error(), PermRequests) {
		t.Errorf("without a page: %v", err)
	}
}

func TestPortalLinksAndCode(t *testing.T) {
	link := func(typ string, l protocol.Link) *protocol.View {
		return &protocol.View{Blocks: []protocol.Block{{Type: typ, Links: []protocol.Link{l}}}}
	}
	for _, p := range protocol.PortalPlaces {
		v := link("links", protocol.Link{Label: "x", Portal: p})
		if err := checkPortalView(v, false, false, []string{""}); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		if checkView(v) == nil {
			t.Errorf("%s: accepted in the console", p)
		}
	}
	if err := checkPortalView(link("links", protocol.Link{Portal: "services", Service: "abc"}), false, false, nil); err != nil {
		t.Error(err)
	}
	for name, v := range map[string]*protocol.View{
		"tab": link("tabs", protocol.Link{Portal: "home"}), "unknown": link("links", protocol.Link{Portal: "https://example.org"}),
		"path too": link("links", protocol.Link{Portal: "home", Path: "x"}), "service alone": link("links", protocol.Link{Service: "x"}),
		"service elsewhere": link("links", protocol.Link{Portal: "backups", Service: "x"}),
	} {
		if checkPortalView(v, false, false, []string{"", "x"}) == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	file := "a = 1\n\n  b = 2\n"
	v := &protocol.View{Blocks: []protocol.Block{{Type: "code", Title: "velocity.toml", Text: file}}}
	if err := checkView(v); err != nil || v.Blocks[0].Text != file {
		t.Errorf("%v %+v", err, v)
	}
	long := &protocol.View{Blocks: []protocol.Block{{Type: "code", Text: strings.Repeat("x", maxCode)}}}
	if err := checkView(long); err != nil || len(long.Blocks[0].Text) != maxCode {
		t.Errorf("16 KiB: %v", err)
	}
	for _, text := range []string{"", " \n", strings.Repeat("x", maxCode+1)} {
		if checkView(&protocol.View{Blocks: []protocol.Block{{Type: "code", Text: text}}}) == nil {
			t.Errorf("%d bytes accepted", len(text))
		}
	}
}

func TestSharedManifest(t *testing.T) {
	parse := func(ui UI) error {
		_, err := ParseManifest(manifestJSON(t, probeManifest(func(m *Manifest) {
			m.UI, m.Permissions = &ui, []string{PermPortal, PermNotify}
		})))
		return err
	}
	pages := []PortalPageDecl{{Path: "bills", Label: "Bills", OwnerOnly: true}}
	if err := parse(UI{Portal: "x", PortalShared: true, PortalPages: pages}); err != nil {
		t.Error(err)
	}
	if parse(UI{Portal: "x", PortalPages: pages}) == nil {
		t.Error("owner_only without portal_shared")
	}
	if parse(UI{PortalShared: true}) == nil {
		t.Error("portal_shared without a page")
	}
}
