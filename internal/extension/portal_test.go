package extension

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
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
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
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
		if refused != 10 {
			t.Errorf("%s: %d refusals", tc.customer, refused)
		}
	}
	// The program that runs all the time keeps its permissions.
	if got := b.ask(id, "call", `inventory.list {"kind":"services"}`); !strings.Contains(got, "svc-carol") {
		t.Errorf("main process: %s", got)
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
	for mode, want := range map[string]string{"portal-links": "links", "portal-hang": "à temps", "portal-eat": "mémoire"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "portal-eat" && runtime.GOOS == "windows" {
				t.Skip("Windows stops the program itself")
			}
			timing := fast
			timing.Call = time.Second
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
