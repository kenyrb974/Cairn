package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// demoStatus fills the status page: 90 days of measures and one notice of
// each kind, public and internal.
func demoStatus(t testing.TB, st *memory.Store, now time.Time, public bool) {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SaveStatusPage(ctx, status.Page{Title: "État des services Exemple", Intro: "Suivi de nos services.", Public: public,
		Site: "https://www.hebergeur.example/", Figures: true, Machines: true}))
	for i, c := range []status.Component{
		{ID: "panel", Name: "Panel de jeux", Group: "Outils", Target: "source:eu", Public: true},
		{ID: "billing", Name: "Espace client", Group: "Outils", Target: "source:main", Public: true},
		{ID: "paris", Name: "Serveurs Paris", Group: "Hébergement", Target: "node:pterodactyl:eu:1", Public: true},
		{ID: "lille", Name: "Serveurs Lille", Group: "Hébergement", Target: "node:pterodactyl:eu:2", Public: true},
		{ID: "stock", Name: "Stockage interne", Target: "vm:proxmox:pve:200"},
	} {
		c.Position = i * 10
		must(st.SaveStatusComponent(ctx, c))
		from := now.AddDate(0, 0, -60)
		cut := now.AddDate(0, 0, -7*(i+1))
		must(st.InsertPeriod(ctx, status.Period{Component: c.ID, State: status.Operational, From: from, To: cut}))
		if i%2 == 0 {
			must(st.InsertPeriod(ctx, status.Period{Component: c.ID, State: status.Down, From: cut, To: cut.Add(50 * time.Minute)}))
		} else {
			must(st.InsertPeriod(ctx, status.Period{Component: c.ID, State: status.Maintenance, From: cut, To: cut.Add(50 * time.Minute)}))
		}
		must(st.InsertPeriod(ctx, status.Period{Component: c.ID, State: status.Operational, From: cut.Add(50 * time.Minute), To: now}))
	}
	in := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	for _, n := range []status.Notice{
		{ID: "inc", Kind: status.KindIncident, Title: "Lenteurs à Lille", Body: "Des serveurs répondent lentement.", Components: []string{"lille", "stock"}, Machines: []string{"proxmox:pve:101"}, Impact: status.Degraded, Stage: status.Identified,
			Public: true, Banner: true, StartsAt: now.Add(-40 * time.Minute), Updates: []status.Update{{At: now.Add(-20 * time.Minute), By: "keny", Stage: status.Identified, Body: "Un disque est en cause, nous le remplaçons."}}},
		{ID: "maint", Kind: status.KindMaintenance, Title: "Mise à jour du panel", Body: "Le panel sera coupé une demi-heure.", Components: []string{"panel"}, Public: true, StartsAt: now.Add(48 * time.Hour), EndsAt: in(49 * time.Hour)},
		{ID: "news", Kind: status.KindAnnouncement, Title: "Nouveaux serveurs à Lille", Body: "Ils ouvrent en janvier.", Public: true, Banner: true, StartsAt: now.Add(-time.Hour)},
		{ID: "old", Kind: status.KindIncident, Title: "Panne du panel", Body: "Le panel ne répondait plus.", Components: []string{"panel"}, Impact: status.Down, Stage: status.Resolved, Public: true,
			StartsAt: now.AddDate(0, 0, -7), ClosedAt: in(-7*24*time.Hour + 50*time.Minute), Updates: []status.Update{{At: now.AddDate(0, 0, -7).Add(50 * time.Minute), By: "keny", Stage: status.Resolved, Body: "Le panel est revenu."}}},
		{ID: "secret", Kind: status.KindIncident, Title: "Disque pve1 à changer", Body: "Sur 10.0.0.4", Machines: []string{"proxmox:pve:pve1"}, Impact: status.Down, Stage: status.Investigating, StartsAt: now.Add(-time.Hour)},
	} {
		n.CreatedBy, n.CreatedAt = "keny", n.StartsAt.Add(5*time.Minute)
		if n.Kind != status.KindIncident {
			n.CreatedAt = n.StartsAt.Add(-72 * time.Hour)
		}
		must(st.InsertNotice(ctx, n))
	}
}

func TestStatusPageIsPrivateUntilPublished(t *testing.T) {
	_, st, _, h := liveServer(t)
	demoStatus(t, st, demoNow, false)
	anon := &browser{t: t, h: h}
	if res, _ := anon.get("/statut"); res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/connexion") {
		t.Fatalf("private page without account: %d", res.StatusCode)
	}
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	if res, body := b.get("/statut"); res.StatusCode != 200 || !strings.Contains(body, "Page privée") {
		t.Fatalf("private page with an account: %d", res.StatusCode)
	}
	b = &browser{t: t, h: h}
	b.login("ops", testPassword)
	res, _ := b.post("/infra/statut", "/infra/statut/page", url.Values{"title": {"Nos services"}, "public": {"1"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("publish: %d", res.StatusCode)
	}
	res, body := anon.get("/statut")
	if res.StatusCode != 200 || !strings.Contains(body, "<h1>Nos services</h1>") {
		t.Fatalf("published page: %d", res.StatusCode)
	}
	// Publishing opens this page only.
	for _, p := range []string{"/", "/infra/statut", "/infra/annonces", "/infra/annonces/inc", "/statut/x", "/facturation/clients"} {
		if res, _ := anon.get(p); res.StatusCode != http.StatusSeeOther {
			t.Errorf("%s without account: %d", p, res.StatusCode)
		}
	}
	if res, _ := anon.do(http.MethodPost, "/statut", url.Values{}); res.StatusCode == 200 {
		t.Error("POST /statut accepted")
	}
}

// What a visitor receives must hold nothing that was not written for them.
func TestPublicStatusPageLeaksNothing(t *testing.T) {
	_, st, _, h := liveServer(t)
	demoStatus(t, st, demoNow, true)
	// Worst case: a source in error, with an address in the message.
	inv := demoInventory()
	inv.Sources[1].OK, inv.Sources[1].Unreachable = false, true
	inv.Errors = []core.CollectError{{Source: "eu", Err: "Get https://panel.interne.example.net: dial tcp 10.1.2.3:443: refused"}}
	st.SaveInventory(context.Background(), inv)

	res, body := (&browser{t: t, h: h}).get("/statut")
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	for _, want := range []string{"Panne en cours", "Panel de jeux", "En panne", "Espace client", "Lenteurs à Lille", "Cause identifiée", "Un disque est en cause", "Mise à jour du panel", "Nouveaux serveurs", "Panne du panel", "de disponibilité", "Propulsé par Cairn"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	banned := []string{"Stockage interne", "Disque pve1", "10.0.0.4", "10.1.2.3", "interne.example", "keny<", "· keny", "source:", "node:", "pterodactyl", "clientxcms", "pve", "csrf", "<script", "Cairn test"}
	for _, c := range inv.Customers {
		banned = append(banned, c.Email, c.Name)
	}
	for _, x := range inv.Servers {
		banned = append(banned, x.Name, x.UUID)
	}
	for _, n := range inv.Nodes {
		if n.FQDN != "" {
			banned = append(banned, n.FQDN)
		}
	}
	for _, r := range inv.IPs {
		banned = append(banned, r.Addr.String(), r.Label)
	}
	for _, x := range banned {
		if x != "" && strings.Contains(body, x) {
			t.Errorf("the public page contains %q", x)
		}
	}
	if m := regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}\b`).FindString(body); m != "" {
		t.Errorf("an IP address on the public page: %s", m)
	}
}

func TestStatusComponentsFromConsole(t *testing.T) {
	_, st, _, h := liveServer(t)
	ctx := context.Background()
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	add := func(form url.Values) (*http.Response, string) {
		return b.post("/infra/statut", "/infra/statut/composants", form)
	}
	res, body := add(url.Values{"name": {"Node eu1.nodes.example.net"}, "target": {"node:pterodactyl:eu:1"}, "public": {"1"}, "position": {"10"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "pas sa place sur une page publique") {
		t.Fatalf("node host name on the public page: %d", res.StatusCode)
	}
	if res, _ := add(url.Values{"name": {"x"}, "target": {"http://10.0.0.1/"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("unknown target: %d", res.StatusCode)
	}
	if res, _ := add(url.Values{"name": {"Serveurs Paris"}, "target": {"node:pterodactyl:eu:1"}, "public": {"1"}, "position": {"10"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("add: %d", res.StatusCode)
	}
	list, _ := st.StatusComponents(ctx)
	if len(list) != 1 || !list[0].Public {
		t.Fatalf("components: %+v", list)
	}
	_, body = b.get("/infra/statut")
	if !strings.Contains(body, "sa VM eu1 est en marche") || !strings.Contains(body, "Opérationnel") {
		t.Error("the component is not listed with its state")
	}
	path := "/infra/statut/composants/" + list[0].ID
	b.post(path, path, url.Values{"name": {"Paris"}, "target": {"manual"}, "position": {"5"}})
	list, _ = st.StatusComponents(ctx)
	if len(list) != 1 || list[0].Name != "Paris" || list[0].Public || list[0].Target != "manual" {
		t.Fatalf("after change: %+v", list)
	}
	b.post(path, path+"/retirer", url.Values{})
	list, _ = st.StatusComponents(ctx)
	if len(list) != 1 || list[0].RemovedAt == nil {
		t.Fatalf("removed, not deleted: %+v", list)
	}
	if res, _ := b.get(path); res.StatusCode != http.StatusNotFound {
		t.Errorf("removed component: %d", res.StatusCode)
	}
	ev, _ := st.ListAudit(ctx, store.AuditFilter{Target: "status:component:" + list[0].ID})
	if len(ev) != 6 { // create, update, remove: intent and result
		t.Errorf("audit: %d entries", len(ev))
	}
}

// A published page that shows nothing must be easy to notice and to fix.
func TestEmptyPublicPageIsFlagged(t *testing.T) {
	_, st, _, h := liveServer(t)
	ctx := context.Background()
	anon := &browser{t: t, h: h}
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	const admin, warning = "/infra/statut", "La page est en ligne, mais aucun service"
	_, body := b.get(admin)
	if !regexp.MustCompile(`name="public" value="1" checked><span>Visible sur`).MatchString(body) {
		t.Error("a new component is not visible by default")
	}
	if strings.Contains(body, warning) {
		t.Error("a private page needs no warning")
	}
	b.post(admin, admin+"/page", url.Values{"title": {"x"}, "public": {"1"}})
	if _, body = b.get(admin); !strings.Contains(body, warning) || !strings.Contains(body, "Page publiée, mais aucun composant") {
		t.Error("no warning without any component")
	}
	b.post(admin, admin+"/composants", url.Values{"name": {"Panel"}, "target": {"manual"}})
	list := must(st.StatusComponents(ctx))
	path := admin + "/composants/" + list[0].ID
	if _, body = b.get(admin); !strings.Contains(body, warning) || !strings.Contains(body, "Afficher <span>Panel</span>") {
		t.Error("no one-click fix for a hidden component")
	}
	if _, body = anon.get("/statut"); strings.Contains(body, "Panel") {
		t.Error("a hidden component is public")
	}
	b.post(admin, path+"/visibilite", url.Values{"public": {"1"}})
	if _, body = anon.get("/statut"); !strings.Contains(body, "Panel") {
		t.Error("shown component missing from the public page")
	}
	if _, body = b.get(admin); strings.Contains(body, warning) || !strings.Contains(body, ">Masquer<") {
		t.Error("the warning stays, or the component cannot be hidden")
	}
	b.post(admin, path+"/visibilite", url.Values{"public": {"0"}})
	if must(st.StatusComponents(ctx))[0].Public {
		t.Error("not hidden")
	}
	// Showing checks the name, which hiding did not.
	b.post(admin, admin+"/composants", url.Values{"name": {"Machine 10.0.0.4"}, "target": {"manual"}})
	leak := must(st.StatusComponents(ctx))[1]
	res, body := b.post(admin, admin+"/composants/"+leak.ID+"/visibilite", url.Values{"public": {"1"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `role="alert"`) || must(st.StatusComponents(ctx))[1].Public {
		t.Errorf("an IP address was made public: %d", res.StatusCode)
	}
}

func TestMoveStatusComponent(t *testing.T) {
	s, st, _, h := liveServer(t)
	ctx := context.Background()
	for _, id := range []string{"a", "b", "c"} { // all at position 0
		if err := st.SaveStatusComponent(ctx, status.Component{ID: id, Name: id, Target: "manual", Public: true}); err != nil {
			t.Fatal(err)
		}
	}
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	order := func() (out string) {
		for _, c := range must(s.board(ctx)).Components {
			out += c.Name
		}
		return out
	}
	for _, x := range []struct{ id, way, want string }{{"c", "haut", "acb"}, {"a", "bas", "cab"}, {"c", "haut", "cab"}, {"b", "bas", "cab"}} {
		b.post("/infra/statut", "/infra/statut/composants/"+x.id+"/deplacer", url.Values{"sens": {x.way}})
		if got := order(); got != x.want {
			t.Errorf("%s %s: %s, want %s", x.id, x.way, got, x.want)
		}
	}
	b.post("/infra/statut", "/infra/statut/composants", url.Values{"name": {"d"}, "target": {"manual"}, "public": {"1"}})
	if got := order(); got != "cabd" {
		t.Errorf("new component: %s", got)
	}
}

func TestIncidentFromConsole(t *testing.T) {
	s, st, _, h := liveServer(t)
	now := demoNow
	s.Now = func() time.Time { return now }
	demoStatus(t, st, demoNow, true)
	anon := &browser{t: t, h: h}
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	const form = "/infra/annonces/nouvelle?kind=incident"
	incident := url.Values{"kind": {"incident"}, "title": {"Panne à Paris"}, "body": {"Le node 203.0.113.10 ne répond plus."}, "impact": {"down"}, "stage": {"investigating"}, "component": {"paris"}, "public": {"1"}, "banner": {"1"}}
	res, body := b.post(form, "/infra/annonces", incident)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "203.0.113.10") || !strings.Contains(body, `value="paris" checked`) {
		t.Fatalf("IP address in a public incident: %d", res.StatusCode)
	}
	incident.Set("body", "Les serveurs de Paris ne répondent plus.")
	res, _ = b.post(form, "/infra/annonces", incident)
	page := res.Header.Get("Location")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(page, "/infra/annonces/") {
		t.Fatalf("create: %d %s", res.StatusCode, page)
	}
	if _, body = anon.get("/statut"); !strings.Contains(body, "Panne à Paris") || !strings.Contains(body, "Panne en cours") {
		t.Error("the incident is not on the public page at once")
	}
	compta := &browser{t: t, h: h}
	compta.login("compta", testPassword)
	if _, body = compta.get("/"); !strings.Contains(body, "Incident : Panne à Paris") {
		t.Error("no banner in the console")
	}
	if res, _ := compta.get(page); res.StatusCode != http.StatusForbidden {
		t.Errorf("billing account on the follow-up: %d", res.StatusCode)
	}

	now = now.Add(30 * time.Minute)
	if res, _ := b.post(page, page, url.Values{"stage": {"resolved"}, "body": {"alice@example.net est revenue"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("customer e-mail in a public update: %d", res.StatusCode)
	}
	if res, _ := b.post(page, page, url.Values{"stage": {"resolved"}, "body": {"Tout est rétabli."}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("resolve: %d", res.StatusCode)
	}
	_, body = anon.get("/statut")
	past := strings.Index(body, "Incidents et maintenances passés")
	if i := strings.Index(body, "Panne à Paris"); i < past || !strings.Contains(body, "Tout est rétabli.") {
		t.Error("a resolved incident goes to the history")
	}
	if _, body = compta.get("/"); strings.Contains(body, "Panne à Paris") {
		t.Error("banner still shown after the end")
	}
	if _, body = b.get(page); strings.Contains(body, "Ajouter un suivi") {
		t.Error("a closed incident takes no update")
	}
	b.post("/infra/annonces/inc", page, url.Values{"stage": {"monitoring"}, "body": {"encore"}})
	list, _ := st.Notices(context.Background())
	for _, n := range list {
		if n.Title == "Panne à Paris" && len(n.Updates) != 1 {
			t.Error("closed incident changed")
		}
	}
}

func TestMaintenanceAndAnnouncementFromConsole(t *testing.T) {
	s, st, _, h := liveServer(t) // Europe/Paris, 2026-12-13 19:30 local
	now := demoNow
	s.Now = func() time.Time { return now }
	st.SaveStatusPage(context.Background(), status.Page{Title: "x", Public: true})
	anon := &browser{t: t, h: h}
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	m := url.Values{"kind": {"maintenance"}, "title": {"Travaux"}, "body": {"Coupure courte."}, "starts": {"2026-12-13T22:00"}, "public": {"1"}}
	if res, _ := b.post("/infra/annonces/nouvelle?kind=maintenance", "/infra/annonces", m); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("maintenance without end: %d", res.StatusCode)
	}
	m.Set("ends", "2026-12-13T23:00")
	res, _ := b.post("/infra/annonces/nouvelle?kind=maintenance", "/infra/annonces", m)
	page := res.Header.Get("Location")
	_, body := anon.get("/statut")
	if !strings.Contains(body, "Maintenances prévues") || !strings.Contains(body, "Du 13/12/2026 22:00 au 13/12/2026 23:00") {
		t.Error("planned maintenance, in local time")
	}
	now = time.Date(2026, 12, 13, 21, 50, 0, 0, time.UTC) // 22:50 local
	if _, body = anon.get("/statut"); strings.Contains(body, "Maintenances prévues") || !strings.Contains(body, "Travaux") {
		t.Error("maintenance in progress")
	}
	b.login("ops", testPassword) // the session expired with the clock
	res, _ = b.post(page, page, url.Values{"body": {"Plus long que prévu."}, "ends": {"2026-12-14T01:00"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("extend: %d", res.StatusCode)
	}
	if _, body = anon.get("/statut"); !strings.Contains(body, "au 14/12/2026 01:00") {
		t.Error("new end not shown")
	}

	a := url.Values{"kind": {"announcement"}, "title": {"<b>Soldes</b>"}, "body": {"À partir de lundi."}, "public": {"1"}, "starts": {"2026-12-14T08:00"}}
	res, _ = b.post("/infra/annonces/nouvelle", "/infra/annonces", a)
	page = res.Header.Get("Location")
	if _, body = anon.get("/statut"); strings.Contains(body, "Soldes") {
		t.Error("announcement shown before its date")
	}
	now = time.Date(2026, 12, 14, 7, 1, 0, 0, time.UTC)
	if _, body = anon.get("/statut"); !strings.Contains(body, "&lt;b&gt;Soldes") {
		t.Error("announcement missing, or not escaped")
	}
	b.login("ops", testPassword)
	b.post(page, page, url.Values{"body": {"Fini."}, "close": {"1"}})
	if _, body = anon.get("/statut"); strings.Contains(body, "Soldes") {
		t.Error("withdrawn announcement still shown")
	}
}

func TestStatusRolesAndAnonymousConsole(t *testing.T) {
	_, st, _, h := liveServer(t)
	demoStatus(t, st, demoNow, false)
	b := &browser{t: t, h: h}
	b.login("compta", testPassword)
	for _, p := range []string{"/infra/statut", "/infra/annonces", "/infra/annonces/nouvelle"} {
		if res, _ := b.get(p); res.StatusCode != http.StatusForbidden {
			t.Errorf("billing account, %s: %d", p, res.StatusCode)
		}
	}
	// No account yet: everything reads, nothing is written.
	s, st2 := demoServer(t)
	demoStatus(t, st2, demoNow, false)
	h = handler(t, s)
	b = &browser{t: t, h: h, local: true}
	for p, want := range map[string]string{"/infra/statut": "Stockage interne", "/infra/annonces": "Disque pve1", "/infra/annonces/inc": "Un disque est en cause", "/statut": "Page privée"} {
		if res, body := b.get(p); res.StatusCode != 200 || !strings.Contains(body, want) {
			t.Errorf("%s: %d", p, res.StatusCode)
		} else if strings.Contains(body, "<form") && p != "/statut" {
			t.Errorf("%s: a form without account", p)
		}
	}
	if res, _ := b.do(http.MethodPost, "/infra/statut/page", url.Values{"title": {"x"}, "public": {"1"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("publish without account: %d", res.StatusCode)
	}
}

func TestRecordStatus(t *testing.T) {
	s, st := demoServer(t)
	handler(t, s)
	ctx := context.Background()
	now := demoNow
	s.Now = func() time.Time { return now }
	st.SaveStatusComponent(ctx, status.Component{ID: "p", Name: "Panel", Target: "source:eu", Public: true})
	for range 3 {
		if err := s.recordStatus(ctx); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
	}
	inv := demoInventory()
	inv.CollectedAt = now
	inv.Sources[1].OK, inv.Sources[1].Unreachable = false, true
	st.SaveInventory(ctx, inv)
	s.recordStatus(ctx)
	now = now.Add(time.Minute)
	s.recordStatus(ctx)
	ps, _ := st.Periods(ctx, time.Time{})
	if len(ps) != 2 || ps[0].State != status.Operational || ps[0].To.Sub(ps[0].From) != 3*time.Minute || ps[1].State != status.Down || ps[1].To.Sub(ps[1].From) != time.Minute {
		t.Fatalf("periods: %+v", ps)
	}
	// Two hours later nothing new was collected: unknown, not down.
	now = now.Add(2 * time.Hour)
	s.recordStatus(ctx)
	if last, _ := st.LastPeriod(ctx, "p"); last.State != status.Unknown {
		t.Errorf("old inventory: %s", last.State)
	}
}

// brokenStore fails on the status page once told to.
type brokenStore struct {
	*memory.Store
	broken bool
	reads  int
}

func (b *brokenStore) StatusPage(ctx context.Context) (status.Page, error) {
	b.reads++
	if b.broken {
		return status.Page{}, errors.New("mongodb://10.9.9.9 unreachable")
	}
	return b.Store.StatusPage(ctx)
}

func TestStatusPageCacheAndOutage(t *testing.T) {
	s, st := demoServer(t)
	demoStatus(t, st, demoNow, true)
	bs := &brokenStore{Store: st}
	s.Store = bs
	now := demoNow
	s.Now = func() time.Time { return now }
	h := handler(t, s)
	for range 50 {
		get(t, h, "/statut")
	}
	if bs.reads != 1 {
		t.Errorf("%d reads for 50 visitors", bs.reads)
	}
	bs.broken = true
	now = now.Add(time.Minute)
	if res, body := get(t, h, "/statut"); res.StatusCode != 200 || !strings.Contains(body, "Panel de jeux") {
		t.Errorf("store down: the last known page is served, got %d", res.StatusCode)
	}
	s.forgetBoard()
	if res, body := get(t, h, "/statut"); res.StatusCode != http.StatusServiceUnavailable || strings.Contains(body, "10.9.9.9") {
		t.Errorf("nothing to serve: %d %s", res.StatusCode, body)
	}
}

func TestStatusAPI(t *testing.T) {
	_, st, _, h := liveServer(t)
	demoStatus(t, st, demoNow, false)
	tok := newToken(t, st, store.ScopeInfra)
	code, body := apiGet(t, h, tok, "/api/v1/status-page")
	if code != 200 || body["state"] != "down" || len(body["components"].([]any)) != 5 {
		t.Errorf("status-page: %d %v", code, body)
	}
	code, body = apiGet(t, h, tok, "/api/v1/notices?kind=incident&phase=active")
	if code != 200 || len(body["data"].([]any)) != 2 {
		t.Errorf("notices: %d %v", code, body)
	}
	if code, _ = apiGet(t, h, newToken(t, st, store.ScopeBilling), "/api/v1/notices"); code != http.StatusForbidden {
		t.Errorf("billing token: %d", code)
	}
}

// The public page and the operator pages are in English too; what
// operators wrote is never translated.
func TestEnglishStatus(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.Lang = "en"
	demoStatus(t, st, demoNow, true)
	ctx := context.Background()
	// "Réseau", "Connexion" and "Annonces" are in the catalog.
	st.SaveStatusComponent(ctx, status.Component{ID: "net", Name: "Réseau", Group: "Connexion", Target: "tunnel:cloudflare:cf:gone", Public: true})
	st.InsertNotice(ctx, status.Notice{ID: "own", Kind: status.KindIncident, Title: "Annonces", Body: "Connexion", Components: []string{"net"}, Impact: status.Down, Stage: status.Monitoring, Public: true, StartsAt: demoNow})

	_, body := (&browser{t: t, h: h}).get("/statut")
	for _, want := range []string{`<html lang="en">`, "Outage in progress", "Scheduled maintenance", "Past incidents and maintenance", "Cause identified", "From 2026-12-15 19:30 to 2026-12-15 20:30", ": outage, 50 min", ">Réseau<", ">Connexion<", "<h3>Annonces</h3>", "Powered by Cairn"} {
		if !strings.Contains(body, want) {
			t.Errorf("public page: missing %q", want)
		}
	}
	own := []string{"État des services Exemple", "Suivi de nos services.", "Hébergement", "Réseau", "Connexion", "Annonces", "Français"}
	for _, c := range must(st.StatusComponents(ctx)) {
		own = append(own, c.Name)
	}
	for _, n := range must(st.Notices(ctx)) {
		own = append(own, n.Title, n.Body)
		for _, u := range n.Updates {
			own = append(own, u.Body)
		}
	}
	french := func(page, body string) {
		t.Helper()
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			line = strings.TrimSpace(strings.ReplaceAll(line, "&#39;", "'"))
			for _, o := range own {
				line = strings.ReplaceAll(line, o, "")
			}
			if line != "" && isFrench(line) {
				t.Errorf("%s: French left: %q", page, line)
			}
		}
	}
	french("/statut", body)

	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	for _, p := range []string{"/infra/statut", "/infra/statut/composants/net", "/infra/annonces", "/infra/annonces/inc", "/infra/annonces/nouvelle?kind=incident", "/infra/annonces/nouvelle?kind=maintenance", "/infra/annonces/nouvelle"} {
		res, body := b.get(p)
		if res.StatusCode != 200 {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
		french(p, body)
	}
	// Saving a form in English must not rename anything.
	if _, body = b.get("/infra/statut/composants/net"); !strings.Contains(body, `name="name" value="Réseau"`) || !strings.Contains(body, `name="group" value="Connexion"`) {
		t.Error("the form holds a translated name")
	}
	for name, form := range map[string]url.Values{
		"empty": {"kind": {"maintenance"}},
		"leak":  {"kind": {"announcement"}, "title": {"x"}, "body": {"10.0.0.4"}, "public": {"1"}},
	} {
		_, body = b.post("/infra/annonces/nouvelle", "/infra/annonces", form)
		if !strings.Contains(body, `role="alert"`) {
			t.Errorf("%s: no error", name)
		}
		french(name, body)
	}
	b.post("/infra/statut", "/infra/statut/page", url.Values{"title": {"x"}, "public": {"1"}})
	_, body = b.get("/infra/statut")
	if !strings.Contains(body, "Page saved and public") {
		t.Error("outcome not translated")
	}
	// Published but empty, after each way of hiding.
	for _, c := range must(st.StatusComponents(context.Background())) {
		b.post("/infra/statut", "/infra/statut/composants/"+c.ID+"/visibilite", url.Values{"public": {"0"}})
		_, body = b.get("/infra/statut")
		french("hidden "+c.ID, body)
	}
	if !strings.Contains(body, "The page is online, but shows no service.") {
		t.Error("empty page not flagged in English")
	}

	// A visitor without account can switch language.
	res, _ := (&browser{t: t, h: h}).get("/langue/fr?next=/statut")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/statut" {
		t.Errorf("language switch: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// TestCatalogCoversTemplates only reads the console's templates.
func TestCatalogCoversPublicPage(t *testing.T) {
	raw := must(assets.ReadFile("assets/public/status.html"))
	for _, u := range uncovered(string(raw), catalogs["en"]) {
		if !strings.HasPrefix(u, "run\t") && !strings.Contains(u, "{{") && !strings.HasPrefix(u, "/") && isFrench(u) {
			t.Errorf("no English for %q", u)
		}
	}
}
