package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store"
)

func suggestFor(t *testing.T, b *browser, q string) suggestOut {
	t.Helper()
	res, body := b.get("/recherche/suggestions?q=" + url.QueryEscape(q))
	var out suggestOut
	if err := json.Unmarshal([]byte(body), &out); err != nil || res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("%q: %d %v %s", q, res.StatusCode, err, body)
	}
	return out
}

func TestSuggest(t *testing.T) {
	_, _, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	for q, want := range map[string][]string{
		"ali":                {"Client Alice Martin", "Service survie-alice", "Serveur survie-alice"},
		"ALICE@example.net":  {"Client Alice Martin"},
		"203.0.113.10":       {"Client Alice Martin", "Service survie-alice", "Serveur survie-alice", "Domaine play.example.net"},
		"203.0.113.10:25565": {"Serveur survie-alice"},
		"play.example":       {"Domaine play.example.net"},
	} {
		out := suggestFor(t, b, q)
		var got []string
		for _, i := range out.Items {
			got = append(got, i.Kind+" "+i.Label)
		}
		all := "\n" + strings.Join(got, "\n") + "\n"
		for _, w := range want {
			if !strings.Contains(all, "\n"+w+"\n") {
				t.Errorf("%q: missing %q in %q", q, w, got)
			}
		}
	}
	if out := suggestFor(t, b, "ali"); out.Items[0].Kind != "Client" {
		t.Errorf("customers come first: %+v", out.Items)
	}
	if out := suggestFor(t, b, "a"); len(out.Items) != 0 || out.Status != "" {
		t.Errorf("one character: %+v", out)
	}
	if out := suggestFor(t, b, "zzzz"); len(out.Items) != 0 || out.Status != "Aucun résultat." {
		t.Errorf("no match: %+v", out)
	}
}

// Nobody gets a suggestion that they cannot open.
func TestSuggestFollowsRoles(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.loginLimiter = newLimiter(1000, 1000)
	kinds := map[string]string{store.RoleAccountant: "Client Service", store.RoleStaff: "Client Service Serveur Domaine", store.RoleTech: "Serveur Domaine", store.RoleNetwork: "Domaine"}
	for _, role := range store.Roles {
		addUser(t, st, "s-"+role, role)
		b := &browser{t: t, h: h}
		b.login("s-"+role, testPassword)
		seen := map[string]bool{}
		for _, q := range []string{"alice", "203.0.113.10", "play.example.net", "example", "10.0.0"} {
			for _, i := range suggestFor(t, b, q).Items {
				seen[i.Kind] = true
				if res, _ := b.get(i.URL); res.StatusCode != http.StatusOK {
					t.Errorf("%s, %q: %s %s leads to %d", role, q, i.Kind, i.URL, res.StatusCode)
				}
			}
		}
		if want, ok := kinds[role]; ok {
			for k := range seen {
				if !strings.Contains(want, k) && !(k == "Machine virtuelle" && strings.Contains(want, "Serveur")) {
					t.Errorf("%s gets %q", role, k)
				}
			}
			for _, k := range strings.Fields(want) {
				if !seen[k] {
					t.Errorf("%s never gets %q", role, k)
				}
			}
		}
	}
	// A customer's name does not tell a network account which domain is theirs.
	b := &browser{t: t, h: h}
	b.login("s-"+store.RoleNetwork, testPassword)
	if out := suggestFor(t, b, "Alice Martin"); len(out.Items) != 0 {
		t.Errorf("network learns the customer behind a domain: %+v", out.Items)
	}
}

// The script only runs on the pages of a logged-in account.
func TestSuggestScriptScope(t *testing.T) {
	_, _, _, h := liveServer(t)
	b := &browser{t: t, h: h}
	res, body := b.get("/connexion")
	if strings.Contains(body, "<script") || strings.Contains(res.Header.Get("Content-Security-Policy"), "script-src") {
		t.Error("the login page may run scripts")
	}
	if res, _ := b.get("/recherche/suggestions?q=alice"); res.StatusCode == http.StatusOK {
		t.Error("suggestions without a login")
	}
	b.login("keny", testPassword)
	for _, path := range []string{"/", "/recherche"} {
		res, body := b.get(path)
		if strings.Count(body, "<script") != 1 || strings.Count(body, "data-suggest") != 1 || !strings.Contains(body, `autocomplete="off" data-suggest`) {
			t.Errorf("%s: want one script and one field", path)
		}
		if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'; connect-src 'self'") || strings.Contains(csp, "unsafe") {
			t.Errorf("%s: CSP = %q", path, csp)
		}
	}
}
