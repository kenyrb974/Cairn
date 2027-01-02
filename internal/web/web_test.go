package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/distribution"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// local makes a request look like a browser on the machine of Cairn, the
// only one that may read the console before any account exists.
func local(r *http.Request) *http.Request {
	r.Host, r.RemoteAddr = "127.0.0.1:8080", "127.0.0.1:50000"
	return r
}

func get(t *testing.T, h http.Handler, path string) (*http.Response, string) {
	t.Helper()
	req := local(httptest.NewRequest(http.MethodGet, path, nil))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

func handler(t *testing.T, s *Server) http.Handler {
	t.Helper()
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestEveryPageRenders(t *testing.T) {
	s, st := demoServer(t)
	demoStatus(t, st, demoNow, false)
	demoSLA(t, st, demoNow)
	h := handler(t, s)
	pages := map[string][]string{
		incidentsPath:          {"Pannes mesurées sans incident", "Lenteurs à Lille", "Incidents passés", "À écrire"},
		noticesPath + "/inc":   {"Chronologie", "Clients à prévenir", "Un disque est en cause", "Note interne"},
		slaPath:                {"Serveurs de jeux", "99,90", "Serveurs Paris"},
		slaPath + "/games":     {"Ce qui est promis", "Mois par mois", "Clients concernés"},
		"/":                    {"Tableau de bord", "Anomalies à traiter", "Capacité des nodes", "Finances du mois", "eu1"},
		"/facturation/clients": {"Alice Martin", "Bob Leroy"},
		"/facturation/clients/" + url.PathEscape("clientxcms:main:1"): {"alice@example.net", "survie-alice", "Paiements"},
		"/facturation/services": {"survie-alice", "Probable (email", "Aucun lien"},
		"/facturation/services/" + url.PathEscape("clientxcms:main:101"): {"survie-alice", "external_id", "cairn suspend -service clientxcms:main:101"},
		"/infra/serveurs": {"test-staff", "Suspendu"},
		"/infra/serveurs/" + url.PathEscape("pterodactyl:eu:12"): {"bob-modded", "D01"},
		"/infra/nodes":                      {"eu1.nodes.example.net", "92 %", "web1", "Plesk", "backup"},
		performancePath:                     {"Aucune mesure", "toutes les 5 minutes"},
		"/reseau/expirations":               {"Aucune date lue"},
		"/reseau":                           {"example.net", "play.example.net", "panel"},
		"/reseau/adresses":                  {"Aucune plage d", "203.0.113.0/24"},
		netguardPath:                        {"Aucun node séparé", "Aucun lien"},
		"/infra/sauvegardes":                {"Sources de sauvegarde", "Proxmox Backup Server", "Vérification ratée", "En retard", "test-staff", "Dernière en échec", "Google Drive"},
		"/infra/sauvegardes?state=running":  {"bob-creative", "En cours"},
		"/anomalies":                        {"D01", "D02", "D03", "D04", "D08", "D11", "D12", "D13", "Règles"},
		"/facturation/rentabilite":          {"Chiffre d'affaires", "Seuil de rentabilité", "déc. 2026", "CFE estimée", "web1"},
		"/facturation/rentabilite?node=eu1": {"Filtre actif"},
		"/facturation/rentabilite?from=2026-03&to=2026-05": {"mars 2026", "mai 2026"},
		"/facturation/prix":                {"Minecraft 6 Go", "calculé", "Après l'ACRE", "Machine à choisir"},
		"/facturation/prix?marge=50":       {"Ceci est un essai"},
		machineProfitPath:                  {"Machine par machine", "eu1"},
		machineProfitPath + "?machine=eu1": {"Services sur cette machine"},
		needsPath:                          {"Node par node", "eu2"},
		churnPath:                          {"Offre par offre", "Minecraft 4 Go"},
		simulationPath:                     {"Que veux-tu essayer", "Minecraft 4 Go"},
		simulationPath + "?offre=Minecraft+4+Go&clients=12&prix=9&actuels=1&remise=50&duree=2": {"Coût de la remise", "Écart sur 12 mois"},
		cashPath:                           {"Combien y a-t-il sur tes comptes", "Version prudente", "survie-alice", "Cotisations T4 2026"},
		controlsPath:                       {"Contrôle incomplet"},
		invoicesPath:                       {"FAC-2026-", "Payée", "Remboursé cette année"},
		invoicesPath + "?q=fac-2026-001":   {"FAC-2026-001"},
		"/facturation/cotisations":         {"Tes déclarations", "Cotisations T3 2026", "15,9 %"},
		"/facturation/livre":               {"Registre intègre", "FAC-2026-001"},
		"/facturation/livre?kind=purchase": {"Registre des achats", "ACH-001"},
		logsPath:                           {"Logs", "demandent un compte"},
		"/systeme/journal":                 {"suspend", "Réussie"},
		appearancePath:                     {"Nom, couleur et logo", "Télécharger ma distribution", "<title>Apparence · Cairn</title>"},
		"/systeme/sources":                 {"ClientXCMS", "Liens fiables"},
		"/healthz":                         {"ok"},
		"/assistant":                       {"Expliquer une panne", "assistant est éteint"},
		"/systeme/api":                     {"/api/v1/services", "cairn token create", "per_page"},
	}
	// All pages share one index of the inventory: none may change it.
	ix, err := s.latestIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	shared := func() string {
		return fmt.Sprintf("%+v %+v %+v %+v %+v %+v", *ix.inv, *ix.drift, ix.customers, ix.services, ix.servers, ix.findings)
	}
	before := shared()
	for path, want := range pages {
		res, body := get(t, h, path)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d\n%s", path, res.StatusCode, body)
			continue
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %q", path, w)
			}
		}
		if strings.Contains(body, "<script") {
			t.Errorf("%s: contains a script tag", path)
		}
		if after := shared(); after != before {
			t.Errorf("%s: changes what the other pages read", path)
			before = after
		}
	}
}

func TestEscapesSourceData(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	_, body := get(t, h, "/facturation/clients")
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Fatal("customer name not escaped")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("escaped customer name not shown")
	}
}

func TestSecurityHeadersAndReadOnly(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	res, _ := get(t, h, "/")
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Errorf("CSP = %q", csp)
	}
	for _, k := range []string{"X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
		if res.Header.Get(k) == "" {
			t.Errorf("missing header %s", k)
		}
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("pages must not be cached: %q", res.Header.Get("Cache-Control"))
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		for _, p := range []string{"/", "/facturation/services", "/nope"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, local(httptest.NewRequest(m, p, strings.NewReader("x=1"))))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: status %d, want 405", m, p, rec.Code)
			}
		}
	}
}

func TestEmptyStore(t *testing.T) {
	s := &Server{Store: memory.New(), Version: "test"}
	h := handler(t, s)
	for _, p := range []string{"/", "/facturation/clients", "/facturation/services", "/infra/serveurs", "/infra/nodes", performancePath, "/reseau", "/reseau/adresses", netguardPath, "/anomalies", "/facturation/rentabilite", "/facturation/prix", cashPath, controlsPath, machineProfitPath, needsPath, churnPath, simulationPath, "/facturation/cotisations", "/facturation/livre", "/systeme/journal", "/systeme/sources", ticketsPath, "/assistant", incidentsPath, slaPath} {
		res, body := get(t, h, p)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: status %d\n%s", p, res.StatusCode, body)
		}
	}
	_, body := get(t, h, "/")
	if !strings.Contains(body, "Bienvenue dans Cairn") {
		t.Error("onboarding not shown on an empty store")
	}
	_, body = get(t, h, "/facturation/rentabilite")
	if !strings.Contains(body, "Les finances ne sont pas encore réglées") {
		t.Error("finance page should explain the missing settings")
	}
}

func TestFilters(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	_, body := get(t, h, "/facturation/services?status=suspended")
	if !strings.Contains(body, "chloe-smp") || strings.Contains(body, "survie-alice") {
		t.Error("status filter")
	}
	_, body = get(t, h, "/facturation/services?link=none")
	if !strings.Contains(body, "david-rust") || strings.Contains(body, "bob-modded") {
		t.Error("link filter")
	}
	_, body = get(t, h, "/infra/serveurs?node="+url.QueryEscape("pterodactyl:eu:2"))
	if !strings.Contains(body, "test-staff") || strings.Contains(body, "survie-alice") {
		t.Error("node filter")
	}
	_, body = get(t, h, "/anomalies?code=D03")
	if !strings.Contains(body, "test-staff") || strings.Contains(body, "bob-modded</a>") {
		t.Error("rule filter")
	}
	_, body = get(t, h, "/infra/nodes?state=template")
	if !strings.Contains(body, "debian-12") {
		t.Error("template filter")
	}
	res, _ := get(t, h, "/facturation/rentabilite?node=nope")
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown node: %d", res.StatusCode)
	}
	res, _ = get(t, h, "/facturation/rentabilite?from=2026-06&to=2026-01")
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("reversed period: %d", res.StatusCode)
	}
}

func TestPagination(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	_, body := get(t, h, "/facturation/livre")
	if !strings.Contains(body, "1 / 3") || !strings.Contains(body, "page=2") {
		t.Error("ledger should have 3 pages of 100")
	}
	_, body = get(t, h, "/facturation/livre?page=3")
	if !strings.Contains(body, "3 / 3") {
		t.Error("page 3")
	}
	_, body = get(t, h, "/facturation/livre?page=99")
	if !strings.Contains(body, "3 / 3") {
		t.Error("page beyond the end should clamp")
	}
}

func TestNotFound(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	for _, p := range []string{"/nope", "/facturation/services/" + url.PathEscape("clientxcms:main:999"), "/facturation/clients/x", "/infra/serveurs/a:b:c"} {
		res, body := get(t, h, p)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d", p, res.StatusCode)
		}
		if !strings.Contains(body, "Retour au tableau de bord") {
			t.Errorf("%s: not the styled error page", p)
		}
	}
}

func TestCSVExports(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	res, body := get(t, h, "/facturation/rentabilite.csv?year=2026")
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("report csv: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if !strings.HasPrefix(body, "mois;ca;taux") || strings.Count(body, "\n") != 13 {
		t.Errorf("report csv:\n%s", body)
	}
	res, body = get(t, h, "/facturation/livre.csv?kind=purchase")
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Disposition"), "registre-des-achats") {
		t.Fatalf("ledger csv: %d", res.StatusCode)
	}
	// A supplier name that looks like a formula must not run in a spreadsheet.
	if strings.Contains(body, ";=HYPERLINK") || !strings.Contains(body, "'=HYPERLINK") {
		t.Errorf("formula not neutralised:\n%s", body[:min(len(body), 400)])
	}
}

func TestTamperedLedgerIsShown(t *testing.T) {
	s, st := demoServer(t)
	h := handler(t, s)
	st.Tamper(3, func(e *finance.Entry) { e.Amount += 100 })
	_, body := get(t, h, "/facturation/livre")
	if !strings.Contains(body, "Chaîne rompue") {
		t.Error("tampering not reported")
	}
}

func TestStaleInventoryBanner(t *testing.T) {
	s, _ := demoServer(t)
	s.Now = func() time.Time { return demoNow.Add(72 * time.Hour) }
	h := handler(t, s)
	_, body := get(t, h, "/")
	if !strings.Contains(body, "Inventaire ancien") {
		t.Error("stale banner missing")
	}
}

func TestStaticAssets(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	res, body := get(t, h, "/static/cairn.css")
	if res.StatusCode != 200 || !strings.Contains(body, "--accent") {
		t.Fatalf("css: %d", res.StatusCode)
	}
	if !strings.Contains(body, "prefers-color-scheme: light") {
		t.Error("light theme missing")
	}
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/css") {
		t.Errorf("css content type %q", res.Header.Get("Content-Type"))
	}
	res, _ = get(t, h, "/static/favicon.svg")
	if res.StatusCode != 200 {
		t.Errorf("favicon: %d", res.StatusCode)
	}
	// The stylesheet only names fonts that are embedded, and the CSP lets them load.
	fonts := regexp.MustCompile(`url\("([^"]+)"\)`).FindAllStringSubmatch(body, -1)
	if len(fonts) == 0 {
		t.Error("no font in the stylesheet")
	}
	for _, f := range fonts {
		res, _ := get(t, h, "/static/"+f[1])
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "font/woff2" {
			t.Errorf("%s: %d %q", f[1], res.StatusCode, res.Header.Get("Content-Type"))
		}
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "font-src 'self'") {
		t.Errorf("CSP = %q", csp)
	}
}

// demoAddresses adds two ranges, reservations, and two conflicts.
func demoAddresses(t *testing.T, s *Server) {
	ctx, day := context.Background(), s.today()
	mustRange(t, s, "IP publiques Paris", "203.0.113.0/24")
	mustRange(t, s, "Réseau interne", "10.0.0.0/24")
	if _, err := s.Settings.SaveService(ctx, "", settings.ManualService{Name: "VPS de David", Customer: "clientxcms:main:4", Status: core.StatusActive, IPs: ips("203.0.113.10")}, 0, "demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Settings.SaveMachine(ctx, "", settings.ManualMachine{Name: "vps-test", Type: "vps", Address: "203.0.113.30"}, 0, "demo"); err != nil {
		t.Fatal(err)
	}
	for ip, x := range map[string]settings.IPReservation{
		"203.0.113.2":  {Label: "Routeur de secours"},
		"203.0.113.20": {Label: "VPS commandé", Customer: "clientxcms:main:2", Until: finance.Date{Time: day.AddDate(0, 0, 14)}},
		"203.0.113.21": {Label: "Essai gratuit", Customer: "clientxcms:main:3", Until: finance.Date{Time: day.AddDate(0, 0, -3)}},
		"203.0.113.30": {Label: "Futur node", Host: "pterodactyl:eu:2"},
	} {
		if err := s.Settings.Reserve(ctx, netip.MustParseAddr(ip), x, 0, "demo"); err != nil {
			t.Fatal(err)
		}
	}
}

// demoTyped adds a customer, their VPS and a service, as typed by hand.
func demoTyped(t *testing.T, s *Server) {
	ctx := context.Background()
	day := s.today()
	c, err := s.Settings.SaveCustomer(ctx, "", settings.ManualCustomer{Name: "Jean Démo", Email: "jean@example.org"}, 0, "demo")
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Settings.SaveMachine(ctx, "", settings.ManualMachine{Name: "vps-jean", Type: "vps", Provider: "Hébergeur Exemple", Address: "203.0.113.77",
		Customer: core.ManualRef(c).String(), Cost: 1190, Since: day, Renewal: day, Backups: "NAS du bureau"}, 0, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Settings.SaveService(ctx, "", settings.ManualService{Name: "Site de Jean", Customer: core.ManualRef(c).String(), Host: core.ManualRef(m).String(),
		Status: core.StatusActive}, 0, "demo"); err != nil {
		t.Fatal(err)
	}
}

// TestDemoServe serves the demo data so the console can be looked at
// without real systems:
//
//	CAIRN_WEB_DEMO=127.0.0.1:8099 go test ./internal/web -run TestDemoServe -timeout 0
//
// With CAIRN_PORTAL_DEMO=127.0.0.1:8098 as well, the customer portal is
// served there with the same data. CAIRN_DISTRIBUTION dresses both, as it
// does the real ones.
func TestDemoServe(t *testing.T) {
	addr := os.Getenv("CAIRN_WEB_DEMO")
	if addr == "" {
		t.Skip("set CAIRN_WEB_DEMO=127.0.0.1:8099 to browse the demo console")
	}
	s, st := demoServer(t)
	if dir := os.Getenv(distribution.Env); dir != "" {
		d, err := distribution.Load(dir, "dev")
		if err != nil {
			t.Fatal(err)
		}
		s.Distribution, s.Brand = d, &brand.Live{Base: d.Look(), Store: st}
	}
	s.Now = time.Now                       // sessions expire on the real clock
	fakeCloudflare(t, s, newFakeSources()) // actions work, on fake systems only
	s.Logf = t.Logf
	inv := demoInventory()
	inv.CollectedAt = time.Now().Add(-time.Minute)
	demoNetguard(t, st, inv, time.Now())
	st.SaveInventory(context.Background(), inv)
	demoBills(t, s, st, time.Now())
	demoMismatches(t, st, time.Now())
	demoConfiguration(t, s, st)
	s.Operator = withLogs{s.Operator, demoLogs{s.Now}}
	demoTyped(t, s)
	demoExpiries(t, st, time.Now().UTC())
	demoAssistant(t, s) // a simulated provider, with an answer written in advance
	demoGrowth(t, st, time.Now())
	demoRooms(t, st, time.Now())
	demoUsage(t, st, time.Now())
	demoAgents(t, st, time.Now())
	demoAddresses(t, s)
	now := time.Now().UTC().Truncate(time.Second)
	demoStatus(t, st, now, true) // the status page is on /statut
	page, _ := st.StatusPage(context.Background())
	page.Machines = false // like a new page: visitors do not need the load of the machines
	st.SaveStatusPage(context.Background(), page)
	demoSLA(t, st, now)
	demoChecks(t, s)
	demoStatusFigures(t, st, now, s.Settings.State().Checks[0].ID)
	go s.WatchChecks(context.Background())
	go s.WatchStatus(context.Background())
	if os.Getenv("CAIRN_WEB_DEMO_ANONYMOUS") == "" {
		for name, role := range map[string]string{"demo": store.RoleAdmin, "ceo": store.RoleCEO, "comptable": store.RoleAccountant,
			"staff": store.RoleStaff, "technicien": store.RoleTech} {
			u, err := store.NewUser(name, "demo-cairn-2026", []string{role}, "demo", demoNow)
			if err != nil {
				t.Fatal(err)
			}
			st.CreateUser(context.Background(), u)
		}
	}
	withSelfBackup(t, s)
	demoExtension(t, s, st)
	x, d := demoTickets(time.Now())
	s.Operator = ticketOperator{s.Operator, []core.TicketReader{x, d}}
	demoAutomations(t, s, st)
	if portalAddr := os.Getenv("CAIRN_PORTAL_DEMO"); portalAddr != "" {
		demoPortal(t, s, st, portalAddr)
		s.PublishUsage(context.Background())
	}
	s.Jobs = &jobs.Runner{Store: st, Lock: s.actionLock(), Now: time.Now, Logf: t.Logf}
	s.Automations.Actions = s.RuleActions()
	s.RegisterJobs()
	demoAsked(t, s, st)
	go s.Jobs.Loop(context.Background())
	go s.WatchClientActions(context.Background())
	h := handler(t, s)
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	fmt.Printf("Console de démonstration : http://%s  (comptes demo, ceo, comptable, staff, technicien ; mot de passe demo-cairn-2026 ; données et systèmes fictifs)\n", addr)
	if err := srv.ListenAndServe(); err != nil {
		t.Fatal(err)
	}
}
