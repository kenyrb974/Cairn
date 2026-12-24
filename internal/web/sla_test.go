package web

import (
	"context"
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

// demoSLA adds, to demoStatus, a commitment with an exclusion, an outage
// nobody declared and the file of an incident.
func demoSLA(t testing.TB, st *memory.Store, now time.Time) {
	t.Helper()
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	at := func(d time.Duration) time.Time { return now.Add(d) }
	check(st.SaveSLACommitment(ctx, sla.Commitment{ID: "games", Name: "Serveurs de jeux", Target: 99_900, Components: []string{"paris", "lille"}, Maintenance: true, NoticeHours: 48, Declared: true,
		Since: now.AddDate(0, -2, 0), CreatedAt: now, CreatedBy: "demo"}))
	check(st.InsertSLAExclusion(ctx, sla.Exclusion{ID: "cut", Commitment: "games", Components: []string{"paris"}, From: at(-21 * 24 * time.Hour), To: at(-21*24*time.Hour + 20*time.Minute),
		Reason: "Coupure électrique du quartier", CreatedAt: now, CreatedBy: "demo"}))
	check(st.SaveStatusComponent(ctx, status.Component{ID: "web", Name: "Site vitrine", Group: "Outils", Target: "node:pterodactyl:eu:1", Position: 60}))
	check(st.InsertPeriod(ctx, status.Period{Component: "web", State: status.Operational, From: at(-72 * time.Hour), To: at(-30 * time.Hour)}))
	check(st.InsertPeriod(ctx, status.Period{Component: "web", State: status.Down, From: at(-30 * time.Hour), To: at(-29 * time.Hour)}))
	check(st.InsertPeriod(ctx, status.Period{Component: "web", State: status.Operational, From: at(-29 * time.Hour), To: now}))
	check(status.EditFile(ctx, st, "inc", func(f *status.IncidentFile) error {
		if err := f.AddNote(status.Note{At: at(-30 * time.Minute), By: "keny", Body: "Le disque sdb est plein d'erreurs."}); err != nil {
			return err
		}
		return f.AddAction(status.FollowUp{ID: "a", Text: "Commander un disque d'avance", By: "keny", At: at(-10 * time.Minute)})
	}))
}

// demoSLAEnglish is the same with texts an English reader would write, so
// that what is left in French comes from Cairn.
func demoSLAEnglish(t testing.TB, st *memory.Store, now time.Time) {
	t.Helper()
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	end := now.Add(-20 * time.Hour)
	check(st.SaveStatusComponent(ctx, status.Component{ID: "eu1", Name: "Games", Target: "node:pterodactyl:eu:1"}))
	check(st.InsertPeriod(ctx, status.Period{Component: "eu1", State: status.Operational, From: now.Add(-72 * time.Hour), To: now.Add(-30 * time.Hour)}))
	check(st.InsertPeriod(ctx, status.Period{Component: "eu1", State: status.Down, From: now.Add(-30 * time.Hour), To: end}))
	check(st.InsertPeriod(ctx, status.Period{Component: "eu1", State: status.Operational, From: end, To: now}))
	check(st.InsertNotice(ctx, status.Notice{ID: "one", Kind: status.KindIncident, Title: "Crash", Body: "Down.", Components: []string{"eu1"}, Impact: status.Down, Stage: status.Resolved,
		StartsAt: now.Add(-30 * time.Hour), ClosedAt: &end, CreatedAt: now.Add(-29 * time.Hour), CreatedBy: "sam"}))
	check(st.SaveSLACommitment(ctx, sla.Commitment{ID: "en", Name: "Game hosting", Target: 99_900, Components: []string{"eu1"}, Maintenance: true, NoticeHours: 48, Since: now.AddDate(0, 0, -20), CreatedBy: "sam"}))
	check(st.InsertSLAExclusion(ctx, sla.Exclusion{ID: "x", Commitment: "en", From: now.Add(-30 * time.Hour), To: now.Add(-29 * time.Hour), Reason: "Power cut", CreatedAt: now, CreatedBy: "sam"}))
}

func TestSLAFromConsole(t *testing.T) {
	s, st, _, h := liveServer(t) // 2026-12-13 19:30 in Paris
	ctx := context.Background()
	s.loginLimiter = newLimiter(1000, 1000)
	demoStatus(t, st, demoNow, false)
	addUser(t, st, "boss", store.RoleCEO)
	addUser(t, st, "helper", store.RoleStaff)
	b := &browser{t: t, h: h}
	b.login("boss", testPassword)

	form := url.Values{"name": {"Panel <b>"}, "target": {"99,9"}, "since": {"2026-12-01"}, "component": {"panel"}, "maintenance": {"1"}, "notice": {"48"}, "declared": {"1"}}
	for field, bad := range map[string]string{"target": "101", "since": "demain", "component": "nope", "notice": "-1", "name": ""} {
		f := url.Values{}
		for k, v := range form {
			f[k] = v
		}
		f.Set(field, bad)
		if res, body := b.post(slaPath+"/nouveau", slaPath, f); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `role="alert"`) {
			t.Errorf("%s=%q: %d", field, bad, res.StatusCode)
		}
	}
	if l := must(st.SLACommitments(ctx)); len(l) != 0 {
		t.Fatalf("a refused form was saved: %+v", l)
	}
	res, _ := b.post(slaPath+"/nouveau", slaPath, form)
	page := res.Header.Get("Location")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(page, slaPath+"/") {
		t.Fatalf("create: %d %s", res.StatusCode, page)
	}
	id := strings.TrimPrefix(page, slaPath+"/")

	// 50 minutes down since December 1st, for 44 allowed in the month: over,
	// whatever happens next.
	_, body := b.get(page)
	for _, want := range []string{"Panel &lt;b&gt;", "Non tenu", "50 min", "44 min", "dépassée de", "Tout ce qui n&#39;est pas"} {
		if !strings.Contains(body, want) && !strings.Contains(body, strings.ReplaceAll(want, "&#39;", "'")) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "Panel <b>") {
		t.Error("the name is not escaped")
	}

	// Leave the outage out, with a reason.
	ex := url.Values{"component": {"panel"}, "from": {"2026-12-06T19:30"}, "to": {"2026-12-06T20:20"}, "month": {"2026-12"}}
	if res, _ := b.post(page, page+"/exclusions", ex); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("exclusion without a reason: %d", res.StatusCode)
	}
	ex.Set("reason", "Coupure du fournisseur")
	if res, _ := b.post(page, page+"/exclusions", ex); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("exclusion: %d", res.StatusCode)
	}
	if _, body = b.get(page); strings.Contains(body, "Non tenu") || !strings.Contains(body, "Tenu à ce jour") || !strings.Contains(body, "Coupure du fournisseur") {
		t.Error("the exclusion does not count, or is not shown")
	}
	res, body = b.get(page + "/rapport.csv?month=2026-12")
	if res.StatusCode != 200 || !strings.Contains(body, "2026-12;Panel <b>;Panel de jeux;99,90 %;100,00 %") || !strings.Contains(body, ";3000") {
		t.Errorf("report: %d %s", res.StatusCode, body)
	}
	if res, _ := b.get(page + "/rapport.csv?month=2020-01"); res.StatusCode != http.StatusBadRequest {
		t.Errorf("month without measures: %d", res.StatusCode)
	}
	excl := must(st.SLAExclusions(ctx))
	b.post(page, page+"/exclusions/"+excl[0].ID+"/retirer", url.Values{})
	if _, body = b.get(page); !strings.Contains(body, "Non tenu") || !strings.Contains(body, "Retirée") {
		t.Error("a removed exclusion no longer counts, and stays on record")
	}

	// Two people change it: the second is told, and loses nothing.
	form.Set("version", "1")
	form.Set("target", "95")
	if res, _ := b.post(page+"/modifier", page+"/modifier", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("change: %d", res.StatusCode)
	}
	form.Set("name", "Autre nom")
	if res, body := b.post(page+"/modifier", page+"/modifier", form); res.StatusCode != http.StatusConflict || !strings.Contains(body, "Autre nom") {
		t.Errorf("change of an old version: %d", res.StatusCode)
	}

	// Staff reads, and changes nothing.
	helper := &browser{t: t, h: h}
	helper.login("helper", testPassword)
	if _, body = helper.get(page); !strings.Contains(body, "Non tenu") && !strings.Contains(body, "Tenu") || strings.Contains(body, "exclusions\"><input") || strings.Contains(body, "Terminer l'engagement") {
		t.Error("staff page")
	}
	if res, _ := b.post(page, page+"/terminer", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("end: %d", res.StatusCode)
	}
	l := must(st.SLACommitments(ctx))
	if len(l) != 1 || l[0].Until == nil || l[0].Target != 95_000 || l[0].Name != "Panel <b>" {
		t.Errorf("after the end: %+v", l)
	}
	ev := must(st.ListAudit(ctx, store.AuditFilter{Target: "sla:" + id}))
	if len(ev) != 12 { // create, exclude, include, two changes (one refused), end
		t.Errorf("audit: %d entries", len(ev))
	}
}

// Time that was not measured is shown as such, and never as available.
func TestSLASaysWhatItDoesNotKnow(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.loginLimiter = newLimiter(1000, 1000)
	ctx := context.Background()
	st.SaveStatusComponent(ctx, status.Component{ID: "p", Name: "Panel", Target: "source:eu"})
	st.InsertPeriod(ctx, status.Period{Component: "p", State: status.Operational, From: demoNow.Add(-2 * time.Hour), To: demoNow})
	st.SaveSLACommitment(ctx, sla.Commitment{ID: "c", Name: "x", Target: 99_900, Components: []string{"p"}, Since: demoNow.AddDate(0, 0, -5)})
	b := &browser{t: t, h: h}
	b.login("ops", testPassword)
	_, body := b.get(slaPath + "/c")
	if !strings.Contains(body, "Mesure incomplète") || !strings.Contains(body, "100,00 %") || !strings.Contains(body, "au pire 1,666 %") {
		t.Error("two hours measured out of five days pass for a kept commitment")
	}
	b.login("compta", testPassword)
	if res, _ := b.get(slaPath + "/c"); res.StatusCode != http.StatusForbidden {
		t.Errorf("billing account: %d", res.StatusCode)
	}
}

func TestAPISLA(t *testing.T) {
	s, st := demoServer(t)
	demoStatus(t, st, demoNow, false)
	demoSLA(t, st, demoNow)
	h := handler(t, s)
	tok := newToken(t, st, store.PermSLA)
	code, body := apiGet(t, h, tok, "/api/v1/sla?month=2026-11")
	if code != 200 || len(data(body)) != 2 {
		t.Fatalf("%d %v", code, body)
	}
	row := data(body)[0].(map[string]any)
	if row["component"] != "paris" || row["down_seconds"].(float64) != 30*60 || row["excluded_seconds"].(float64) != 20*60 || row["verdict"] != "kept" || row["ongoing"] != false {
		t.Errorf("november: %v", row)
	}
	if code, _ := apiGet(t, h, tok, "/api/v1/sla?month=x"); code != http.StatusBadRequest {
		t.Errorf("bad month: %d", code)
	}
	if code, _ := apiGet(t, h, newToken(t, st, store.ScopeBilling), "/api/v1/sla"); code != http.StatusForbidden {
		t.Errorf("billing token: %d", code)
	}
}
