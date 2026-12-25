package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/expiry"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/tasks"
)

// demoExpiries is one item of each kind that the page tells apart.
func demoExpiries(t testing.TB, st *memory.Store, now time.Time) {
	t.Helper()
	day := 24 * time.Hour
	read := now.Add(-3 * time.Hour)
	domain := func(name string, left time.Duration) store.Expiry {
		return store.Expiry{Key: "domain:" + name, Kind: store.ExpiryDomain, Name: name, Expected: true, Expires: now.Add(left), ReadAt: read, TriedAt: read}
	}
	cert := func(name string, port int, left time.Duration) store.Expiry {
		return store.Expiry{Key: "certificate:" + name, Kind: store.ExpiryCertificate, Name: name, Port: port, Expires: now.Add(left), From: now.Add(left - 90*day), ReadAt: read, TriedAt: read}
	}
	failed := func(e store.Expiry, reason string) store.Expiry {
		e.Expires, e.From, e.ReadAt, e.Reason, e.Failures = time.Time{}, time.Time{}, time.Time{}, reason, 1
		return e
	}
	typed := failed(domain("example.gg", 0), expiry.ReasonNoRegistry)
	typed.Typed = now.Add(61 * day)
	edge := cert("www.example.net", 443, 70*day)
	edge.Edge = true
	stale := cert("eu1.nodes.example.net", 8080, 5*day)
	stale.Expected, stale.Reason, stale.Failures = true, expiry.ReasonNoHTTPS, 2
	private := failed(cert("eu2.nodes.example.net", 8080, 0), expiry.ReasonPrivate)
	private.Expected = true
	renewed := domain("example.org", 340*day)
	renewed.Flag = expiry.FlagAutoRenew
	if err := st.SaveExpiries(context.Background(), []store.Expiry{
		domain("example.net", 12*day+time.Hour), renewed, typed, failed(domain("example.io", 0), expiry.ReasonNoRegistry),
		cert("map.example.net", 443, -2*day), edge, stale, private, failed(cert("play.example.net", 443, 0), expiry.ReasonNoHTTPS),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestExpiryPage(t *testing.T) {
	s, st, b := settingsBrowser(t)
	demoExpiries(t, st, demoNow)
	const p = "/reseau/expirations"
	_, body := b.get(p)
	for _, want := range []string{"example.net", "dans 12 jours", "map.example.net", "date passée", "eu1.nodes.example.net:8080", "ancienne lecture",
		"saisie à la main", "Le registre de cette extension ne publie pas ses dates.", "adresse privée", "Certificat de Cloudflare", "le renouvellement est bien payé",
		"1 nom du DNS ne présente", "Aucune alerte ne partira", "Vérifier maintenant"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q missing", want)
		}
	}
	if strings.Contains(body, "play.example.net") {
		t.Error("a name without HTTPS is in the list")
	}
	if strings.Index(body, "map.example.net") > strings.Index(body, "eu1.nodes.example.net") {
		t.Error("what expired does not come first")
	}
	if _, body := b.get(p + "?etat=none"); !strings.Contains(body, "play.example.net") || strings.Contains(body, "map.example.net") {
		t.Error("filter by state")
	}
	if _, body := b.get(p + "?type=domain&q=EXAMPLE.ORG"); !strings.Contains(body, "example.org") || strings.Contains(body, "example.io") {
		t.Error("filter by name")
	}

	// With a channel for these messages, the warning goes away; without the
	// task, another one comes.
	hook := settingsHook(t)
	b.post("/systeme/reglages/alertes/nouveau?type=webhook", "/systeme/reglages/alertes/nouveau",
		url.Values{"type": {"webhook"}, "name": {"x"}, "secret": {hook}, "event": {"expiry"}})
	if _, body := b.get(p); strings.Contains(body, "Aucune alerte ne partira") {
		t.Error("the channel is not seen")
	}
	b.post(tasksPath, tasksPath, tasksForm(s))
	if _, body := b.get(p); !strings.Contains(body, "La surveillance est arrêtée") || strings.Contains(body, "Vérifier maintenant") {
		t.Error("the page does not say that nothing is watched")
	}

	// Who cannot change the settings sees no way to.
	addUser(t, st, "tech", store.RoleTech)
	tech := &browser{t: t, h: b.h}
	tech.login("tech", testPassword)
	if _, body := tech.get(p); !strings.Contains(body, "map.example.net") || strings.Contains(body, "/systeme/reglages") {
		t.Error("page of a technician")
	}
}

func TestExpirySettings(t *testing.T) {
	s, _, b := settingsBrowser(t)
	form := func(extra ...string) url.Values {
		return tasksForm(s, append([]string{"on_expiry", "1", "expiry_domain_days", "45", "expiry_cert_days", "10", "expiry_auto", "1",
			"expiry_domains", "Exemple.gg 2027-03-01\r\nexemple.fr", "expiry_hosts", "192.168.1.10:8006\nnode1.exemple.fr:8080", "expiry_ignore", "*.test.exemple.fr"}, extra...)...)
	}
	get := func() expiry.Options { return s.Settings.State().Tasks.Expiry.Options }
	if res, body := b.post(tasksPath, tasksPath, form()); res.StatusCode != 303 {
		t.Fatalf("save: %d %s", res.StatusCode, body)
	}
	if o := get(); o.DomainDays != 45 || o.CertificateDays != 10 || o.TypedOnly || len(o.Domains) != 2 || len(o.Hosts) != 2 || len(o.Ignore) != 1 {
		t.Fatalf("options = %+v", o)
	}
	if _, body := b.get(tasksPath); !strings.Contains(body, "node1.exemple.fr:8080") || !strings.Contains(body, `value="45"`) {
		t.Error("the form does not show what is set")
	}
	for k, v := range map[string]string{"expiry_domain_days": "0", "expiry_cert_days": "999", "expiry_domains": "exemple.gg demain", "expiry_hosts": "https://exemple.fr", "expiry_ignore": "a b"} {
		res, body := b.post(tasksPath, tasksPath, form(k, v))
		if res.StatusCode != 422 || !strings.Contains(body, "Expirations : ") {
			t.Errorf("%s=%q: %d", k, v, res.StatusCode)
		}
	}
	// "Recommended" and a form without this section keep the lists.
	b.post(tasksPath, tasksPath+"/conseil", url.Values{})
	b.post(tasksPath, tasksPath, tasksForm(s, "on_expiry", "1"))
	if o := get(); o.DomainDays != 45 || len(o.Domains) != 2 {
		t.Errorf("lists lost: %+v", o)
	}
	b.post(tasksPath, tasksPath, form("expiry_auto", ""))
	if !get().TypedOnly {
		t.Error("automatic watch still on")
	}
	if sp := specOf(s.Settings.State().Tasks, tasks.NameExpiry); sp == nil || sp.Disabled {
		t.Error("task off")
	}
}

func TestExpiryInEnglish(t *testing.T) {
	c := catalogs["en"]
	check := func(s string) {
		if c.text(s) == s {
			t.Errorf("no English for %q", s)
		}
	}
	for _, m := range []map[string]string{expiry.ReasonTexts, expiry.FlagTexts} {
		for _, v := range m {
			check(sentence(v))
		}
	}
	for _, v := range expiryStateLabels {
		check(v)
	}
	s, st, b := settingsBrowser(t)
	s.Lang = "en"
	demoExpiries(t, st, demoNow)
	_, body := b.get("/reseau/expirations")
	for _, want := range []string{"Expiry dates", "in 12 days", "older reading", "typed by hand", "No alert will be sent", "Cloudflare&#39;s certificate"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q missing", want)
		}
	}
}

// settingsHook is a webhook that accepts everything.
func settingsHook(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	return srv.URL + "/hook"
}
