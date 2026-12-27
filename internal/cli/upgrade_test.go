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
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/web"
)

// The published v0.1.0 made testdata/v0.1.0.backup, of a Cairn filled with
// the invented data of the demo: accounts, ledger, invoices, bank, measures,
// automations, customer portal, a sealed alert channel. Whoever has this
// version must be able to install the present one and find everything back.
// Never change this file: add one per published version instead.
func TestUpgradeFromV010(t *testing.T) {
	m := newMachine(t, "v010")
	raw, err := os.ReadFile("testdata/v0.1.0.backup")
	if err != nil {
		t.Fatal(err)
	}
	m.write("v0.1.0.cairnbak", string(raw))
	if err := m.restore(m.path("v0.1.0.cairnbak")); err != nil {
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
	// The assistant of the demo was sealed with a key thrown away since.
	if len(state.Problems) != 1 || !strings.Contains(state.Problems[0], "assistant") {
		t.Errorf("settings: %q", state.Problems)
	}
	if c := state.AlertConfig().Channels; len(c) != 1 || c[0].Name != "essai-maj" {
		t.Errorf("alert channels: %+v", c)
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
		t.Fatalf("sign-in with the password of v0.1.0: %d, %d links", code, len(queue))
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
