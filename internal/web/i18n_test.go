package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// frenchRe spots French left in English text: accented letters, French
// quotes and frequent short words.
var frenchRe = regexp.MustCompile(`[àâçéèêëîïôûùüÿœÀÂÇÉÈÊÎÔÛÙ«»]|\b(?i:le|la|les|des|du|de|et|ou|un|une|pour|avec|dans|sur|par|sans|aucun|aucune|tous|toutes|mois|compte|jeton|serveurs?|nouveau|nouvelle|au|aux|est|sont|ton|tes|ta|ce|cette|retape)\b`)

// Text that stays French on purpose: names of French systems and files.
var frenchAllowed = []string{"start.bat compte", "Chloé Dubois", "Français", "Avant mise à jour"}

func isFrench(s string) bool {
	for _, a := range frenchAllowed {
		s = strings.ReplaceAll(s, a, "")
	}
	return frenchRe.MatchString(s)
}

// TestCatalogCoversTemplates lists the French text of the templates that
// the English catalog does not translate. Add the missing strings to
// i18n_en.go.
func TestCatalogCoversTemplates(t *testing.T) {
	c := catalogs["en"]
	entries, err := fs.Glob(assets, "assets/templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range entries {
		b, err := fs.ReadFile(assets, path)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range uncovered(string(b), c) {
			if !strings.HasPrefix(u, "run\t") && !strings.Contains(u, "{{") && !strings.HasPrefix(u, "/") && isFrench(u) {
				t.Errorf("%s: no English for %q", path, u)
			}
		}
	}
}

func TestCatalogPatterns(t *testing.T) {
	c := catalogs["en"]
	for in, want := range map[string]string{
		"Tableau de bord": "Dashboard",
		"  Annuler ":      "  Cancel ",
		"Rôles de « alice » changés, avec effet immédiat.":     "Roles of “alice” changed, effective immediately.",
		"Écriture n°12 inscrite : 2026-03-01, Alice, 12,50 €.": "Entry no. 12 recorded: 2026-03-01, Alice, 12,50 €.",
		"3 jours": "3 days",
		"déc. 2026 : CA 10 €, résultat 2 €, seuil 8 €": "Dec 2026: revenue 10 €, profit 2 €, break-even 8 €",
		"Alice Martin": "Alice Martin",
	} {
		if got := c.text(in); got != want {
			t.Errorf("text(%q) = %q, want %q", in, got, want)
		}
	}
}

// visibleText drops tags, so that class names and URLs are not checked.
var tagRe = regexp.MustCompile(`(?s)<[^>]*>`)

func TestEnglishConsole(t *testing.T) {
	s, st := demoServer(t)
	s.Lang = "en"
	demoSLAEnglish(t, st, demoNow)
	h := handler(t, s)
	pages := map[string][]string{
		incidentsPath:          {"Incident centre", "To write", "Past incidents"},
		noticesPath + "/one":   {"Timeline", "Customers to notify", "Affected machines"},
		slaPath:                {"Promised availability", "Missed"},
		slaPath + "/en":        {"What is promised", "Month by month", "Customers covered"},
		"/":                    {"Dashboard", "Issues to handle", "Node capacity", `lang="en"`},
		"/facturation/clients": {"Customers", "Alice Martin"},
		"/facturation/clients/" + url.PathEscape("clientxcms:main:1"): {"Payments"},
		"/facturation/services": {"Probable (email", "No link"},
		"/facturation/services/" + url.PathEscape("clientxcms:main:101"): {"cairn suspend -service clientxcms:main:101"},
		"/infra/serveurs": {"Suspended"},
		"/infra/serveurs/" + url.PathEscape("pterodactyl:eu:12"): {"D01"},
		"/infra/nodes":                     {"92 %"},
		"/reseau":                          {"DNS zones", "Subdomains", "Unknown tunnel"},
		"/reseau/domaines/map.example.net": {"Server address and port"},
		"/reseau/domaines/old.example.net": {"No service found"},
		"/reseau/tunnels/" + url.PathEscape("cloudflare:cf:t2"): {"On the tunnel"},
		netguardPath:                        {"Separated nodes", "No link"},
		"/reseau/cloudflare":                {"Linked accounts"},
		"/anomalies":                        {"Rules"},
		"/facturation/rentabilite":          {"Revenue", "Break-even", "Dec 2026", "Estimated CFE"},
		"/facturation/rentabilite?node=eu1": {"Filter active"},
		machineProfitPath:                   {"Machine by machine"},
		machineProfitPath + "?machine=eu1":  {"Services on this machine"},
		needsPath:                           {"Node by node"},
		churnPath:                           {"Cancellations", "Offer by offer"},
		simulationPath + "?offre=Minecraft+4+Go&clients=12&prix=9&actuels=1&remise=50&duree=2": {"Simulation", "Cost of the discount"},
		cashPath:                           {"Cash flow", "Cautious version", "Next movements"},
		cashPath + "?solde=100&perte=3":    {"This is a trial"},
		controlsPath:                       {"Checks", "Incomplete check"},
		"/facturation/prix":                {"Offers and prices", "After ACRE", "Machine not chosen", "2027-03-01"},
		invoicesPath:                       {"Invoices", "Paid this month", "Refunded this year"},
		"/facturation/cotisations":         {"Your declarations", "Contributions Q3 2026"},
		appearancePath:                     {"Name, colour and logo", "Download my distribution", "the one of Cairn"},
		"/facturation/livre":               {"Register intact"},
		"/facturation/livre?kind=purchase": {"Purchase register"},
		"/systeme/journal":                 {"Succeeded"},
		"/systeme/sources":                 {"Reliable links"},
		"/systeme/api":                     {"Access", "any token"},
		"/connexion":                       {"Sign in"},
		"/nulle-part":                      {"Page not found"},
		"/infra/sauvegardes":               {"Backups"},
		"/assistant":                       {"The assistant is off"},
		logsPath:                           {"Logs need an account"},
	}
	for path, want := range pages {
		res, body := get(t, h, path)
		if res.StatusCode != http.StatusOK && path != "/nulle-part" {
			t.Errorf("%s: status %d", path, res.StatusCode)
			continue
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %q", path, w)
			}
		}
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if line = strings.TrimSpace(line); line != "" && isFrench(line) {
				t.Errorf("%s: French left: %q", path, line)
			}
		}
	}
}

func TestLanguageSwitch(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	for next, want := range map[string]string{
		"/facturation/clients": "/facturation/clients",
		"//evil.example":       "/",
		"https://evil.example": "/",
		`/\evil.example`:       "/",
		"":                     "/",
	} {
		req := httptest.NewRequest(http.MethodGet, "/langue/en?next="+url.QueryEscape(next), nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != want {
			t.Errorf("next=%q: %d %q, want redirect to %q", next, rec.Code, rec.Header().Get("Location"), want)
		}
		cookies := rec.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != langCookie || cookies[0].Value != "en" {
			t.Errorf("next=%q: cookies %v", next, cookies)
		}
	}
	// The cookie switches the console to English; French stays the default.
	req := local(httptest.NewRequest(http.MethodGet, "/", nil))
	req.AddCookie(&http.Cookie{Name: langCookie, Value: "en"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "Dashboard") {
		t.Error("cookie en: dashboard not in English")
	}
	if _, body := get(t, h, "/"); !strings.Contains(body, "Tableau de bord") {
		t.Error("no cookie: dashboard not in French")
	}
	if res, _ := get(t, h, "/langue/de"); res.StatusCode != http.StatusNotFound {
		t.Errorf("/langue/de: status %d", res.StatusCode)
	}
}

func TestEnglishActions(t *testing.T) {
	s, _, _, h := liveServer(t)
	s.Lang = "en"
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	french := func(page, body string) {
		t.Helper()
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if line = strings.TrimSpace(line); line != "" && isFrench(line) {
				t.Errorf("%s: French left: %q", page, line)
			}
		}
	}
	service := "/facturation/services/" + url.PathEscape("clientxcms:main:101")
	for _, page := range []string{"/compte", "/systeme/comptes", "/systeme/jetons", service + "/suspendre",
		"/facturation/livre/nouvelle", "/facturation/livre/nouvelle?kind=purchase", "/facturation/livre/1/annuler", "/facturation/livre/1/rembourser"} {
		res, body := b.get(page)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d", page, res.StatusCode)
		}
		french(page, body)
	}
	b.post(service+"/suspendre", service+"/suspendre", url.Values{"confirm_service": {"102"}})
	_, plan := b.get(service + "/suspendre")
	if !strings.Contains(plan, "Wrong confirmation: nothing was done.") {
		t.Error("refusal not in English")
	}
	b.post(service+"/suspendre", service+"/suspendre", url.Values{"confirm_service": {"101"}})
	_, done := b.get(service)
	if !strings.Contains(done, "Suspension done and verified.") {
		t.Error("outcome not in English")
	}
	french(service, done)
	b.post("/systeme/jetons", "/systeme/jetons", url.Values{"name": {"grafana"}, "scope": {"billing"}, "days": {"30"}})
	_, tokens := b.get("/systeme/jetons")
	if !strings.Contains(tokens, "Copy it now: it will never be shown again.") {
		t.Error("token flash not in English")
	}
	french("/systeme/jetons", tokens)
}
