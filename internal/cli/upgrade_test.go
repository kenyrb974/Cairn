package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/mongostore"
	"github.com/kenyrb974/cairn/internal/web"
)

// Each published version made its testdata/<version>.backup, of a Cairn filled
// with the invented data of the demo: accounts, ledger, invoices, bank,
// measures, automations, customer portal, a sealed alert channel. Whoever has
// this version must be able to install the present one and find everything
// back. Never change these files: add one per published version instead.
func TestUpgradeFromV010(t *testing.T) {
	// The assistant of this demo was sealed with a key thrown away since.
	upgradeFrom(t, "v0.1.0", 1, nil)
}

// v0.2.0-beta.1 also has a customer whose second factor is sealed with the
// key of the portal.
func TestUpgradeFromV020Beta1(t *testing.T) {
	upgradeFrom(t, "v0.2.0-beta.1", 0, func(m *machine, st *mongostore.Store) {
		ctx := t.Context()
		alice, err := st.ClientByID(ctx, "alice")
		if err != nil || !alice.HasTOTP() {
			t.Fatalf("customer account: %v, second factor %t", err, err == nil && alice.HasTOTP())
		}
		box := &secret.Box{Path: m.path("portal.key")}
		if _, err := box.Open(alice.TOTPSecret, alice.TOTPContext()); err != nil {
			t.Errorf("second factor of a customer: %v", err)
		}
		rules, err := st.AutomationRules(ctx)
		if err != nil || len(rules) != 4 {
			t.Errorf("automations: %d, %v", len(rules), err)
		}
	})
}

// v0.2.0-beta.2 was itself updated from v0.2.0-beta.1, then given what it
// brought: the guard of a node, a link between two servers, a backup read whole.
func TestUpgradeFromV020Beta2(t *testing.T) {
	upgradeFrom(t, "v0.2.0-beta.2", 0, func(m *machine, st *mongostore.Store) {
		ctx := t.Context()
		if u, err := st.UserByName(ctx, "beta2"); err != nil || !store.CheckPassword(u.PasswordHash, "essai-beta2-2027") {
			t.Errorf("account made by this version: %v", err)
		}
		if n, err := st.NetNodes(ctx); err != nil || len(n) != 1 || n[0].Report.Containers != 3 {
			t.Errorf("guards: %+v, %v", n, err)
		}
		if l, err := st.NetLinks(ctx); err != nil || len(l) != 1 || l[0].Port != 3306 {
			t.Errorf("links: %+v, %v", l, err)
		}
		if c, err := st.BackupChecks(ctx); err != nil || len(c) != 1 || c[0].State != store.BackupSound || c[0].Files != 12 {
			t.Errorf("backups read: %+v, %v", c, err)
		}
	})
}

func upgradeFrom(t *testing.T, version string, problems int, more func(*machine, *mongostore.Store)) {
	m := newMachine(t, regexp.MustCompile(`\W`).ReplaceAllString(version, ""))
	raw, err := os.ReadFile("testdata/" + version + ".backup")
	if err != nil {
		t.Fatal(err)
	}
	m.write("old.cairnbak", string(raw))
	if err := m.restore(m.path("old.cairnbak")); err != nil {
		t.Fatalf("%v\n%s", err, m.out.String())
	}
	st := m.open(false)
	defer st.Close(context.Background())
	ctx := t.Context()

	entries, err := st.Entries(ctx, finance.EntryFilter{})
	if err != nil || len(entries) != 242 {
		t.Fatalf("ledger: %d lines, %v", len(entries), err)
	}
	if err := finance.Verify(entries); err != nil {
		t.Errorf("ledger: %v", err)
	}
	if err := st.PublishPortal(ctx); err != nil {
		t.Errorf("customer portal: %v", err)
	}
	manager := &settings.Manager{Store: st, Box: m.box(), File: &config.Config{}, Now: time.Now, Build: buildCollector}
	if err := manager.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	state := manager.State()
	if len(state.Problems) != problems || problems == 1 && !strings.Contains(state.Problems[0], "assistant") {
		t.Errorf("settings: %q", state.Problems)
	}
	if c := state.AlertConfig().Channels; len(c) != 1 || c[0].Name != "essai-maj" {
		t.Errorf("alert channels: %+v", c)
	}

	if more != nil {
		more(m, st)
	}

	s := &web.Server{Store: st, Settings: manager, Loc: time.UTC, Now: time.Now, AccountBox: m.box(), Logf: t.Logf,
		Automations: &automate.Engine{Store: st, Inventory: st.LatestInventory, Loc: time.UTC, Logf: t.Logf,
			Channels: func() []string { return nil }}}
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	page := func(req *http.Request) (int, string) {
		t.Helper()
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	login, _ := http.NewRequest(http.MethodPost, srv.URL+"/connexion", strings.NewReader(url.Values{"name": {"demo"}, "password": {"demo-cairn-2026"}}.Encode()))
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	login.Header.Set("Origin", srv.URL)
	code, home := page(login)
	links := regexp.MustCompile(`href="(/[^"#?]*)`)
	seen, queue := map[string]bool{}, []string{}
	add := func(body string) {
		for _, l := range links.FindAllStringSubmatch(body, -1) {
			if p := l[1]; !seen[p] && !strings.HasPrefix(p, "/static") && !strings.HasPrefix(p, "/langue") {
				seen[p] = true
				queue = append(queue, p)
			}
		}
	}
	// The pages share the inventory kept in memory: none may change it.
	inventory := func() string {
		inv, err := st.LatestInventory(ctx)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(inv)
		return string(raw)
	}
	before := inventory()
	add(home)
	if code != http.StatusOK || len(queue) < 20 {
		t.Fatalf("sign-in with the password of %s: %d, %d links", version, code, len(queue))
	}
	visited := 0
	for ; len(queue) > 0 && visited < 400; visited++ {
		p := queue[0]
		queue = queue[1:]
		req, _ := http.NewRequest(http.MethodGet, srv.URL+p, nil)
		code, body := page(req)
		// 409: an action whose system is not connected here.
		if code != http.StatusOK && code != http.StatusConflict {
			t.Errorf("%s: %d", p, code)
		}
		add(body)
	}
	if inventory() != before {
		t.Error("a page changed the inventory that all of them share")
	}
	if visited < 100 {
		t.Errorf("only %d pages", visited)
	}
}
