package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/settings"
)

// Add a customer, a VPS for them and a service on it, then find them on
// every page, and remove them.
func TestTypedByHand(t *testing.T) {
	s, st, b := settingsBrowser(t)
	add := func(form, post string, v url.Values) string {
		t.Helper()
		res, body := b.post(form, post, v)
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s: %d %s", post, res.StatusCode, regexp.MustCompile(`role="alert">.*`).FindString(body))
		}
		return res.Header.Get("Location")
	}
	jean := add(customersPath, customersPath+"/nouveau", url.Values{"name": {"Jean Dupont"}, "email": {"jean@example.org"}})
	ref, _ := url.PathUnescape(strings.TrimPrefix(jean, customersPath+"/"))
	if !strings.HasPrefix(ref, "manual:saisie:") {
		t.Fatalf("location %q", jean)
	}
	vps := add(machinesPath, machinesPath+"/nouvelle", url.Values{"name": {"vps-jean"}, "type": {"vps"}, "provider": {"OVHcloud"}, "address": {"203.0.113.77"},
		"customer": {ref}, "renewal": {"2027-01-05"}, "cost": {"11,37"}, "since": {"2026-01-01"}, "backups": {"NAS du bureau"}})
	host, _ := url.PathUnescape(strings.TrimPrefix(vps, machinesPath+"/"))
	svc := add(servicesPath, servicesPath+"/nouveau", url.Values{"name": {"Site de Jean"}, "customer": {ref}, "host": {host}, "status": {"active"}, "due": {"2020-01-01"}, "retour": {jean}})
	if svc != jean {
		t.Errorf("did not come back to the customer: %s", svc)
	}
	svcRef := s.Settings.State().Services[0].Ref()
	for page, want := range map[string][]string{
		customersPath: {"Jean Dupont", "Ajouter un client"}, jean: {"Site de Jean", "vps-jean", "nouveau?client=manual%3asaisie%3a"},
		servicesPath: {"Site de Jean"}, servicesPath + "/" + refURL(svcRef): {"vps-jean", "Cairn ne le suspend pas"},
		machinesPath: {"vps-jean", "OVHcloud", "11,37", "NAS du bureau", "Ajouter un VPS"}, vps: {"jean@example.org", "Site de Jean"},
		backupsPath: {"NAS du bureau", "Brancher des sauvegardes"},
	} {
		res, body := b.get(page)
		for _, w := range want {
			if res.StatusCode != 200 || !strings.Contains(body, w) {
				t.Errorf("%s: %d, no %q", page, res.StatusCode, w)
			}
		}
	}
	if _, body := b.get(servicesPath + "/" + refURL(svcRef)); strings.Contains(body, "/suspendre") {
		t.Error("a typed service must not offer a suspension")
	}
	// The cost of the VPS counts in the finances, without being saved there.
	f, err := s.settings()
	if err != nil || f == nil {
		t.Fatal(err)
	}
	if n := f.Nodes[len(f.Nodes)-1]; n.Name != "vps-jean" || n.Rent != 1137 {
		t.Errorf("cost: %+v", n)
	}
	if raw, _ := s.Settings.Finance(); len(raw.Nodes) != len(f.Nodes)-1 {
		t.Error("the typed machine leaked in the finance form")
	}

	// Mistakes, a stale form and an unknown customer are refused.
	for name, v := range map[string]url.Values{
		"no name": {"status": {"active"}}, "status": {"name": {"x"}, "status": {"paid"}}, "ip": {"name": {"x"}, "status": {"active"}, "ips": {"1.2.3"}},
		"customer": {"name": {"x"}, "status": {"active"}, "customer": {"manual:saisie:none"}}, "date": {"name": {"x"}, "status": {"active"}, "due": {"hier"}},
	} {
		if res, _ := b.post(servicesPath, servicesPath+"/nouveau", v); res.StatusCode != 422 {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if res, _ := b.post(jean+"/modifier", jean+"/modifier", url.Values{"name": {"Jean D."}, "version": {"9"}}); res.StatusCode != 422 {
		t.Errorf("stale form: %d", res.StatusCode)
	}
	// Still used, or not confirmed: kept.
	b.post(jean+"/modifier", jean+"/retirer", url.Values{"confirm": {"1"}})
	b.post(vps+"/modifier", vps+"/retirer", url.Values{"confirm": {"1"}})
	b.post(servicesPath, servicesPath+"/"+refURL(svcRef)+"/retirer", url.Values{})
	if x := s.Settings.State(); len(x.Customers) != 1 || len(x.Machines) != 1 || len(x.Services) != 1 {
		t.Fatal("removed although in use or not confirmed")
	}
	for _, p := range []string{servicesPath + "/" + refURL(svcRef), vps, jean} {
		if res, _ := b.post(p+"/modifier", p+"/retirer", url.Values{"confirm": {"1"}}); res.StatusCode != 303 {
			t.Errorf("remove %s: %d", p, res.StatusCode)
		}
	}
	if !s.Settings.State().Manual().Empty() {
		t.Error("something stays")
	}
	if log := auditText(t, st); !strings.Contains(log, "manual.machine") || !strings.Contains(log, "manual.remove") {
		t.Error("not audited")
	}
	// What a system gave cannot be edited here.
	for _, p := range []string{customersPath + "/clientxcms:main:1", servicesPath + "/clientxcms:main:101", machinesPath + "/pterodactyl:eu:1"} {
		if res, _ := b.get(p + "/modifier"); res.StatusCode != 404 {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
}

// Tech staff type machines but neither see nor erase what they cost.
func TestMachineCostIsHidden(t *testing.T) {
	s, _, b := settingsBrowser(t)
	id, err := s.Settings.SaveMachine(context.Background(), "", settings.ManualMachine{Name: "vps", Type: "vps", Cost: 4321, Since: s.today(), Customer: "clientxcms:main:1"}, 0, "keny")
	if err != nil {
		t.Fatal(err)
	}
	ops := &browser{t: t, h: b.h}
	ops.login("ops", testPassword)
	page := machinesPath + "/" + refURL(core.ManualRef(id))
	for _, p := range []string{machinesPath, page, page + "/modifier"} {
		if res, body := ops.get(p); res.StatusCode != 200 || strings.Contains(body, "43,21") {
			t.Errorf("%s: %d, or shows the cost", p, res.StatusCode)
		}
	}
	if res, _ := ops.post(page+"/modifier", page+"/modifier", url.Values{"name": {"vps2"}, "type": {"vps"}, "cost": {"1"}, "customer": {""}, "version": {"1"}}); res.StatusCode != 303 {
		t.Fatalf("save: %d", res.StatusCode)
	}
	if m := s.Settings.State().Machines[0].V; m.Name != "vps2" || m.Cost != 4321 || m.Customer != "clientxcms:main:1" {
		t.Errorf("hidden fields changed: %+v", m)
	}
}

func TestComeBackToThePage(t *testing.T) {
	_, _, b := settingsBrowser(t)
	_, body := b.get(sourcesPath + "?groupe=sauvegardes&retour=" + url.QueryEscape(backupsPath))
	if !strings.Contains(body, "Google Drive") || strings.Contains(body, "WHMCS") || !strings.Contains(body, "nouveau?type=s3&amp;retour=%2finfra%2fsauvegardes") {
		t.Error("the backups button does not lead to the backup systems only")
	}
	addr := fakeXCMS(t)
	v := url.Values{"type": {"clientxcms"}, "name": {"a"}, "url": {addr}, "token": {consoleToken}, "retour": {customersPath}}
	if res, _ := b.post(sourcesPath, sourcesPath+"/nouveau", v); res.Header.Get("Location") != customersPath {
		t.Errorf("back to %q", res.Header.Get("Location"))
	}
	v.Set("name", "b")
	v.Set("retour", "/\t/evil.example.com")
	if res, _ := b.post(sourcesPath, sourcesPath+"/nouveau", v); res.Header.Get("Location") != "/" {
		t.Errorf("open redirect: %q", res.Header.Get("Location"))
	}
	if _, body := b.get(financePath + "?machine=pterodactyl:eu:1&retour=/infra/nodes"); !strings.Contains(body, `value="pterodactyl:eu:1"`) {
		t.Error("no line ready for the cost")
	}
}

func TestBackupFolderFromTheConsole(t *testing.T) {
	s, _, b := settingsBrowser(t)
	if _, body := b.get(sourcesPath); !strings.Contains(body, config.BackupDirsEnv) || strings.Contains(body, "nouveau?type=dir") {
		t.Error("a folder is offered without any allowed")
	}
	dir := t.TempDir()
	s.Settings.File.BackupDirs = []string{dir}
	v := url.Values{"type": {"dir"}, "name": {"nas"}, "path": {filepath.Dir(dir)}}
	build := s.Settings.Build
	s.Settings.Build = func(c config.Source) (core.Collector, error) {
		if c.Type == "dir" {
			return demoCollector{c.Name, c.Type}, nil
		}
		return build(c)
	}
	if res, _ := b.post(sourcesPath, sourcesPath+"/nouveau", v); res.StatusCode != 422 {
		t.Errorf("folder out of the list: %d", res.StatusCode)
	}
	v.Set("path", dir)
	if res, _ := b.post(sourcesPath, sourcesPath+"/nouveau", v); res.StatusCode != 303 {
		t.Fatalf("allowed folder: %d", res.StatusCode)
	}
	if x, ok := s.Settings.State().Source("nas"); !ok || x.Path != dir || x.Err != nil {
		t.Errorf("%+v", x)
	}
	s.Settings.File.BackupDirs = nil
	s.Settings.Reload(context.Background())
	if x, _ := s.Settings.State().Source("nas"); x.Err == nil {
		t.Error("still read once the folder is no longer allowed")
	}
}

func TestLinkByHand(t *testing.T) {
	s, _, b := settingsBrowser(t)
	inv, _, _ := s.loadInventory(context.Background())
	ix := newIndex(inv)
	free := ix.freeServers("")
	if len(free) == 0 {
		t.Fatal("no free server in the demo")
	}
	page := servicesPath + "/clientxcms:main:101"
	send := func(server string) { b.post(page, page+"/lien", url.Values{"server": {server}}) }
	send("pterodactyl:eu:999")
	if len(s.Settings.State().Links) != 0 {
		t.Error("linked to an unknown server")
	}
	want := free[0].Ref.String()
	send(want)
	if got := s.Settings.State().Links["clientxcms:main:101"]; got != want {
		t.Errorf("link = %q", got)
	}
	send("")
	if raw, _ := json.Marshal(s.Settings.State().Links); string(raw) != "{}" {
		t.Errorf("link kept: %s", raw)
	}
}
