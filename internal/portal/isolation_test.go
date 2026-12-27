package portal

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// openRoutes have a name in their address that belongs to no customer, or a
// secret that is meant to be given to someone else.
var openRoutes = map[string]bool{
	"GET /langue/{lang}": true, "GET /affichage/{mode}": true,
	"GET /nouveau-mot-de-passe/{key}": true, "POST /nouveau-mot-de-passe/{key}": true,
	"GET /invitation/{secret}": true, "POST /invitation/{secret}": true,
	"GET /cession/{secret}": true, "POST /cession/{secret}": true,
	"GET /connexion/externe/{provider}": true, "GET /connexion/externe/{provider}/retour": true,
	"POST /connexion/externe/{provider}/lien": true, "POST /connexion/externe/{provider}/deconnexion": true,
	"GET /compte/externe/{provider}": true, "POST /compte/externe/{provider}/retirer": true,
}

// ownedRoutes reads in the source every route whose address names something.
// A new one must be reached by the test below, or be listed above.
func ownedRoutes(t *testing.T) map[string]bool {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`mux\.Handle(?:Func)?\("((?:GET|POST) [^"]*)"`)
	routes := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range pattern.FindAllStringSubmatch(string(src), -1) {
			if strings.Contains(strings.ReplaceAll(m[1], "{$}", ""), "{") && !openRoutes[m[1]] {
				routes[m[1]] = false
			}
		}
	}
	if len(routes) < 20 {
		t.Fatalf("only %d routes found", len(routes))
	}
	return routes
}

// Everything is open and Alice has one of everything. Another customer, then
// one of her own collaborators, send every address and every form she has: they
// read nothing of hers and change nothing.
func TestIsolationSweep(t *testing.T) {
	b := newBench(t)
	b.srv.patience = 10 * time.Millisecond
	ctx := context.Background()
	hers := ref("clientxcms", "1").String()

	set, err := b.st.PortalSettings(ctx)
	b.must(err)
	set.Requests, set.Handovers, set.Restart, set.UsageAlerts, set.Incidents, set.BackupRequests = true, true, true, true, true, true
	set.BackupMake, set.BackupRestore, set.BackupDownload, set.Export = true, true, true, true
	set.App = true
	b.must(b.st.SavePortalSettings(ctx, set))
	inv := inventory(b.now())
	target := ref("pterodactyl", "10")
	kept := core.Backup{Ref: ref("pterodactyl-backups", "panel-alice"), Name: "panel-alice", CreatedAt: b.now().Add(-time.Minute), Status: core.BackupOK, Target: &target}
	inv.Backups = append(inv.Backups, kept, core.Backup{Ref: ref("s3", "away"), Name: "save-alice.tar.gz", CreatedAt: b.now().Add(-time.Hour), Status: core.BackupOK, Target: &target})
	b.must(b.st.SaveInventory(ctx, inv))
	cpu := 41.0
	b.must(b.st.SaveClientUsage(ctx, tenant.Usage{Customer: hers, Service: serviceID("100"), At: b.now(), CPU: &cpu, ExpiresAt: b.now().Add(tenant.UsageTTL),
		Curves: []tenant.UsageCurve{{Period: "24h", Start: b.now(), Points: []metrics.Point{{At: b.now(), CPU: &metrics.Value{Avg: cpu, Max: cpu}}}}}}))
	view := protocol.View{Blocks: []protocol.Block{{Type: "form", Form: &protocol.Form{Name: "order", Button: "secret-alice", Fields: []protocol.Field{{Name: "size", Label: "Taille", Type: "number"}}}}}}
	b.must(b.st.SavePortalPage(ctx, tenant.Page{Extension: "org.exemple.stats", Customer: hers, Label: "Page alice", Shared: true, Forms: true, Views: map[string]protocol.View{"fr": view, "en": view}, At: b.now(),
		More: []tenant.SubPage{{Path: "orders", Label: "Commandes alice", Views: map[string]protocol.View{"fr": view, "en": view}}}}))

	// Carol works for Alice, and was given the other service only.
	sections := append([]string{tenant.SecPages}, tenant.Sections...)
	// The pages of the extension too, which mean nothing without all the services.
	given := append([]string{tenant.SeePage("org.exemple.stats"), tenant.SendPage("org.exemple.stats")}, sections...)
	b.tell("alone", "secret-alice", func(n *tenant.Notice) { n.Extension = "org.exemple.stats" })
	b.must(b.st.CreateClient(ctx, tenant.Account{ID: "carol", Email: "carol@example.net", Name: "carol", PasswordHash: passwordHash(t)}))
	b.must(b.st.CreateClientAccess(ctx, tenant.Access{ID: "access-carol", Account: "carol", Customer: hers, Parent: "access-alice",
		Rights: tenant.Rights{Sections: given, Services: []string{ref("clientxcms", "101").String()}}, CreatedAt: b.now()}))

	alice := b.as("alice")
	send := func(path string, f url.Values) string {
		t.Helper()
		code, body, _ := alice.post(path, f)
		if code != 200 {
			t.Fatalf("Alice at %s: %d %s", path, code, body)
		}
		return body
	}
	send("/collaborateurs", url.Values{"email": {"dan@example.net"}, "scope": {"all"}, "section": {"services"}, "days": {"0"}})
	raw, _ := b.token(alice, sections...)
	send("/demandes", url.Values{"address": {"https://panel.example.net/server/1a2b3c4d"}, "key": {"k3y"}, "service": {serviceID("100")}, "agree": {"1"}})
	send("/cessions", url.Values{"service": {serviceID("100")}, "agree": {"1"}})
	send("/services/"+serviceID("100")+"/redemarrer", url.Values{"confirmation": {"oui"}})

	// Every address in the pages of Alice, links and forms.
	address := regexp.MustCompile(`(href|action)="(/[^"#?]+)`)
	owned := map[string]bool{} // "METHOD /path"
	seen, queue := map[string]bool{}, []string{"/"}
	look := func() string {
		var all strings.Builder
		for _, p := range []string{"/", "/services", "/sauvegardes", "/statistiques", "/protections", "/collaborateurs", "/demandes", "/cessions", "/compte", "/services/" + serviceID("100")} {
			_, body, _ := alice.get(p)
			body = regexp.MustCompile(`(csrf|challenge)" value="[^"]*"`).ReplaceAllString(body, "")
			all.WriteString(body)
		}
		return all.String()
	}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		_, body, _ := alice.get(p)
		for _, m := range address.FindAllStringSubmatch(body, -1) {
			if m[1] == "action" {
				owned["POST "+m[2]] = true
			} else if !seen[m[2]] && !strings.HasPrefix(m[2], "/static") && !strings.HasPrefix(m[2], "/langue") && !strings.HasPrefix(m[2], "/affichage") && !strings.HasPrefix(m[2], "/compte/externe") {
				seen[m[2]] = true
				owned["GET "+m[2]] = true
				queue = append(queue, m[2])
			}
		}
	}
	backup := tenant.BackupID(kept.Ref)
	list, err := b.st.ActionsOf(ctx, hers)
	if err != nil || len(list) != 1 {
		t.Fatalf("actions: %v, %v", list, err)
	}
	service := "/api/v1/services/" + serviceID("100")
	for _, a := range []string{"GET " + service, "GET " + service + "/usage", "POST " + service + "/restart", "POST " + service + "/backups",
		"POST " + service + "/backups/" + backup + "/restore", "POST " + service + "/backups/" + backup + "/download", "POST " + service + "/backups/" + backup + "/protect", "POST " + service + "/backups/" + backup + "/unprotect",
		"GET /api/v1/actions/" + list[0].ID, "GET /api/v1/pages/org.exemple.stats", "POST /api/v1/pages/org.exemple.stats/forms/order"} {
		owned[a] = true
	}
	for _, p := range []string{"/restaurer", "/telecharger", "/proteger", "/deproteger"} {
		owned["POST /sauvegardes/"+serviceID("100")+"/"+backup+p] = true
	}
	for _, a := range []string{"GET ", "POST "} {
		owned[a+"/sauvegardes/"+serviceID("100")+"/export"] = true
	}
	owned["POST /sauvegardes/"+serviceID("100")+"/export/telecharger"] = true
	owned["POST /cessions/"+handoverOf(t, b)+"/confirmer"] = true
	owned["POST /services/"+serviceID("100")+"/redemarrer"] = true

	// Which routes they stand for.
	routes := ownedRoutes(t)
	mux := http.NewServeMux()
	for p := range routes {
		mux.HandleFunc(p, func(http.ResponseWriter, *http.Request) {})
	}
	named := map[string]bool{}
	for a := range owned {
		method, path, _ := strings.Cut(a, " ")
		r, err := http.NewRequest(method, path, nil)
		b.must(err)
		if _, p := mux.Handler(r); p != "" {
			routes[p], named[a] = true, true
		}
	}
	for p, ok := range routes {
		if !ok {
			t.Errorf("%s: no address of Alice for it, so not tried; add one here, or to openRoutes with the reason", p)
		}
	}
	if code, _ := b.api(raw, "/services"); code != 200 {
		t.Fatalf("token of Alice: %d", code)
	}

	form := url.Values{"service": {serviceID("100")}, "access": {"access-alice"}, "confirmation": {"oui"}, "agree": {"1"}, "email": {"x@example.net"}, "scope": {"all"},
		"section": {"services"}, "backup": {backup}, "formulaire": {"order"}, "champ.size": {"3"}, "address": {"https://panel.example.net/server/1a2b3c4d"}, "key": {"k"}, "days": {"0"}}
	before := look()
	for who, secrets := range map[string][]string{
		"bob":   {"alice", "Alice", "carol", "41 %"},
		"carol": {"mc-alice", "srv-alice", "save-alice", "panel-alice", "secret-alice", "41 %"},
	} {
		v := b.as(who)
		var token string
		if who == "bob" {
			token, _ = b.token(v, sections...)
		} else {
			token, _ = b.token(v, tenant.SecServices, tenant.SecBackups, tenant.SecStatistics)
		}
		tried := 0
		for a := range owned {
			method, path, _ := strings.Cut(a, " ")
			if who == "carol" && strings.Contains(path, serviceID("101")) || path == "/deconnexion" {
				continue // hers too; or the end of her session
			}
			var code int
			var body string
			switch {
			case strings.HasPrefix(path, "/api/"):
				var f url.Values
				if method == "POST" {
					f = form
				}
				code, body, _ = v.b.visitor().do(method, path, f, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) })
			case method == "GET":
				code, body, _ = v.get(path)
			case !named[a]: // on what is theirs: only the reading is checked below
				if strings.HasPrefix(path, "/compte") {
					continue
				}
				code, body, _ = v.post(path, form)
			default:
				code, body, _ = v.post(path, form)
			}
			tried++
			body = regexp.MustCompile(`next=[^"]*`).ReplaceAllString(body, "") // the address they sent themselves
			lacks(t, who+" "+a, body, secrets...)
			if named[a] && code != http.StatusNotFound && code != http.StatusForbidden {
				t.Errorf("%s %s: %d", who, a, code)
			}
		}
		if tried < 30 {
			t.Errorf("%s: only %d addresses", who, tried)
		}
	}
	if now, _ := b.st.ActionsOf(ctx, hers); len(now) != 1 {
		t.Errorf("%d actions for Alice", len(now))
	}
	if after := look(); after != before {
		t.Error("what Alice sees has changed")
	}
	if code, _ := b.api(raw, "/services"); code != 200 {
		t.Errorf("token of Alice, after: %d", code)
	}
}

func handoverOf(t *testing.T, b *bench) string {
	t.Helper()
	list, err := b.st.Handovers(context.Background(), 1)
	if err != nil || len(list) != 1 {
		t.Fatalf("%v, %v", list, err)
	}
	return list[0].ID
}
