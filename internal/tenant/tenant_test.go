package tenant_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

var now = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func ref(system, id string) core.SourceRef {
	return core.SourceRef{System: system, Instance: "main", ID: id}
}

// inventory: Alice (1) has a service on server 10, Bob (2) one on 20.
func inventory() *core.Inventory {
	b := func(id, server string) core.Backup {
		target := ref("pterodactyl", server)
		return core.Backup{Ref: ref("s3", id), Name: id, Location: "secret-bucket", CreatedAt: now.Add(-time.Hour), Size: 100, Status: core.BackupOK, Target: &target}
	}
	return &core.Inventory{
		CollectedAt: now,
		Customers: []core.Customer{
			{Ref: ref("clientxcms", "1"), Email: "alice@example.net", Name: "Alice"},
			{Ref: ref("clientxcms", "2"), Email: "bob@example.net", Name: "Bob"},
		},
		Services: []core.Service{
			{Ref: ref("clientxcms", "100"), CustomerID: "1", CustomerEmail: "alice@example.net", Name: "mc-alice", Product: "12", Status: core.StatusActive, DueDate: now.AddDate(0, 0, 20)},
			{Ref: ref("clientxcms", "200"), CustomerID: "2", CustomerEmail: "bob@example.net", Name: "mc-bob", Product: "Minecraft 4G", Status: core.StatusActive, DueDate: now.AddDate(0, 0, 3)},
		},
		Servers: []core.Server{
			{Ref: ref("pterodactyl", "10"), Name: "srv-alice", NodeID: "node-paris", OwnerEmail: "alice@example.net",
				Endpoints: []netip.AddrPort{netip.MustParseAddrPort("8.8.4.4:25565"), netip.MustParseAddrPort("10.0.0.5:25565"), netip.MustParseAddrPort("100.64.1.2:25565")}},
			{Ref: ref("pterodactyl", "20"), Name: "srv-bob"},
		},
		Links: []core.Link{
			{Service: ref("clientxcms", "100"), Server: ref("pterodactyl", "10"), Method: "external_id"},
			{Service: ref("clientxcms", "200"), Server: ref("pterodactyl", "20"), Method: core.LinkProbable},
		},
		Backups: []core.Backup{b("bk-alice", "10"), b("bk-bob", "20")},
	}
}

func owner(customer string) tenant.Access {
	return tenant.Access{ID: "a" + customer, Account: "acc" + customer, Customer: "clientxcms:main:" + customer, Rights: tenant.OwnerRights(), CreatedAt: now}
}

func dump(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestViewHoldsOnlyWhatIsTheirs(t *testing.T) {
	ix := tenant.NewIndex(inventory(), nil, nil)
	alice, err := ix.View(owner("1"), now)
	if err != nil || len(alice.Services) != 1 {
		t.Fatalf("alice: %+v, %v", alice, err)
	}
	s := alice.Services[0]
	if s.Name != "mc-alice" || s.Product != "" || s.Server == nil || s.Server.Name != "srv-alice" || len(s.Server.Addresses) != 1 || len(s.Backups.List) != 1 {
		t.Errorf("service: %+v", s)
	}
	out := dump(t, alice)
	for _, secret := range []string{"bob", "10.0.0.5", "100.64", "node-paris", "secret-bucket", "clientxcms", "pterodactyl"} {
		if strings.Contains(out, secret) {
			t.Errorf("the view of Alice holds %q: %s", secret, out)
		}
	}
	bob, err := ix.View(owner("2"), now)
	if err != nil || len(bob.Services) != 1 || strings.Contains(dump(t, bob), "alice") {
		t.Fatalf("bob: %+v, %v", bob, err)
	}
	if b := bob.Services[0]; b.Server != nil || b.Backups.List != nil {
		t.Errorf("a likely link gave Bob a server: %+v", b)
	}
	if _, ok := bob.Service(tenant.ID("clientxcms:main:100")); ok {
		t.Error("Bob opens the service of Alice by its id")
	}
	if _, ok := bob.ServiceRefs([]string{tenant.ID("clientxcms:main:100")}); ok {
		t.Error("Bob may share the service of Alice")
	}
}

// A server an extension brought: only what the extension may do is offered,
// and only for the backups that extension keeps itself.
func TestServerOfAnExtension(t *testing.T) {
	for _, does := range [][]string{nil, {core.DoesRestart}, {core.DoesRestart, core.DoesBackups}} {
		inv := inventory()
		srv := core.SourceRef{System: core.SystemExtension, Instance: "org.x", ID: "7"}
		inv.Servers = append(inv.Servers, core.Server{Ref: srv, Name: "box", Does: does})
		for i := range inv.Links {
			if inv.Links[i].Service.ID == "100" {
				inv.Links[i].Server = srv
			}
		}
		own := core.SourceRef{System: core.SystemExtension, Instance: "org.x/backups", ID: "b1"}
		other := core.SourceRef{System: core.SystemExtension, Instance: "org.y/backups", ID: "b1"}
		inv.Backups = nil
		for _, r := range []core.SourceRef{own, other} {
			inv.Backups = append(inv.Backups, core.Backup{Ref: r, Name: r.ID, Status: core.BackupOK, CreatedAt: now.Add(-time.Hour), Target: &srv})
		}
		v, err := tenant.NewIndex(inv, nil, nil).View(owner("1"), now)
		if err != nil {
			t.Fatal(err)
		}
		s := v.Services[0]
		if s.CanAct(tenant.ActionRestart) != (len(does) > 0) || s.CanAct(tenant.ActionBackup) != (len(does) > 1) || s.CanAct(tenant.ActionRestore) != (len(does) > 1) {
			t.Errorf("%v: %+v", does, s.Server)
		}
		if s.CanAct(tenant.ActionLock) {
			t.Error("an extension has no way to protect a backup")
		}
		if _, ok := s.Backup(tenant.BackupID(own)); !ok {
			t.Error("its own backup cannot be named")
		}
		if _, ok := s.Backup(tenant.BackupID(other)); ok {
			t.Error("the backup of another extension can be restored")
		}
	}
}

// The page of an extension shows the backups, not where they are kept.
func TestBackupsForExtensions(t *testing.T) {
	inv := inventory()
	inv.Backups = inv.Backups[:0]
	target := ref("pterodactyl", "10")
	for i := range 60 {
		inv.Backups = append(inv.Backups, core.Backup{Ref: ref("pterodactyl-backups", fmt.Sprint("native-", i)), Name: fmt.Sprint("n", i), Location: "secret-store",
			CreatedAt: now.Add(-time.Duration(i) * time.Hour), Size: 7, Status: core.BackupOK, Protected: i == 1, Target: &target})
	}
	inv.Backups[0].Status = core.BackupRunning
	inv.Backups[2].Verified = "failed"
	v, err := tenant.NewIndex(inv, nil, nil).View(owner("1"), now)
	if err != nil {
		t.Fatal(err)
	}
	p := v.Protocol("x").Services[0]
	if b := p.Backups; len(b) != 50 || !b[0].Running || b[0].ID != "" || !b[1].Protected || b[1].ID != tenant.BackupID(inv.Backups[1].Ref) || b[1].Bytes != 7 || !b[2].Failed || b[2].Verified != "failed" || b[3].Failed || b[3].Protected {
		t.Errorf("%+v", b)
	}
	if out := dump(t, p); strings.Contains(out, "native-") || strings.Contains(out, "secret-store") {
		t.Errorf("a place shows: %s", out)
	}
}

// What is stored for the portal gives the same views as the inventory and
// holds nothing internal.
func TestStoredIndex(t *testing.T) {
	inv := inventory()
	inv.Services = append(inv.Services, core.Service{Ref: ref("clientxcms", "300"), CustomerID: "gone", Name: "nobody-s"})
	inv.Tunnels = []core.Tunnel{{Ref: ref("cloudflare", "t"), Name: "tunnel-secret", RoutesRead: true, Routes: []core.TunnelRoute{{Hostname: "play.example.org", Service: "http://10.9.9.9:80"}}}}
	ix := tenant.NewIndex(inv, map[string]string{"play.example.org": "clientxcms:main:100"}, []tenant.Panel{{Source: "pterodactyl:main", URL: "https://panel.example.com"}})
	raw := dump(t, ix)
	for _, secret := range []string{"@example.net", "10.0.0.5", "10.9.9.9", "100.64", "node-paris", "secret-bucket", "tunnel-secret", "pterodactyl", "srv-bob", "nobody-s"} {
		if strings.Contains(raw, secret) {
			t.Errorf("the stored index holds %q: %s", secret, raw)
		}
	}
	var back tenant.Index
	if err := json.Unmarshal([]byte(raw), &back); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"1", "2"} {
		for _, at := range []time.Time{now, now.AddDate(0, 1, 0)} { // later, the backups are late
			want, err := ix.View(owner(c), at)
			got, err2 := back.View(owner(c), at)
			if err != nil || err2 != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("customer %s: %+v, %v, want %+v, %v", c, got, err2, want, err)
			}
		}
	}
	v, _ := back.View(owner("1"), now.AddDate(0, 1, 0))
	if s := v.Services[0]; !s.Backups.Known || !s.Backups.Late || len(s.Hosts) != 1 {
		t.Errorf("service: %+v", s)
	}
	if back.CustomerByEmail(" ALICE@example.net") != "clientxcms:main:1" || back.CustomerByEmail("") != "" || back.CustomerByEmail("x@example.net") != "" {
		t.Error("customer by address")
	}
	if err := json.Unmarshal([]byte(`{"format":99}`), &back); !errors.Is(err, tenant.ErrFormat) {
		t.Errorf("another format: %v", err)
	}
}

func TestUnknownCustomerSeesNothing(t *testing.T) {
	ix := tenant.NewIndex(inventory(), nil, nil)
	for _, c := range []string{"", "1", "clientxcms:main:3", "clientxcms:other:1", "whmcs:main:1"} {
		a := owner("1")
		a.Customer = c
		if v, err := ix.View(a, now); !errors.Is(err, tenant.ErrNoCustomer) || v != nil {
			t.Errorf("customer %q: %+v, %v", c, v, err)
		}
	}
}

// The number of the billing system decides. The address only does for
// inventories read by an older version, and only when it is not shared.
func TestOwnership(t *testing.T) {
	count := func(inv *core.Inventory, c string) int {
		v, err := tenant.NewIndex(inv, nil, nil).View(owner(c), now)
		if err != nil {
			t.Fatal(err)
		}
		return len(v.Services)
	}
	inv := inventory()
	inv.Services[1].CustomerEmail = "alice@example.net" // Bob's service, address changed at the billing
	if count(inv, "1") != 1 || count(inv, "2") != 1 {
		t.Error("an address won over the customer number")
	}
	inv = inventory()
	inv.Services[0].CustomerID, inv.Services[1].CustomerID = "", ""
	if count(inv, "1") != 1 || count(inv, "2") != 1 {
		t.Error("older inventory not read by address")
	}
	inv.Customers[1].Email = "Alice@example.net"
	if n := count(inv, "1"); n != 0 {
		t.Errorf("a shared address gave %d services", n)
	}
	inv = inventory()
	inv.Services[0].CustomerID, inv.Services[0].CustomerEmail, inv.Customers[0].Email = "", "", ""
	if n := count(inv, "1"); n != 0 {
		t.Errorf("an empty address gave %d services", n)
	}
	inv = inventory()
	inv.Services[1].Ref.Instance, inv.Services[1].CustomerID = "other", "1"
	if n := count(inv, "1"); n != 1 {
		t.Errorf("a number of another billing system counted: %d", n)
	}
}

func TestCollaboratorRights(t *testing.T) {
	inv := inventory()
	inv.Services = append(inv.Services, core.Service{Ref: ref("clientxcms", "101"), CustomerID: "1", Name: "web-alice"})
	ix := tenant.NewIndex(inv, nil, nil)
	a := owner("1")
	a.Rights = tenant.Rights{Sections: []string{tenant.SecBackups}, Services: []string{"clientxcms:main:101", "clientxcms:main:200"}}
	v, err := ix.View(a, now)
	if err != nil || len(v.Services) != 1 || v.Services[0].Name != "web-alice" {
		t.Fatalf("%+v, %v", v, err)
	}
	if a.Can(tenant.SecServices) || !a.Can(tenant.SecBackups) {
		t.Error("sections")
	}
}

// A customer who names their service like someone's hostname gets nothing.
func TestHostNames(t *testing.T) {
	inv := inventory()
	inv.Services[1].Name = "alice.example.org"
	inv.Tunnels = nil
	manual := map[string]string{"play.alice.example.org": "clientxcms:main:100"}
	ix := tenant.NewIndex(inv, manual, nil)
	bob, _ := ix.View(owner("2"), now)
	if len(bob.Services[0].Hosts) != 0 {
		t.Errorf("Bob: %+v", bob.Services[0].Hosts)
	}
}

// An extension learns how a name leads to the server, not where the record
// points: the target may be a machine of the hoster.
func TestNamesForExtensions(t *testing.T) {
	inv := inventory()
	inv.Records = []core.DNSRecord{
		{Ref: ref("cloudflare", "1"), Type: "SRV", Name: "_minecraft._tcp.play.example.org", Target: "node-paris.example.org", Port: 25565, Zone: "example.org"},
		{Ref: ref("cloudflare", "2"), Type: "CNAME", Name: "map.example.org", Target: "elsewhere.example.com", Zone: "example.org", Proxied: true},
	}
	ix := tenant.NewIndex(inv, map[string]string{"play.example.org": "clientxcms:main:100", "map.example.org": "clientxcms:main:100"}, nil)
	v, err := ix.View(owner("1"), now)
	if err != nil {
		t.Fatal(err)
	}
	got := v.Protocol("x").Services[0]
	want := []protocol.PortalName{{Name: "map.example.org", Web: true},
		{Name: "play.example.org", Direct: true, Ports: []protocol.PortalPort{{Service: "_minecraft._tcp", Port: 25565}}}}
	if !reflect.DeepEqual(got.Names, want) {
		t.Errorf("names: %+v", got.Names)
	}
	if out := dump(t, got); strings.Contains(out, "node-paris") || strings.Contains(out, "elsewhere") {
		t.Errorf("a target shows: %s", out)
	}
}

func TestLifeOfAnAccess(t *testing.T) {
	ctx, st := context.Background(), memory.New()
	invite := func(email string, r tenant.Rights, parent string) (string, tenant.Invite, error) {
		secret, i, err := tenant.NewInvite(email, "clientxcms:main:1", r, parent, "test", now)
		if err == nil {
			err = tenant.Send(ctx, st, i, now)
		}
		return secret, i, err
	}
	secret, _, err := invite(" Alice@Example.net ", tenant.OwnerRights(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := invite("alice@example.net", tenant.OwnerRights(), ""); !errors.Is(err, tenant.ErrInvited) {
		t.Errorf("second invite: %v", err)
	}
	i, err := tenant.OpenInvite(ctx, st, secret, now)
	if err != nil || i.Email != "alice@example.net" {
		t.Fatalf("%+v, %v", i, err)
	}
	if _, err := tenant.OpenInvite(ctx, st, secret, now.Add(tenant.InviteTTL)); err == nil {
		t.Error("expired invite opened")
	}
	alice, ownerAccess, err := tenant.Join(ctx, st, i, "Alice", "hash", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tenant.OpenInvite(ctx, st, secret, now); err == nil {
		t.Error("invite opened twice")
	}
	if _, err := tenant.Accept(ctx, st, i, tenant.Account{ID: "x", Email: i.Email}, now); !errors.Is(err, tenant.ErrUsed) {
		t.Errorf("used invite accepted: %v", err)
	}

	some := tenant.Rights{Sections: []string{tenant.SecServices}, AllServices: true}
	_, carol, err := invite("carol@example.net", some, ownerAccess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tenant.Accept(ctx, st, carol, alice, now); err == nil {
		t.Error("Alice accepted the invite of Carol")
	}
	_, access, err := tenant.Join(ctx, st, carol, "Carol", "hash", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	valid := func(a tenant.Access, at time.Time) bool {
		ok, err := tenant.Valid(ctx, st, a, at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !valid(access, now) || access.Owner {
		t.Fatalf("access of Carol: %+v", access)
	}
	secret, _, err = invite("dan@example.net", some, ownerAccess.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The owner leaves: collaborators and pending invites end too.
	if err := st.RevokeClientAccess(ctx, ownerAccess.ID, now); err != nil {
		t.Fatal(err)
	}
	if valid(access, now) {
		t.Error("a collaborator outlived the owner")
	}
	if _, err := tenant.OpenInvite(ctx, st, secret, now); err == nil {
		t.Error("an invite outlived the owner")
	}
}

func TestTokens(t *testing.T) {
	a := owner("1")
	a.Rights = tenant.Rights{Sections: []string{tenant.SecServices, tenant.SecBackups}, Services: []string{"x"}}
	if _, _, err := tenant.NewToken(a, "bot", []string{tenant.SecStatistics}, 30, now); err == nil {
		t.Error("token wider than its access")
	}
	secret, tok, err := tenant.NewToken(a, "bot", []string{tenant.SecServices, tenant.SecBackups}, 30, now)
	if err != nil || !strings.HasPrefix(secret, "cairnc_") || strings.Contains(dump(t, tok), secret) {
		t.Fatalf("%q %+v %v", secret, tok, err)
	}
	if !tok.Active(now) || tok.Active(now.AddDate(0, 0, 31)) {
		t.Error("lifetime")
	}
	a.Sections = []string{tenant.SecServices} // the owner took something back
	n := tok.Narrow(a)
	if n.Owner || n.AllServices || n.Can(tenant.SecBackups) || !n.Can(tenant.SecServices) || len(n.Services) != 1 {
		t.Errorf("narrowed: %+v", n.Rights)
	}
}

// What is typed in the console names its customer: nothing else, not even
// a shared address, gives it to someone.
func TestTypedInTheConsole(t *testing.T) {
	jean, twin := core.ManualRef("jean"), core.ManualRef("twin")
	typed := func(id, customer, host string) core.Service {
		return core.Service{Ref: core.ManualRef(id), Name: id, CustomerRef: customer, HostRef: host, Note: "internal note", Status: core.StatusActive}
	}
	inv := core.WithManual(inventory(), core.Manual{
		Customers: []core.Customer{{Ref: jean, Name: "Jean", Email: "alice@example.net"}, {Ref: twin, Name: "Twin", Email: "alice@example.net"}},
		Services: []core.Service{typed("site-jean", jean.String(), ""), typed("extra-alice", "clientxcms:main:1", ""), typed("orphan", "", ""),
			typed("vps-bob", "clientxcms:main:2", "pterodactyl:main:10")}, // the server of Alice, already linked by the billing system
	})
	inv.Services[len(inv.Services)-1].CustomerID = "1" // a number is not that of a typed service
	ix := tenant.NewIndex(inv, nil, nil)
	for customer, want := range map[string]string{jean.String(): "site-jean", twin.String(): "", "clientxcms:main:1": "mc-alice extra-alice", "clientxcms:main:2": "mc-bob vps-bob"} {
		a := owner("1")
		a.Customer = customer
		v, err := ix.View(a, now)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range v.Services {
			got = append(got, s.Name)
			if s.Name == "vps-bob" && s.Server != nil {
				t.Error("a typed service took the server of someone else")
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s sees %q, want %q", customer, got, want)
		}
		if out := dump(t, v); strings.Contains(out, "internal note") || strings.Contains(out, "manual:") {
			t.Errorf("internal data in the view: %s", out)
		}
	}
}

// The link to the panel: only with an address given by the hoster, only
// for a server that is surely theirs, and nothing of the source in it.
func TestPanelURL(t *testing.T) {
	const uuid = "1a7ce997-259b-452e-8b4e-cecc464142ca"
	panels := []tenant.Panel{{Source: "pterodactyl:main", URL: "https://panel.example.com"}}
	first := func(inv *core.Inventory, panels []tenant.Panel) string {
		t.Helper()
		v, err := tenant.NewIndex(inv, nil, panels).View(owner("1"), now)
		if err != nil {
			t.Fatal(err)
		}
		if s := v.Services[0].Server; s != nil {
			return s.PanelURL
		}
		return "no server"
	}
	with := func(uuid string) *core.Inventory {
		inv := inventory()
		for i := range inv.Servers {
			inv.Servers[i].UUID = uuid
		}
		return inv
	}
	if got := first(with(uuid), panels); got != "https://panel.example.com/server/1a7ce997" {
		t.Errorf("link: %q", got)
	}
	if got := first(with(uuid), nil); got != "" {
		t.Errorf("no address set: %q", got)
	}
	if got := first(with(uuid), []tenant.Panel{{Source: "pterodactyl:other", URL: "https://x.example.com"}}); got != "" {
		t.Errorf("another panel: %q", got)
	}
	for _, bad := range []string{"", "../admin", "1a7ce997", "1a7ce997/../../admin-------------------"} {
		if got := first(with(bad), panels); got != "" {
			t.Errorf("uuid %q: %q", bad, got)
		}
	}
	likely := with(uuid)
	for i := range likely.Links {
		likely.Links[i].Method = core.LinkProbable
	}
	if got := first(likely, panels); got == "https://panel.example.com/server/1a7ce997" {
		t.Error("a likely link gives the panel of someone else")
	}
}

func TestPanelSettings(t *testing.T) {
	for _, bad := range []string{"http://panel.example.com", "javascript:alert(1)", "https://panel.example.com?x=1", "https://panel.example.com?", "https://panel.example.com/#a", "https://u:p@panel.example.com"} {
		s := tenant.Settings{Panels: []tenant.Panel{{Source: "pterodactyl:main", URL: bad}}}
		if s.Validate() == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	s := tenant.Settings{Panels: []tenant.Panel{{Source: "a", URL: " https://panel.example.com/ "}, {Source: "b", URL: " "}}}
	if err := s.Validate(); err != nil || !reflect.DeepEqual(s.Panels, []tenant.Panel{{Source: "a", URL: "https://panel.example.com"}}) {
		t.Errorf("%+v, %v", s.Panels, err)
	}
}

func TestPlaces(t *testing.T) {
	inv := inventory()
	host := ref("proxmox", "qemu/7").String()
	inv.Nodes = []core.Node{{Ref: ref("pterodactyl", "node-paris"), Name: "paris"}, {Ref: ref("proxmox", "node/pve"), Name: "pve"}}
	inv.VMs = []core.VM{{Ref: ref("proxmox", "qemu/7"), Name: "Paris", NodeName: "pve"}, {Ref: ref("proxmox", "qemu/8"), Name: "alone", NodeName: "pve2"}}
	inv.Services = append(inv.Services, core.Service{Ref: ref("clientxcms", "101"), CustomerID: "1", Name: "vps", Status: core.StatusActive, HostRef: ref("proxmox", "qemu/8").String()})
	v, err := tenant.NewIndex(inv, nil, nil).View(owner("1"), now)
	if err != nil {
		t.Fatal(err)
	}
	for on, want := range map[string]string{ref("pterodactyl", "10").String(): "mc-alice", ref("pterodactyl", "node-paris").String(): "mc-alice", host: "mc-alice",
		ref("proxmox", "node/pve").String(): "mc-alice", ref("proxmox", "qemu/8").String(): "vps", ref("pterodactyl", "20").String(): "", "x": "", "": ""} {
		got := ""
		for _, s := range v.Hit([]string{on}, nil) {
			got += s.Name
		}
		if got != want {
			t.Errorf("%s: %q, want %q", on, got, want)
		}
	}
	b, err := tenant.NewIndex(inv, nil, nil).MarshalJSON()
	if err != nil || strings.Contains(string(b), "paris") || strings.Contains(string(b), "qemu") || strings.Contains(string(b), "pve") {
		t.Errorf("a machine is named in the index: %s %v", b, err)
	}
	// The link is only likely: nothing is said of this server.
	bob, err := tenant.NewIndex(inv, nil, nil).View(owner("2"), now)
	if err != nil || len(bob.Hit([]string{ref("pterodactyl", "20").String()}, nil)) != 0 {
		t.Errorf("a likely link counts: %v", err)
	}
}

func TestMainAddress(t *testing.T) {
	server := func(list ...string) *tenant.Server { return &tenant.Server{Addresses: list} }
	host := func(name string, direct bool, ports ...uint16) tenant.Host {
		h := tenant.Host{Name: name, Direct: direct, Hidden: !direct}
		for _, p := range ports {
			h.Ports = append(h.Ports, tenant.HostPort{Service: "_minecraft._tcp", Port: p})
		}
		return h
	}
	map1, play, other := host("map.example.org", false), host("play.example.org", true), host("srv.example.org", true, 25570)
	for name, tc := range map[string]struct {
		s    tenant.Service
		want string
	}{
		"nothing":            {tenant.Service{}, ""},
		"name then address":  {tenant.Service{Server: server("1.1.1.1:25565", "1.1.1.1:8123"), Hosts: []tenant.Host{map1, play}}, "play.example.org 1.1.1.1"},
		"port to type":       {tenant.Service{Server: server("1.1.1.1:25570"), Hosts: []tenant.Host{map1}}, "map.example.org 1.1.1.1:25570"},
		"name with the port": {tenant.Service{Server: server("1.1.1.1:25570"), Hosts: []tenant.Host{play, other}}, "srv.example.org 1.1.1.1:25570"},
		"address alone":      {tenant.Service{Server: server("1.1.1.1")}, "1.1.1.1"},
		"IPv6":               {tenant.Service{Server: server("[2606:4700::1111]:25565")}, "2606:4700::1111"},
		"website":            {tenant.Service{Hosts: []tenant.Host{map1}}, "map.example.org"},
	} {
		if got := strings.Join(tc.s.Main(), " "); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
