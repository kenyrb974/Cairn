package extension

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

const (
	alice = "clientxcms:main:7"
	bob   = "clientxcms:main:8"
	carol = "clientxcms:main:9" // has no access to the portal
)

func portalPage(m *Manifest) {
	m.UI.Portal = "Mon résumé"
	m.Permissions = append(m.Permissions, PermPortal)
}

// customers: Alice and Bob may open the portal, with one service each.
func (b *bench) customers() {
	b.t.Helper()
	inv := sampleInventory(time.Now().Add(-time.Minute))
	ref := func(sys, inst, id string) core.SourceRef { return core.SourceRef{System: sys, Instance: inst, ID: id} }
	inv.Customers = append(inv.Customers, core.Customer{Ref: ref("clientxcms", "main", "8"), Name: "Bob", Email: "bob@example.net"},
		core.Customer{Ref: ref("clientxcms", "main", "9"), Name: "Carol", Email: "carol@example.net"})
	inv.Services = []core.Service{
		{Ref: ref("clientxcms", "main", "101"), CustomerID: "7", Name: "svc-alice", Status: core.StatusActive},
		{Ref: ref("clientxcms", "main", "102"), CustomerID: "8", Name: "svc-bob", Status: core.StatusActive},
		{Ref: ref("clientxcms", "main", "103"), CustomerID: "9", Name: "svc-carol", Status: core.StatusActive},
	}
	inv.Servers = append(inv.Servers, core.Server{Ref: ref("pterodactyl", "eu", "2"), Name: "srv-bob"})
	b.portalFor(inv)
}

// portalFor saves inv and opens the portal to Alice and Bob.
func (b *bench) portalFor(inv *core.Inventory) {
	b.t.Helper()
	ref := func(sys, inst, id string) core.SourceRef { return core.SourceRef{System: sys, Instance: inst, ID: id} }
	inv.Links = []core.Link{{Service: ref("clientxcms", "main", "101"), Server: ref("pterodactyl", "eu", "1"), Method: "external_id"},
		{Service: ref("clientxcms", "main", "102"), Server: ref("pterodactyl", "eu", "2"), Method: "external_id"}}
	ctx := b.t.Context()
	for _, err := range []error{
		b.st.SaveInventory(ctx, inv),
		b.st.SavePortalSettings(ctx, tenant.Settings{Open: true, PublicURL: "https://c.example"}),
		b.st.CreateClientAccess(ctx, tenant.Access{ID: "a", Account: "a", Customer: alice, Rights: tenant.OwnerRights(), CreatedAt: time.Now()}),
		b.st.CreateClientAccess(ctx, tenant.Access{ID: "b", Account: "b", Customer: bob, Rights: tenant.OwnerRights(), CreatedAt: time.Now()}),
	} {
		if err != nil {
			b.t.Fatal(err)
		}
	}
}

func (b *bench) pages(customer string) []tenant.Page {
	b.t.Helper()
	list, err := b.st.PortalPages(context.Background(), customer)
	if err != nil {
		b.t.Fatal(err)
	}
	return list
}

func (b *bench) until(what string, ok func() bool) {
	b.t.Helper()
	for end := time.Now().Add(patience); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			log, _ := ReadLog(b.a.Dir, probeID, 30)
			b.t.Fatalf("waiting for %s\n%s", what, strings.Join(log, "\n"))
		}
	}
}

// The page of a customer is drawn by a process that was only ever given
// their data, and that cannot ask for more, whatever the extension may read
// elsewhere.
func TestPortalPagesAreApart(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.customers()
	id := b.running("", perms(PermInfra, PermCustomers, PermSources, PermIssues, PermAlerts, "network:example.org"), portalPage)
	b.until("both pages", func() bool { return len(b.pages(alice)) == 1 && len(b.pages(bob)) == 1 })
	if got := b.pages(carol); len(got) != 0 {
		t.Errorf("a page for someone without access: %+v", got)
	}
	for _, tc := range []struct {
		customer, theirs string
		others           []string
	}{
		{alice, "svc-alice", []string{"svc-bob", "srv-bob", "Bob", "Carol", bob, carol}},
		{bob, "svc-bob", []string{"svc-alice", "alpha", "Alice", "Carol", alice, carol}},
	} {
		p := b.pages(tc.customer)[0]
		if p.Extension != id || p.Label != "Mon résumé" || p.Views["fr"].Title != "fr" || p.Views["en"].Title != "en" {
			t.Errorf("page: %+v", p)
		}
		raw, _ := json.Marshal(p)
		text := string(raw)
		if !strings.Contains(text, tc.theirs) {
			t.Errorf("%s: without %s: %s", tc.customer, tc.theirs, text)
		}
		for _, o := range tc.others {
			if strings.Contains(text, o) {
				t.Errorf("%s: holds %q: %s", tc.customer, o, text)
			}
		}
		// First call in its process: no other customer came before.
		if !strings.Contains(p.Views["fr"].Blocks[1].Text, "calls=1 perms=[portal:page network:example.org]") &&
			!strings.Contains(p.Views["fr"].Blocks[1].Text, "calls=1 perms=[network:example.org portal:page]") {
			t.Errorf("%s: %s", tc.customer, p.Views["fr"].Blocks[1].Text)
		}
		refused := 0
		for _, bl := range p.Views["fr"].Blocks[2:] {
			if method, code, _ := strings.Cut(bl.Text, "="); method != protocol.MethodFetch {
				if code != "-32002" {
					t.Errorf("%s: %s, want forbidden", tc.customer, bl.Text)
				}
				refused++
			}
		}
		if refused != 14 {
			t.Errorf("%s: %d refusals", tc.customer, refused)
		}
	}
	// The program that runs all the time keeps its permissions.
	if got := b.ask(id, "call", `inventory.list {"kind":"services"}`); !strings.Contains(got, "svc-carol") {
		t.Errorf("main process: %s", got)
	} else if !strings.Contains(strings.ReplaceAll(got, `\`, ""), `"server":"pterodactyl:eu:2"`) {
		t.Errorf("without the server of the service: %s", got)
	}
	// Switched off: nothing stays for customers.
	if err := b.a.Disable(t.Context(), "keny", id); err != nil {
		t.Fatal(err)
	}
	b.until("no page", func() bool { return len(b.pages(alice))+len(b.pages(bob)) == 0 })
}

// One customer's failure is not another's, and no page is made without the
// permission or while the portal is closed.
func TestPortalPageFailures(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	t.Run("one customer", func(t *testing.T) {
		b := newBench(t, fast)
		b.customers()
		b.running("portal-fail:"+alice, portalPage)
		b.until("the page of Bob", func() bool { return len(b.pages(bob)) == 1 })
		if len(b.pages(alice)) != 0 {
			t.Error("a failed page was saved")
		}
		if log, _ := ReadLog(b.a.Dir, probeID, 50); !strings.Contains(strings.Join(log, "\n"), "non préparée pour "+alice) {
			t.Errorf("not in the journal: %q", log)
		}
	})
	for mode, want := range map[string]string{"portal-links": "elsewhere", "portal-hang": "à temps", "portal-eat": "mémoire"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "portal-eat" && runtime.GOOS == "windows" {
				t.Skip("Windows stops the program itself")
			}
			timing := fast
			if mode == "portal-hang" {
				timing.Call = time.Second
			}
			b := newBench(t, timing)
			b.customers()
			id := b.running(mode, portalPage)
			b.until("the failure", func() bool {
				log, _ := ReadLog(b.a.Dir, probeID, 50)
				return strings.Contains(strings.Join(log, "\n"), "non préparée")
			})
			log, _ := ReadLog(b.a.Dir, probeID, 50)
			if !strings.Contains(strings.Join(log, "\n"), want) && mode != "portal-eat" {
				t.Errorf("%q: %q", want, log)
			}
			if b.status(id).State != StateRunning || len(b.pages(alice)) != 0 {
				t.Error("the page took the extension with it, or was saved")
			}
		})
	}
	t.Run("no permission", func(t *testing.T) {
		if err := probeManifest(func(m *Manifest) { m.UI.Portal = "X" }).Validate(); err == nil || !strings.Contains(err.Error(), PermPortal) {
			t.Errorf("manifest: %v", err)
		}
	})
	t.Run("closed", func(t *testing.T) {
		b := newBench(t, fast)
		b.customers()
		if err := b.st.SavePortalSettings(t.Context(), tenant.Settings{}); err != nil {
			t.Fatal(err)
		}
		b.running("", portalPage)
		time.Sleep(20 * fast.Poll)
		if len(b.pages(alice)) != 0 {
			t.Error("a page while the portal is closed")
		}
	})
}

func forms(m *Manifest) {
	portalPage(m)
	m.Permissions = append(m.Permissions, PermEntries)
}

// send does what the portal does, and waits for the answer.
func (b *bench) send(id, customer, form string, values map[string]string) tenant.Entry {
	b.t.Helper()
	return b.sendFrom(id, customer, "", form, values)
}

func (b *bench) sendFrom(id, customer, path, form string, values map[string]string) tenant.Entry {
	b.t.Helper()
	b.until("the page of "+customer, func() bool { return len(b.pages(customer)) == 1 })
	now := time.Now()
	e := tenant.Entry{ID: tenant.NewID(), Extension: id, Customer: customer, Path: path, Form: form, Lang: "fr", Values: values, State: tenant.EntryWaiting, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := b.st.SendEntry(b.t.Context(), e); err != nil {
		b.t.Fatal(err)
	}
	b.until("the answer", func() bool {
		e, _ = b.st.EntryByID(context.Background(), e.ID)
		return e.Over(time.Now())
	})
	if len(e.Values) > 0 {
		b.t.Errorf("what was typed is still there: %v", e.Values)
	}
	return e
}

func order(what string) map[string]string { return map[string]string{"what": what, "id": "7"} }

// A form of a customer is handled by a process that knows them only, whose
// storage holds nothing of the others.
func TestPortalForms(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	timing := fast
	timing.Call = 10 * time.Second // more than fifty writes, on a slow machine; one form waits for the end of it
	b := newBench(t, timing)
	b.customers()
	id := b.running("entries", perms(PermInfra, PermCustomers, PermAlerts, PermEvents), forms, func(m *Manifest) { m.Events = []string{protocol.EventPortalForm} })
	b.ask(id, "call", `storage.set {"key":"secret","value":"x"}`)

	if e := b.send(id, bob, "order", order("bob-thing")); e.Message != "took bob-thing 7" || !e.Written {
		t.Fatalf("%+v", e)
	}
	mine := func(customer string) string { return b.pages(customer)[0].Views["en"].Blocks[0].Text }
	if mine(bob) != "mine=bob-thing" { // already drawn again
		t.Errorf("page of Bob: %s", mine(bob))
	}
	b.wait(id, "the event", func(store.ExtensionStatus) bool {
		v, _ := b.st.ExtensionData(t.Context(), id, "event:portal.form")
		return strings.Contains(string(v), bob) && strings.Contains(string(v), "order") && !strings.Contains(string(v), "bob-thing")
	})
	if e := b.send(id, alice, "order", order("others")); e.Message != "false,0 false,0 false,0 [],0 -32002 -32002 -32002 -32002 -32002 -32002" {
		t.Errorf("reached: %+v", e)
	}
	if mine(alice) != "mine=" {
		t.Errorf("page of Alice: %s", mine(alice))
	}
	// The main program sees and changes them; the page follows.
	if got := b.ask(id, "call", `storage.get {"key":"`+protocol.CustomerKey(bob, "order")+`"}`); !strings.Contains(got, "bob-thing") {
		t.Errorf("main process: %s", got)
	}
	b.ask(id, "call", `storage.set {"key":"`+protocol.CustomerKey(bob, "order")+`","value":"ready"}`)
	b.until("the page to follow", func() bool { return mine(bob) == "mine=ready" })

	if e := b.send(id, alice, "order", order("fill")); e.Message != "51 -32004 -32004" {
		t.Errorf("quota: %+v", e)
	}
	if e := b.send(id, alice, "order", order("wrong")); e.State != tenant.EntryDone || e.Errors["what"] != "not this one" {
		t.Errorf("refused: %+v", e)
	}
	for what, values := range map[string]map[string]string{"crash": order("crash"), "hang": order("hang")} {
		if e := b.send(id, alice, "order", values); e.State != tenant.EntryFailed || e.Message != entryFailed {
			t.Errorf("%s: %+v", what, e)
		}
	}
	// The portal is exposed: what it says is checked again.
	for what, values := range map[string]map[string]string{"hidden field": {"what": "x", "id": "8"}, "nothing": {"id": "7"}, "extra": {"what": "x", "id": "7", "more": "1"}} {
		if e := b.send(id, alice, "order", values); e.State != tenant.EntryFailed || e.Message != entryChanged {
			t.Errorf("%s: %+v", what, e)
		}
	}
	if e := b.send(id, alice, "nothing", order("x")); e.Message != entryChanged {
		t.Errorf("unknown form: %+v", e)
	}
	if err := b.st.RevokeClientAccess(t.Context(), "a", time.Now()); err != nil {
		t.Fatal(err)
	}
	if e := b.send(id, alice, "order", order("x")); e.State != tenant.EntryFailed || e.Message != entryUnavailable {
		t.Errorf("no access any more: %+v", e)
	}
	if b.status(id).State != StateRunning {
		t.Error("a form took the extension with it")
	}
	if err := b.a.Disable(t.Context(), "keny", id); err != nil {
		t.Fatal(err)
	}
}

func TestPortalFormsRefused(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	for mode, tc := range map[string]struct {
		edit func(*Manifest)
		want string
	}{"entries": {portalPage, "non préparée"}, "entries-right": {forms, "droits de l'équipe"}} {
		t.Run(mode, func(t *testing.T) {
			b := newBench(t, fast)
			b.customers()
			b.running(mode, tc.edit)
			b.until("the refusal", func() bool {
				log, _ := ReadLog(b.a.Dir, probeID, 50)
				return strings.Contains(strings.Join(log, "\n"), tc.want)
			})
			if len(b.pages(alice)) != 0 {
				t.Error("the page was saved")
			}
		})
	}
	if err := probeManifest(func(m *Manifest) { m.Permissions = append(m.Permissions, PermEntries) }).Validate(); err == nil || !strings.Contains(err.Error(), PermEntries) {
		t.Errorf("manifest: %v", err)
	}
}

// More pages: each is asked for by its path, saved with the main one, and
// has its own forms.
func TestPortalSubPages(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	more := func(m *Manifest) {
		m.UI.PortalPages = []PortalPageDecl{{Path: "orders", Label: "Commandes"}, {Path: "orders/old", Label: "Anciennes", Under: "orders"}}
		m.UI.PortalWidget = "Vos commandes"
		m.Translations = map[string]map[string]string{"en": {"Commandes": "Orders", "Vos commandes": "Your orders"}}
	}
	t.Run("drawn", func(t *testing.T) {
		b := newBench(t, fast)
		b.customers()
		b.running("", portalPage, more)
		b.until("the pages", func() bool { return len(b.pages(alice)) == 1 && len(b.pages(bob)) == 1 })
		p := b.pages(alice)[0]
		if len(p.More) != 2 || p.More[0].LabelIn("en") != "Orders" || p.More[0].LabelIn("fr") != "Commandes" || p.More[1].LabelIn("en") != "Anciennes" {
			t.Fatalf("pages: %+v", p.More)
		}
		for path, want := range map[string]string{"": `{"lang":"en"`, "orders": `{"path":"orders","lang":"en"`, "orders/old": `{"path":"orders/old","lang":"en"`} {
			sub, ok := p.Open(path)
			if text := sub.Views["en"].Blocks[0].Text; !ok || !strings.HasPrefix(text, want) || !strings.Contains(text, "svc-alice") || strings.Contains(text, "svc-bob") {
				t.Errorf("%q: %s", path, text)
			}
		}
		if entry, tabs := p.Tabs("orders/old"); entry != "orders" || len(tabs) != 2 || tabs[0].Path != "orders" || tabs[1].Path != "orders/old" {
			t.Errorf("tabs: %q %+v", entry, tabs)
		}
		if entry, tabs := p.Tabs(""); entry != "" || tabs != nil {
			t.Errorf("tabs of the main page: %q %+v", entry, tabs)
		}
		if h := p.Home; h == nil || h.LabelIn("en") != "Your orders" || !strings.Contains(h.Views["fr"].Blocks[0].Text, "home of "+alice) {
			t.Errorf("home: %+v", h)
		}
		if _, ok := p.Open("nowhere"); ok {
			t.Error("a page nobody declared")
		}
	})
	t.Run("forms", func(t *testing.T) {
		b := newBench(t, fast)
		b.customers()
		id := b.running("entries", forms, more)
		if e := b.sendFrom(id, alice, "orders", "order", order("thing")); e.Message != "took thing 7 orders" {
			t.Errorf("%+v", e)
		}
		if e := b.sendFrom(id, alice, "nowhere", "order", order("thing")); e.State != tenant.EntryFailed || e.Message != entryChanged {
			t.Errorf("unknown page: %+v", e)
		}
	})
	for name, edit := range map[string]func(*Manifest){
		"no main page": func(m *Manifest) { m.UI.PortalPages = []PortalPageDecl{{Path: "a", Label: "A"}} },
		"twice": func(m *Manifest) {
			portalPage(m)
			m.UI.PortalPages = []PortalPageDecl{{Path: "a", Label: "A"}, {Path: "a", Label: "B"}}
		},
		"path": func(m *Manifest) { portalPage(m); m.UI.PortalPages = []PortalPageDecl{{Path: "../a", Label: "A"}} },
		"tab of a tab": func(m *Manifest) {
			portalPage(m)
			m.UI.PortalPages = []PortalPageDecl{{Path: "a", Label: "A", Under: "/"}, {Path: "b", Label: "B", Under: "a"}}
		},
		"tab of nothing": func(m *Manifest) {
			portalPage(m)
			m.UI.PortalPages = []PortalPageDecl{{Path: "a", Label: "A", Under: "gone"}}
		},
		"block without a page": func(m *Manifest) { m.UI.PortalWidget = "A" },
		"no label":             func(m *Manifest) { portalPage(m); m.UI.PortalPages = []PortalPageDecl{{Path: "a", Label: ""}} },
	} {
		if probeManifest(edit).Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// An entry taken by a Cairn that stopped is not handled again.
func TestPortalFormInterrupted(t *testing.T) {
	st := memory.New()
	now := time.Now()
	for _, e := range []tenant.Entry{{ID: "run", Extension: "x", State: tenant.EntryRunning, CreatedAt: now}, {ID: "old", Extension: "x", State: tenant.EntryWaiting, CreatedAt: now.Add(-time.Hour)}} {
		if err := st.SendEntry(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	s := &Supervisor{Store: st, Portal: st, Now: time.Now, Logf: t.Logf, Timing: Timing{Entries: time.Millisecond}}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	s.watchEntries(ctx)
	for _, id := range []string{"run", "old"} {
		if e, err := st.EntryByID(t.Context(), id); err != nil || e.State != tenant.EntryFailed {
			t.Errorf("%s: %+v %v", id, e, err)
		}
	}
}
