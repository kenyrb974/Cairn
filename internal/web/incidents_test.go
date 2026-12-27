package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestIncidentCentre(t *testing.T) {
	_, st, _, h := liveServer(t)
	ctx := context.Background()
	demoStatus(t, st, demoNow, true)
	demoSLA(t, st, demoNow)
	// Down for ten minutes, and still down.
	st.SaveStatusComponent(ctx, status.Component{ID: "now", Name: "Machine en panne", Target: "node:pterodactyl:eu:1"})
	st.InsertPeriod(ctx, status.Period{Component: "now", State: status.Down, From: demoNow.Add(-10 * time.Minute), To: demoNow})
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	_, body := b.get(incidentsPath)
	i := strings.Index(body, "/infra/annonces/nouvelle?component=now")
	if i < 0 || !strings.Contains(body, "Ouvrir un dossier interne") {
		t.Fatal("measured outages without an incident are not listed")
	}
	link := strings.ReplaceAll(body[i:i+strings.Index(body[i:], `"`)], "&amp;", "&")
	if _, form := b.get(link); !strings.Contains(form, `value="now" checked`) || !strings.Contains(form, `value="2026-12-13T19:20"`) {
		t.Error("the form is not filled from the measure")
	}

	// The one that is over gets an internal file, with the measured span.
	i = strings.Index(body, `name="panne" value="`) + len(`name="panne" value="`)
	key := body[i : i+strings.Index(body[i:], `"`)]
	res, _ := b.post(incidentsPath, incidentsPath, url.Values{"panne": {strings.ReplaceAll(key, "&#43;", "+")}})
	page := res.Header.Get("Location")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(page, noticesPath+"/") {
		t.Fatalf("open a file: %d %s (%s)", res.StatusCode, page, key)
	}
	var got status.Notice
	for _, n := range must(st.Notices(ctx)) {
		if noticesPath+"/"+n.ID == page {
			got = n
		}
	}
	if got.Public || got.ClosedAt == nil || !got.StartsAt.Equal(demoNow.Add(-30*time.Hour)) || got.ClosedAt.Sub(got.StartsAt) != time.Hour || got.Stage != status.Resolved {
		t.Errorf("file: %+v", got)
	}
	if _, body = b.get(incidentsPath); strings.Contains(body, key) || !strings.Contains(body, "Panne relevée : Site vitrine") {
		t.Error("the outage is still listed as undeclared")
	}
	b.post(incidentsPath, incidentsPath, url.Values{"panne": {key}})
	b.post(incidentsPath, incidentsPath, url.Values{"panne": {"now@2026-12-13T18:20:00Z"}}) // still going on: it must be declared
	if n := len(must(st.Notices(ctx))); n != 6 {
		t.Errorf("%d notices", n)
	}
	if _, body = (&browser{t: t, h: h}).get("/statut"); strings.Contains(body, "Panne relevée") {
		t.Error("an internal file is public")
	}
}

func TestIncidentFile(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.loginLimiter = newLimiter(1000, 1000)
	ctx := context.Background()
	demoStatus(t, st, demoNow, true)
	end := demoNow.Add(-time.Hour)
	st.InsertNotice(ctx, status.Notice{ID: "p", Kind: status.KindIncident, Title: "Panne à Paris", Body: "Paris ne répond plus.", Components: []string{"paris", "panel"}, Impact: status.Down, Stage: status.Resolved,
		Public: true, StartsAt: demoNow.Add(-3 * time.Hour), CreatedAt: demoNow.Add(-170 * time.Minute), CreatedBy: "ops", ClosedAt: &end})
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	const page, base = noticesPath + "/p", incidentsPath + "/p"
	send := func(path string, form url.Values, want int) string {
		t.Helper()
		res, body := b.post(page, base+path, form)
		if res.StatusCode != want {
			t.Errorf("%s %v: %d, want %d", path, form, res.StatusCode, want)
		}
		return body
	}
	_, body := b.get(page)
	for _, want := range []string{"Clients à prévenir", "alice@example.net", "Paris ne répond plus.", "quelles machines sont derrière", "Panel de jeux", "Durée : 2 h"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	send("/notes", url.Values{"note": {""}}, 422)
	send("/notes", url.Values{"note": {"<i>alim</i> grillée sur 10.0.0.4"}}, 303)
	send("/machines", url.Values{"machine": {"nope:x:1"}}, 422)
	send("/machines", url.Values{"machine": {"pterodactyl:eu:2"}}, 303)
	if _, body = b.get("/infra/nodes/" + url.PathEscape("pterodactyl:eu:2")); !strings.Contains(body, page) {
		t.Error("a machine added to the file does not show the incident on its page")
	}
	hit := func() []string {
		return must(st.Notices(ctx))[slices.IndexFunc(must(st.Notices(ctx)), func(n status.Notice) bool { return n.ID == "p" })].Machines
	}
	if got := hit(); !slices.Equal(got, []string{"pterodactyl:eu:2"}) { // where the customer portal reads them
		t.Errorf("machines of the notice: %v", got)
	}
	send("/machines", url.Values{"machine": {"pterodactyl:eu:2"}, "retirer": {"1"}}, 303)
	if got := hit(); len(got) != 0 {
		t.Errorf("machine still there: %v", got)
	}
	if strings.Contains(body, "dans leur espace client") {
		t.Error("the portal is said to tell customers while it is off")
	}
	set := must(st.PortalSettings(ctx))
	set.Incidents = true
	if err := st.SavePortalSettings(ctx, set); err != nil {
		t.Fatal(err)
	}
	if _, body = b.get(page); !strings.Contains(body, "dans leur espace client") {
		t.Error("the page does not say that the portal tells the customers")
	}
	send("/bilan", url.Values{"done": {"1"}}, 422)
	send("/bilan", url.Values{"cause": {"Alimentation"}, "lessons": {"Doubler les alimentations"}}, 303)
	if body = send("/bilan", url.Values{"cause": {"Mon texte"}}, 409); !strings.Contains(body, "Mon texte") {
		t.Error("a review typed at the same time is lost")
	}
	send("/actions", url.Values{"text": {"Commander une alimentation"}}, 303)
	f := must(st.IncidentFile(ctx, "p"))
	if len(f.Notes) != 1 || f.Review.Cause != "Alimentation" || f.Review.DoneAt != nil || len(f.Actions) != 1 {
		t.Fatalf("file: %+v", f)
	}
	send("/actions/"+f.Actions[0].ID, url.Values{"done": {"1"}}, 303)
	send("/actions/nope", url.Values{"done": {"1"}}, 422)
	_, body = b.get(page)
	if !strings.Contains(body, "&lt;i&gt;alim") || strings.Contains(body, "<i>alim") || !strings.Contains(body, "Doubler les alimentations") {
		t.Error("the page does not show the file, or does not escape it")
	}
	if _, body = (&browser{t: t, h: h}).get("/statut"); strings.Contains(body, "grillée") || strings.Contains(body, "Alimentation") || !strings.Contains(body, "Panne à Paris") {
		t.Error("the public page must show the incident, never its file")
	}

	res, body := b.get(base + "/rapport.md")
	if res.StatusCode != 200 || !strings.Contains(body, "# Panne à Paris") || !strings.Contains(body, "[x] Commander une alimentation") || strings.Contains(body, "alice@") {
		t.Errorf("report: %d\n%s", res.StatusCode, body)
	}
	if _, body = b.get(noticesPath + "/old"); !strings.Contains(body, "machines à préciser") || strings.Contains(body, "Aucun client à prévenir") {
		t.Error("unknown machines pass for no customer hit")
	}
	res, body = b.get(base + "/clients.csv")
	if res.StatusCode != 200 || !strings.Contains(body, "alice@example.net") {
		t.Errorf("customers: %d", res.StatusCode)
	}
	for _, p := range []string{"/maint/clients.csv", "/nope/rapport.md"} { // not incidents
		if res, _ := b.get(incidentsPath + p); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
	}
	if n := len(must(st.ListAudit(ctx, store.AuditFilter{Target: "notice:p"}))); n != 12 { // note, machine in and out, review, two actions
		t.Errorf("audit: %d entries", n)
	}
}

func TestIncidentAlerts(t *testing.T) {
	s, st, _, h := liveServer(t)
	ctx := context.Background()
	var minutes atomic.Int64 // alerts read the clock in the background
	s.Now = func() time.Time { return demoNow.Add(time.Duration(minutes.Load()) * time.Minute) }
	sink := &alertSink{}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{sink}, Now: s.Now}
	st.SaveStatusComponent(ctx, status.Component{ID: "eu1", Name: "Paris", Target: "node:pterodactyl:eu:1"})
	st.SaveStatusComponent(ctx, status.Component{ID: "src", Name: "Panel", Target: "source:eu"})
	inv := demoInventory()
	tick := func(n int, state string) {
		t.Helper()
		for range n {
			minutes.Add(1)
			inv.CollectedAt = s.Now()
			for i := range inv.VMs {
				if inv.VMs[i].Name == "eu1" {
					inv.VMs[i].Status = state
				}
			}
			st.SaveInventory(ctx, inv)
			if err := s.recordStatus(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	count := func(want string) (n int) {
		s.Wait(ctx)
		sink.mu.Lock()
		defer sink.mu.Unlock()
		for _, e := range sink.events {
			if strings.Contains(e.Title, want) {
				n++
			}
		}
		return n
	}
	tick(3, "running")
	tick(4, "stopped")
	if n := count("panne mesurée"); n != 0 {
		t.Errorf("%d alerts for a short outage", n)
	}
	tick(10, "stopped")
	if n := count("panne mesurée sans incident déclaré : Paris"); n != 1 {
		t.Errorf("%d alerts, want 1", n)
	}
	tick(2, "running")
	if n := count("fin de la panne mesurée : Paris"); n != 1 {
		t.Errorf("%d alerts at the end, want 1", n)
	}

	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	form := url.Values{"kind": {"incident"}, "title": {"Paris"}, "body": {"En panne."}, "impact": {"down"}, "stage": {"investigating"}, "component": {"eu1"}}
	b.post("/infra/annonces/nouvelle?kind=incident", "/infra/annonces", form)
	if n := count("incident : Paris"); n != 0 {
		t.Error("alert sent without the box ticked")
	}
	form.Set("title", "Paris 2")
	form.Set("alert", "1")
	res, _ := b.post("/infra/annonces/nouvelle?kind=incident", "/infra/annonces", form)
	if n := count("incident : Paris 2"); n != 1 {
		t.Errorf("%d alerts, want 1", n)
	}
	if _, body := b.get(res.Header.Get("Location")); !strings.Contains(body, "Alerte lancée vers l'équipe") && !strings.Contains(body, "Alerte lancée vers l&#39;équipe") {
		t.Error("the alert is not in the timeline")
	}
	// Declared: the measure repeats nothing.
	tick(12, "stopped")
	if n := count("panne mesurée sans incident"); n != 1 {
		t.Errorf("alert about a declared outage: %d", n)
	}
}
