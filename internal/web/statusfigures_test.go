package web

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/sla"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// demoStatusFigures adds a watched address with its response times, a year of
// old notices and a published commitment. Call it after demoStatus.
func demoStatusFigures(t testing.TB, st *memory.Store, now time.Time, check string) {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SaveStatusComponent(ctx, status.Component{ID: "site", Name: "Site internet", Group: "Outils", Target: checkTarget + check, Public: true, Position: 45}))
	must(st.InsertPeriod(ctx, status.Period{Component: "site", State: status.Operational, From: now.AddDate(0, 0, -200), To: now.AddDate(0, 0, -120)}))
	must(st.InsertPeriod(ctx, status.Period{Component: "site", State: status.Down, From: now.AddDate(0, 0, -120), To: now.AddDate(0, 0, -120).Add(3 * time.Hour)}))
	must(st.InsertPeriod(ctx, status.Period{Component: "site", State: status.Operational, From: now.AddDate(0, 0, -120).Add(3 * time.Hour), To: now}))
	for h := range 24 * 200 {
		must(st.AddTimes(ctx, map[string]time.Duration{checkTarget + check: time.Duration(120+h/40) * time.Millisecond}, now.Add(-time.Duration(h)*time.Hour)))
	}
	end := now.AddDate(0, 0, -120).Add(3 * time.Hour)
	must(st.InsertNotice(ctx, status.Notice{ID: "spring", Kind: status.KindIncident, Title: "Site coupé", Body: "Le site ne répondait plus.", Components: []string{"site"}, Impact: status.Down, Stage: status.Resolved, Public: true,
		StartsAt: now.AddDate(0, 0, -120), ClosedAt: &end, CreatedAt: now.AddDate(0, 0, -120), CreatedBy: "keny"}))
	must(st.SaveSLACommitment(ctx, sla.Commitment{ID: "web", Name: "Site et espace client", Target: 99_900, Components: []string{"site", "billing"}, Public: true, Maintenance: true, Since: now.AddDate(0, -3, 0), CreatedAt: now, CreatedBy: "keny"}))
	must(st.SaveSLACommitment(ctx, sla.Commitment{ID: "own", Name: "Objectif interne", Target: 99_990, Components: []string{"site"}, Since: now.AddDate(0, -3, 0), CreatedAt: now, CreatedBy: "keny"}))
}

func TestStatusFigures(t *testing.T) {
	_, st, _, h := liveServer(t)
	demoStatus(t, st, demoNow, true)
	demoStatusFigures(t, st, demoNow, "site-demo")
	demoUsage(t, st, demoNow)
	anon := &browser{t: t, h: h}
	_, body := anon.get("/statut")
	for _, want := range []string{"Disponibilité globale", "24 heures", "12 mois", "mesuré depuis le", "3 h", " ms</td>", // table
		"Site et espace client", "99,90 % promis par mois", "Tenu à ce jour",
		"Services opérationnels", "Serveurs hébergés", "Machines en ligne",
		"Statistiques techniques", "Processeur", "en moyenne", "<h3>Serveurs Paris</h3>",
		`href="https://www.hebergeur.example/"`, "hebergeur.example</span>", "durée : 50 min"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, no := range []string{"Objectif interne", "Site coupé", "check:", "site-demo", "proxmox", "pve", "eu1", "Stockage interne", "mc-survie", "backup"} {
		if strings.Contains(body, no) {
			t.Errorf("the page contains %q", no)
		}
	}
	if _, body := anon.get("/statut?historique=annee"); !strings.Contains(body, "Site coupé") || !strings.Contains(body, "durée : 3 h") {
		t.Error("the year does not show an old incident")
	}

	// Everything but the title goes, one box each.
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	b.post("/infra/statut", "/infra/statut/page", url.Values{"title": {"Nos services"}, "public": {"1"}})
	_, body = anon.get("/statut")
	for _, no := range []string{"Disponibilité globale", "Services opérationnels", "Statistiques techniques", "hebergeur.example", "promis par mois"} {
		if strings.Contains(body, no) {
			t.Errorf("still there: %q", no)
		}
	}
	if res, body := b.post("/infra/statut", "/infra/statut/page", url.Values{"title": {"Nos services"}, "site": {"javascript:alert(1)"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Adresse du site") {
		t.Errorf("bad site: %d", res.StatusCode)
	}
}

// A page saved by an older version has none of the new fields.
func TestStatusFiguresOfAnOldPage(t *testing.T) {
	_, st, _, h := liveServer(t)
	demoStatus(t, st, demoNow, true)
	demoUsage(t, st, demoNow)
	if err := st.SaveStatusPage(context.Background(), status.Page{Title: "Avant", Public: true}); err != nil {
		t.Fatal(err)
	}
	_, body := (&browser{t: t, h: h}).get("/statut")
	if !strings.Contains(body, "Disponibilité globale") || strings.Contains(body, "Temps de réponse") {
		t.Error("the availability of public components is shown, without a response time")
	}
	for _, no := range []string{"Statistiques techniques", "Serveurs hébergés", "Processeur"} {
		if strings.Contains(body, no) {
			t.Errorf("shown without being asked: %q", no)
		}
	}
}

func TestPublishedPromiseLeaksNothing(t *testing.T) {
	_, st, _, h := liveServer(t)
	demoStatus(t, st, demoNow, true)
	addUser(t, st, "boss", store.RoleCEO)
	b := &browser{t: t, h: h}
	b.login("boss", testPassword)
	form := url.Values{"name": {"Serveur 10.0.0.4"}, "target": {"99,9"}, "since": {"2026-12-01"}, "component": {"panel"}, "public": {"1"}}
	if res, _ := b.post("/infra/sla/nouveau", "/infra/sla", form); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("an address was published: %d", res.StatusCode)
	}
	form.Del("public")
	if res, _ := b.post("/infra/sla/nouveau", "/infra/sla", form); res.StatusCode != http.StatusSeeOther {
		t.Errorf("kept in the console: %d", res.StatusCode)
	}
}

// Only answers are timed.
func TestResponseTimesAreKept(t *testing.T) {
	s, st, _ := settingsBrowser(t)
	demoChecks(t, s)
	s.lookAtChecks(t.Context())
	s.lookAtChecks(t.Context())
	list, err := st.Times(t.Context(), s.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	_, hour := status.HourOf(s.Now())
	got := map[string]status.Took{}
	for _, x := range list {
		got[x.Component] = x.Hours[hour]
	}
	want := map[string]status.Took{}
	for _, c := range s.Settings.State().Checks {
		switch c.Name {
		case "Panel":
			want[checkTarget+c.ID] = status.Took{Count: 2, Micros: 168_000}
		case "Domaine principal":
			want[checkTarget+c.ID] = status.Took{Count: 2, Micros: 18_000}
		}
	}
	if len(got) != 2 || !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// A group has one line of bars, and each service its own on demand.
func TestStatusGroups(t *testing.T) {
	_, st, _, h := liveServer(t)
	demoStatus(t, st, demoNow, true)
	demoStatusFigures(t, st, demoNow, "site-demo")
	anon := &browser{t: t, h: h}
	bars := `<svg class="uptime"`
	_, body := anon.get("/statut")
	if n := strings.Count(body, bars); n != 2 {
		t.Errorf("%d lines of bars, want one per group", n)
	}
	for _, want := range []string{"Voir chaque service", "Pannes mesurées", `panne, 50 min · Panel de jeux`, `height="14"`, `<span class="sub">Panne du panel</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "Disque pve1") || strings.Contains(body, "Stockage interne") {
		t.Error("an internal name is on the page")
	}
	_, body = anon.get("/statut?services=detail")
	if n := strings.Count(body, bars); n != 5 || !strings.Contains(body, "Regrouper") || !strings.Contains(body, "historique=annee&amp;services=detail") {
		t.Errorf("%d lines of bars, want one per service", n)
	}
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	b.post("/infra/statut", "/infra/statut/page", url.Values{"title": {"Court"}, "public": {"1"}})
	if _, body = anon.get("/statut"); strings.Contains(body, "Pannes mesurées") {
		t.Error("the outages follow the box of the availability")
	}
}
