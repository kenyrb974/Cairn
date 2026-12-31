package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store"
)

// TestRolesOnEveryPage opens each page and sends each form as each role,
// straight to the address: what the menu hides must be refused too.
func TestRolesOnEveryPage(t *testing.T) {
	const (
		admin, ceo, accountant, staff, tech = store.RoleAdmin, store.RoleCEO, store.RoleAccountant, store.RoleStaff, store.RoleTech
		billing, infra, network             = store.RoleBilling, store.RoleInfra, store.RoleNetwork
	)
	s, st, f, h := liveServer(t)
	withConsoleSettings(t, s, st)
	withAutomations(t, s, st)
	turnOnAssistant(t, s, "http://localhost:1", 50) // its links show
	ipRange := mustRange(t, s, "Paris", "203.0.113.0/24")
	demoStatus(t, st, demoNow, false)
	demoSLA(t, st, demoNow)
	s.loginLimiter = newLimiter(1000, 1000) // one login per role
	service := "/facturation/services/" + url.PathEscape("clientxcms:main:101")
	customer := "/facturation/clients/" + url.PathEscape("clientxcms:main:1")
	node := "/infra/nodes/" + url.PathEscape("pterodactyl:eu:1")
	all := []string{admin, ceo, accountant, staff, tech, billing, infra, network}
	issues := []string{ceo, staff, tech, billing, infra, network}
	pages := map[string][]string{ // admin opens everything
		"/": all, "/compte": all, "/statut": all,
		"/changements":                   all,
		"/recherche":                     all,
		"/recherche?q=alice":             all,
		"/recherche/suggestions?q=alice": all,
		"/recherche?q=203.0.113.10":      all,
		ticketsPath:                      {ceo, staff},
		"/facturation/croissance":        {ceo, accountant, staff, billing},
		"/facturation/a-payer":           {ceo, accountant, billing},
		"/facturation/prix":              {ceo, accountant, billing},
		machineProfitPath:                {ceo, accountant, billing}, offerProfitPath: {ceo, accountant, billing}, needsPath: {ceo, staff, tech, infra}, emptyingPath: {ceo, staff, tech, infra},
		churnPath: {ceo, accountant, staff, billing}, simulationPath: {ceo, accountant, billing},
		cashPath:                          {ceo, accountant, billing},
		controlsPath:                      {ceo, accountant, billing},
		invoicesPath:                      {ceo, accountant, billing},
		"/facturation/cotisations":        {ceo, accountant, billing},
		"/facturation/impayes":            {ceo, accountant, billing},
		"/facturation/reglements":         {ceo, accountant, billing},
		"/facturation/banque":             {ceo, accountant, billing},
		"/facturation/echeances/nouvelle": {ceo, accountant, billing},
		logsPath:                          {tech},
		netguardPath:                      {ceo, staff, tech, infra},
		"/infra/capacite":                 {ceo, staff, tech, infra},
		stopsPath:                         {ceo, staff, tech, infra},
		performancePath:                   {ceo, staff, tech, infra},
		node:                              {ceo, staff, tech, infra},
		node + "/clients.csv":             {ceo, staff, tech, infra},
		"/infra/serveurs/" + url.PathEscape("pterodactyl:eu:12"):                 {ceo, staff, tech, infra},
		"/infra/serveurs/" + url.PathEscape("pterodactyl:eu:11") + "/redemarrer": {tech, infra},
		customersPath + "/nouveau":                                               {ceo, staff, billing}, servicesPath + "/nouveau": {ceo, staff, billing}, machinesPath + "/nouvelle": {tech, infra},
		"/reseau/expirations": {ceo, staff, tech, network},
		addressesPath:         {ceo, staff, tech, network}, ipRange: {ceo, staff, tech, network}, "/recherche?q=203.0.113.9": all,
		rangesPath + "/nouvelle": {tech, network}, ipRange + "/modifier": {tech, network}, reservePath: {tech, network}, reservePath + "?ip=203.0.113.10": {tech, network},
		"/reseau/cloudflare":                                    {ceo, staff, tech, network},
		"/reseau/domaines/map.example.net":                      {ceo, staff, tech, network},
		"/reseau/tunnels/" + url.PathEscape("cloudflare:cf:t2"): {ceo, staff, tech, network},
		"/anomalies":           issues,
		"/facturation/clients": {ceo, accountant, staff, billing}, service: {ceo, accountant, staff, billing},
		service + "/suspendre":         {ceo, staff, billing},
		"/facturation/rentabilite":     {ceo, accountant, billing},
		"/facturation/rentabilite.csv": {ceo, accountant, billing},
		"/facturation/livre":           {ceo, accountant, billing},
		monthlyPath:                    {ceo, accountant, billing}, monthlyPath + ".zip": {ceo, accountant, billing},
		"/facturation/livre.csv":      {ceo, accountant, billing},
		"/facturation/livre/nouvelle": {ceo, accountant, billing},
		"/infra/serveurs":             {ceo, staff, tech, infra},
		"/infra/nodes":                {ceo, staff, tech, infra},
		"/infra/sauvegardes":          {ceo, staff, tech, infra},
		"/reseau":                     {ceo, staff, tech, network},
		"/infra/statut":               {ceo, staff, tech, infra},
		"/infra/annonces":             {ceo, staff, tech, infra},
		"/infra/annonces/nouvelle":    {ceo, staff, tech, infra},
		"/systeme/journal":            {ceo},
		"/systeme/sources":            {ceo, tech},
		"/systeme/comptes":            {ceo},
		"/systeme/espace-client":      {ceo}, lettersPath: {ceo}, lettersPath + "/reset/fr": {ceo},
		"/systeme/comptes/ops/roles": {},
		"/systeme/jetons":            {},
		"/systeme/extensions":        {ceo},
		"/systeme/api":               {},
		settingsHome:                 {}, sourcesPath: {}, sourcesPath + "/main": {}, sourcesPath + "/nouveau?type=whmcs": {},
		healthPath: {}, tasksPath: {}, alertsPath: {}, alertsPath + "/nouveau?type=email": {}, financePath: {}, appearancePath: {}, appearancePath + "/distribution.zip": {}, selfBackupPath: {}, signInPath: {},
		automationsPath: {ceo, tech, infra}, automationHistoryPath: {ceo, tech, infra},
		automationsPath + "/nouvelle?quand=sold_memory": {ceo, tech, infra}, automationsPath + "/regles/ram": {ceo, tech, infra},
		assistantPath: {ceo, staff, tech}, assistantSettings: {}, assistantUsage: {}, assistantSettings + "?fournisseur=mistral": {},
	}
	forms := map[string][]string{
		ticketsPath + "/x/client":               {ceo, staff},
		"/facturation/banque":                   {ceo, accountant, billing},
		"/facturation/banque/x/ignorer":         {ceo, accountant, billing},
		"/facturation/banque/x/reprendre":       {ceo, accountant, billing},
		"/facturation/banque/releves/x/retirer": {ceo, accountant, billing},
		"/facturation/echeances/nouvelle":       {ceo, accountant, billing},
		"/facturation/echeances/x/payer":        {ceo, accountant, billing},
		"/facturation/echeances/x/classer":      {ceo, accountant, billing},
		"/facturation/echeances/x/rouvrir":      {ceo, accountant, billing},
		"/facturation/echeances/x/arreter":      {ceo, accountant, billing},
		"/reseau/domaines/map.example.net":      {tech, network},
		"/reseau/cloudflare":                    {tech, network},
		rangesPath + "/nouvelle":                {tech, network}, ipRange + "/modifier": {tech, network}, ipRange + "/retirer": {tech, network},
		reservePath: {tech, network}, releasePath: {tech, network},
		"/reseau/cloudflare/x/retirer": {tech, network},
		service + "/suspendre":         {ceo, staff, billing}, service + "/reactiver": {ceo, staff, billing},
		"/facturation/livre/nouvelle":  {ceo, accountant, billing},
		"/facturation/livre/1/annuler": {ceo, accountant, billing}, "/facturation/livre/1/rembourser": {ceo, accountant, billing},
		"/facturation/import": {ceo, accountant, billing},
		"/infra/actualiser":   {tech, infra},
		"/infra/serveurs/" + url.PathEscape("pterodactyl:eu:11") + "/redemarrer": {tech, infra},
		"/infra/statut/page":                    {ceo, staff, tech, infra},
		"/infra/statut/composants":              {ceo, staff, tech, infra},
		"/infra/statut/composants/x/visibilite": {ceo, staff, tech, infra}, "/infra/statut/composants/x/deplacer": {ceo, staff, tech, infra},
		"/infra/annonces": {ceo, staff, tech, infra},
		incidentsPath:     {ceo, staff, tech, infra}, incidentsPath + "/x/notes": {ceo, staff, tech, infra}, incidentsPath + "/x/machines": {ceo, staff, tech, infra},
		incidentsPath + "/x/bilan": {ceo, staff, tech, infra}, incidentsPath + "/x/brouillon": {ceo, staff, tech, infra}, incidentsPath + "/x/actions": {ceo, staff, tech, infra}, incidentsPath + "/x/actions/y": {ceo, staff, tech, infra},
		slaPath: {ceo}, slaPath + "/x/modifier": {ceo}, slaPath + "/x/terminer": {ceo}, slaPath + "/x/exclusions": {ceo}, slaPath + "/x/exclusions/y/retirer": {ceo},
		customersPath + "/nouveau": {ceo, staff, billing}, servicesPath + "/nouveau": {ceo, staff, billing}, machinesPath + "/nouvelle": {tech, infra},
		customersPath + "/x/modifier": {ceo, staff, billing}, customersPath + "/x/retirer": {ceo, staff, billing}, service + "/modifier": {ceo, staff, billing}, service + "/retirer": {ceo, staff, billing},
		service + "/lien": {}, machinesPath + "/x/modifier": {tech, infra}, machinesPath + "/x/retirer": {tech, infra},
		settingsHome + "/importer": {}, sourcesPath + "/nouveau": {}, sourcesPath + "/main": {}, sourcesPath + "/main/pause": {}, sourcesPath + "/main/retirer": {},
		tasksPath: {}, tasksPath + "/conseil": {}, tasksPath + "/fichier": {}, tasksPath + "/inventory/lancer": {},
		alertsPath: {}, alertsPath + "/nouveau": {}, alertsPath + "/x": {}, alertsPath + "/x/retirer": {}, financePath: {}, financePath + "/fichier": {}, appearancePath: {},
		signInPath: {}, signInPath + "/fournisseurs": {}, signInPath + "/fournisseurs/x/retirer": {}, "/systeme/comptes/ops/externe/retirer": {},
		selfBackupPath: {}, selfBackupPath + "/lancer": {}, selfBackupPath + "/verifier": {}, selfBackupPath + "/essayer": {}, selfBackupPath + "/objectifs": {},
		automationsPath + "/nouvelle": {ceo, tech, infra}, automationsPath + "/regles/x": {ceo, tech, infra},
		automationsPath + "/regles/x/mode": {ceo, tech, infra}, automationsPath + "/regles/x/retirer": {ceo, tech, infra},
		assistantPath: {ceo, staff, tech}, assistantPath + "/x/masquer": {ceo, staff, tech}, assistantPath + "/x/envoyer": {ceo, staff, tech}, assistantPath + "/x/effacer": {ceo, staff, tech},
		assistantSettings: {}, assistantSettings + "/desactiver": {},
		"/systeme/extensions": {}, "/systeme/extensions/mises-a-jour": {}, "/systeme/extensions/org.cairn.x/approuver": {},
		"/systeme/comptes": {}, "/systeme/comptes/ops/roles": {}, "/systeme/comptes/ops/desactiver": {},
		customer + "/espace/inviter": {ceo, staff, billing}, customer + "/espace/x/retirer": {ceo, staff, billing},
		customer + "/espace/x/mot-de-passe": {ceo, staff, billing}, customer + "/espace/x/2fa/retirer": {ceo, staff, billing}, customer + "/espace/x/annuler": {ceo, staff, billing},
		"/systeme/espace-client": {}, "/systeme/espace-client/connexions": {}, "/systeme/espace-client/connexions/x": {}, "/systeme/espace-client/site": {}, lettersPath + "/reset/fr": {}, "/systeme/espace-client/mail": {}, "/systeme/espace-client/mail/retirer": {}, "/systeme/espace-client/connexions/x/retirer": {},
		"/systeme/comptes/ops/mot-de-passe": {}, "/systeme/comptes/ops/2fa/retirer": {}, "/systeme/jetons": {},
	}
	records := map[string][]string{
		"/facturation/clients/": {ceo, accountant, staff, billing}, "/facturation/services/": {ceo, accountant, staff, billing},
		"/infra/serveurs/": {ceo, staff, tech, infra}, "/infra/nodes/": {ceo, staff, tech, infra},
		"/reseau/domaines/": {ceo, staff, tech, network}, "/reseau/tunnels/": {ceo, staff, tech, network},
	}
	hrefRe := regexp.MustCompile(`href="(/[^"#?]*)`)
	for _, role := range all {
		name := "role-" + role
		addUser(t, st, name, role)
		b := &browser{t: t, h: h}
		b.login(name, testPassword)
		opens := func(list []string) bool { return role == admin || slices.Contains(list, role) }
		for path, who := range pages {
			res, body := b.get(path)
			want := http.StatusForbidden
			if opens(who) {
				want = http.StatusOK
			}
			if res.StatusCode != want {
				t.Errorf("%s GET %s: %d, want %d", role, path, res.StatusCode, want)
				continue
			}
			// No page may lead its reader to a refusal.
			for _, m := range hrefRe.FindAllStringSubmatch(body, -1) {
				if who, ok := pages[strings.ReplaceAll(m[1], "&amp;", "&")]; ok && !opens(who) {
					t.Errorf("%s: %s links to %s, which is refused", role, path, m[1])
				}
				for prefix, who := range records {
					if strings.HasPrefix(m[1], prefix) && !opens(who) {
						t.Errorf("%s: %s links to the record %s, which is refused", role, path, m[1])
					}
				}
			}
			if !opens([]string{ceo, accountant, billing}) && res.StatusCode == 200 && strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
				for _, money := range []string{"Encaissé", "Coût mensuel", "Chiffre d", "69,99", "43,49", "FAC-2026"} {
					if strings.Contains(body, money) {
						t.Errorf("%s: %s shows money (%s)", role, path, money)
					}
				}
			}
		}
		// The CSRF token is valid, so a refusal can only come from the role.
		// Empty forms: an allowed role gets a validation answer, not a 403.
		calls := len(f.calls)
		for path, who := range forms {
			if opens(who) {
				continue
			}
			if res, _ := b.post("/compte", path, url.Values{"role": {"admin"}, "confirm_service": {"101"}}); res.StatusCode != http.StatusForbidden {
				t.Errorf("%s POST %s: %d, want 403", role, path, res.StatusCode)
			}
		}
		if len(f.calls) != calls {
			t.Errorf("%s: a refused form reached the sources", role)
		}
		for path, who := range forms {
			if role == admin || !opens(who) || path == "/facturation/import" || path == "/infra/actualiser" {
				continue
			}
			if res, _ := b.post("/compte", path, url.Values{}); res.StatusCode == http.StatusForbidden {
				t.Errorf("%s POST %s: refused", role, path)
			}
		}
	}
	if u, _ := st.UserByName(context.Background(), "ops"); u.DisabledAt != nil || !slices.Equal(u.Roles, []string{infra, network}) {
		t.Errorf("ops changed: %+v", u)
	}
}

func TestChangeRoles(t *testing.T) {
	_, st, _, h := liveServer(t)
	ctx := context.Background()
	boss := &browser{t: t, h: h}
	boss.login("keny", testPassword)
	compta := &browser{t: t, h: h}
	compta.login("compta", testPassword)
	if res, _ := compta.get("/anomalies"); res.StatusCode != 200 {
		t.Fatal("the former billing role lost a page")
	}
	const path = "/systeme/comptes/compta/roles"
	if _, body := boss.get(path); !regexp.MustCompile(`value="billing" checked`).MatchString(body) {
		t.Error("the current role is not ticked")
	}
	if res, _ := boss.post(path, path, url.Values{}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("no role: %d", res.StatusCode)
	}
	if res, _ := boss.post(path, path, url.Values{"role": {"root"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("unknown role: %d", res.StatusCode)
	}
	boss.post(path, path, url.Values{"role": {"accountant"}})
	if u, _ := st.UserByName(ctx, "compta"); !slices.Equal(u.Roles, []string{"accountant"}) {
		t.Fatalf("roles = %v", u.Roles)
	}
	// Same session, new rights at once.
	for p, want := range map[string]int{"/facturation/livre": 200, "/anomalies": 403} {
		if res, _ := compta.get(p); res.StatusCode != want {
			t.Errorf("%s: %d, want %d", p, res.StatusCode, want)
		}
	}
	// Not on yourself: an administrator always remains.
	boss.post("/systeme/comptes", "/systeme/comptes/keny/roles", url.Values{"role": {"staff"}})
	if u, _ := st.UserByName(ctx, "keny"); !slices.Equal(u.Roles, []string{"admin"}) {
		t.Fatalf("own roles changed: %v", u.Roles)
	}
	ev, _ := st.ListAudit(ctx, store.AuditFilter{Target: "user:compta"})
	if !slices.ContainsFunc(ev, func(e store.AuditEvent) bool {
		return e.Action == "user.roles" && e.Step == store.StepDone && strings.Contains(e.Detail, "billing -> accountant")
	}) {
		t.Errorf("audit: %+v", ev)
	}
}

// Finer scopes: a token for the accountant's tool reads money, nothing else.
func TestFineScopes(t *testing.T) {
	_, st, _, h := liveServer(t)
	fin, cust := newToken(t, st, store.PermFinance), newToken(t, st, store.PermCustomers)
	for path, want := range map[string][2]int{
		"/api/v1/finance/ledger": {200, 403}, "/api/v1/finance/report": {200, 403},
		"/api/v1/customers": {403, 200}, "/api/v1/services": {403, 200},
		"/api/v1/servers": {403, 403}, "/api/v1/drift": {403, 403}, "/api/v1/notices": {403, 403}, "/api/v1/audit": {403, 403},
	} {
		for i, tok := range []string{fin, cust} {
			if code, _ := apiGet(t, h, tok, path); code != want[i] {
				t.Errorf("%s with token %d: %d, want %d", path, i, code, want[i])
			}
		}
	}
}

// Every menu entry and role text exists in English.
func TestMenuInEnglish(t *testing.T) {
	c := catalogs["en"]
	check := func(s string) {
		if s != "" && c.text(s) == s && isFrench(s) {
			t.Errorf("no English for %q", s)
		}
	}
	for _, g := range menu {
		check(g.Label)
		check(g.Desc)
		for _, e := range g.Entries {
			check(e.Label)
		}
		for _, it := range g.Pages() {
			check(it.Label)
			check(it.Desc)
		}
	}
	for _, ri := range roleInfos {
		check(ri.Label)
		check(ri.Desc)
	}
	for _, a := range areas {
		check(a.Label)
	}
}
