package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestDependencies(t *testing.T) {
	inv := demoInventory()
	inv.VMs[1].Name = "other" // eu2 is not recognised any more
	inv.VMs[2].NodeName = "gone"
	var got []string
	for _, d := range newIndex(inv).dependencies() {
		got = append(got, strings.Repeat(">", d.Depth)+d.Name+"="+num(d.Customers))
	}
	if want := "pve1=2 >eu1=2 >>eu1=2 >other=0 backup=0 eu2=2"; strings.Join(got, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " "), want)
	}

	ix := newIndex(demoInventory())
	chain := func(ref string) string {
		n, ok := ix.machine(ref)
		if !ok {
			return "unknown"
		}
		var out []string
		for _, d := range ix.above(n) {
			out = append(out, d.Ref.ID)
		}
		out = append(out, "|")
		for _, d := range ix.under(n, ix.impact(n).Nodes) {
			out = append(out, d.Ref.ID)
		}
		return strings.Join(out, " ")
	}
	for ref, want := range map[string]string{
		"pterodactyl:eu:1": "100 pve1 |", "proxmox:pve:100": "pve1 | 1", "proxmox:pve:pve1": "| 100 101 200 1 2",
		"proxmox:pve:200": "pve1 |", "proxmox:pve:9000": "unknown", // a template runs nothing
	} {
		if got := chain(ref); got != want {
			t.Errorf("%s: %q, want %q", ref, got, want)
		}
	}
	vm, _ := ix.machine("proxmox:pve:100")
	if d := ix.impact(vm); d.VM == nil || !d.Host || d.Emails != "alice@example.net, bob@example.net" {
		t.Errorf("VM: %+v", d)
	}
}

func TestIncidentOnMachine(t *testing.T) {
	s, st, _, h := liveServer(t)
	demoStatus(t, st, demoNow, true)
	ctx := context.Background()
	if err := st.SaveStatusComponent(ctx, status.Component{ID: "vm1", Name: "Jeux 1", Target: "vm:proxmox:pve:100", Public: true}); err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	host, node := "/infra/nodes/"+url.PathEscape("proxmox:pve:pve1"), "/infra/nodes/"+url.PathEscape("pterodactyl:eu:1")
	const form = "/infra/annonces/nouvelle?kind=incident&machine=proxmox:pve:pve1&machine=proxmox:pve:nope"
	if _, body := b.get(host); !strings.Contains(body, "kind=incident&amp;machine=proxmox%3apve%3apve1") {
		t.Error("no way to declare an incident from the machine")
	}
	_, body := b.get(form)
	if !strings.Contains(body, `name="machine" value="proxmox:pve:pve1"`) || strings.Contains(body, "nope") || !strings.Contains(body, `value="vm1" checked`) {
		t.Error("the form does not know the machine and what it carries")
	}
	res, _ := b.post(form, "/infra/annonces", url.Values{"kind": {"incident"}, "title": {"Lenteurs"}, "body": {"On regarde."}, "impact": {"degraded"},
		"stage": {"investigating"}, "public": {"1"}, "machine": {"proxmox:pve:pve1", "proxmox:pve:nope", "x"}})
	page := res.Header.Get("Location")
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", res.StatusCode)
	}
	list, _ := st.Notices(ctx)
	i := slices.IndexFunc(list, func(n status.Notice) bool { return n.Title == "Lenteurs" })
	if i < 0 || !slices.Equal(list[i].Machines, []string{"proxmox:pve:pve1"}) {
		t.Fatalf("saved: %+v", list)
	}
	for path, want := range map[string]string{page: "Machines concernées", host: "Lenteurs", node: "Lenteurs", mapPath: "Incident</span>"} {
		if _, body := b.get(path); !strings.Contains(body, want) {
			t.Errorf("%s: missing %q", path, want)
		}
	}
	// A component is measured on a machine, which is then concerned.
	b.post(form, "/infra/annonces", url.Values{"kind": {"incident"}, "title": {"Par composant"}, "body": {"On regarde."}, "impact": {"degraded"}, "stage": {"investigating"}, "component": {"vm1"}})
	list, _ = st.Notices(ctx)
	if i := slices.IndexFunc(list, func(n status.Notice) bool { return n.Title == "Par composant" }); i < 0 || !slices.Equal(list[i].Machines, []string{"proxmox:pve:100"}) {
		t.Errorf("machine of a component: %+v", list)
	}
	// No component on the status page: the machine of the address stays.
	for _, id := range []string{"vm1", "panel", "lille", "stock"} {
		if err := st.SaveStatusComponent(ctx, status.Component{ID: id, Name: id, Target: "vm:proxmox:pve:100", RemovedAt: &demoNow}); err != nil {
			t.Fatal(err)
		}
	}
	s.forgetBoard()
	if _, body := b.get(form); !strings.Contains(body, `value="proxmox:pve:pve1" checked`) || !strings.Contains(body, `name="machine" value="proxmox:pve:100"`) {
		t.Error("the machine is lost without a component")
	}
	// Public incident, private machine.
	if _, body := (&browser{t: t, h: h}).get("/statut"); !strings.Contains(body, "Lenteurs") || strings.Contains(body, "pve1") {
		t.Error("the status page must show the incident without its machine")
	}
	// Someone who may not see the machines is not told about them.
	code, out := apiGet(t, h, newToken(t, st, store.PermStatus), "/api/v1/notices")
	if code != http.StatusOK {
		t.Fatalf("api: %d", code)
	}
	for _, n := range data(out) {
		if n.(map[string]any)["machines"] != nil {
			t.Error("machines given to a token without the infra right")
		}
	}
}

func TestMachineNamesAndBackups(t *testing.T) {
	_, _, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	page := func(ref string) string {
		t.Helper()
		_, body := b.get("/infra/nodes/" + url.PathEscape(ref))
		i, j := strings.Index(body, "Domaines qui mènent ici"), strings.Index(body, "E-mails à prévenir")
		if i < 0 || j < i {
			t.Fatalf("%s: no domain", ref)
		}
		return body[i:j]
	}
	for ref, want := range map[string]struct{ in, out string }{
		"proxmox:pve:pve1": {"play.example.net chloe.example.net proxmox:pve:200 proxmox:pve:101 pterodactyl:eu:13", "proxmox:pve:100"},
		"pterodactyl:eu:1": {"play.example.net modded.example.net proxmox:pve:100 pterodactyl:eu:12", "chloe.example.net proxmox:pve:101 proxmox:pve:200 pterodactyl:eu:11"},
		"pterodactyl:eu:2": {"chloe.example.net proxmox:pve:101 pterodactyl:eu:13", "play.example.net proxmox:pve:100"},
	} {
		body := page(ref)
		for _, x := range strings.Fields(want.in) {
			if !strings.Contains(body, x) {
				t.Errorf("%s: missing %s", ref, x)
			}
		}
		for _, x := range strings.Fields(want.out) {
			if strings.Contains(body, x+"<") {
				t.Errorf("%s: %s should not be there", ref, x)
			}
		}
	}
	if _, body := b.get(mapPath); strings.Count(body, "Sauvegarde à vérifier") != 2 { // eu2 and backup
		t.Error("the map does not show the late backups")
	}
}
