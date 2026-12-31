package settings

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/adapters/clientxcms"
	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/gear"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/tasks"
)

const token = "tok-super-secret-123"

var ctx = context.Background()

// newManager: cairn.json holds one source and one folder, tasks.json a
// real suspension.
func newManager(t *testing.T) (*Manager, *memory.Store) {
	t.Helper()
	st := memory.New()
	m := &Manager{Store: st, Box: &secret.Box{Path: filepath.Join(t.TempDir(), "cairn.key")},
		File: &config.Config{Sources: []config.Source{
			{Name: "main", Type: "clientxcms", URL: "https://file.example.com", TokenEnv: "X", Token: "file-token-abc"},
			{Name: "disk", Type: "dir", Path: "/var/backups"},
		}},
		Build: func(s config.Source) (core.Collector, error) { return clientxcms.New(s.Name, s.URL, s.Token), nil }}
	if err := m.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	return m, st
}

func save(t *testing.T, m *Manager, in config.Source, isNew bool, version int) {
	t.Helper()
	src, err := m.PrepareSource(ctx, in, isNew)
	if err == nil {
		err = m.SaveSource(ctx, src, version, "keny")
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestConsoleWinsOverTheFile(t *testing.T) {
	m, st := newManager(t)
	save(t, m, config.Source{Name: "main", URL: "https://console.example.com", Token: token}, false, 0)
	got, _ := m.State().Source("main")
	if got.Origin != Console || !got.InFile || got.URL != "https://console.example.com" || got.Token != token {
		t.Fatalf("console does not win: %+v", got)
	}
	list, _ := st.Settings(ctx)
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), token) || !strings.Contains(string(raw), "console.example.com") {
		t.Fatalf("stored: %s", raw)
	}
	// Someone else saved in between.
	src, err := m.PrepareSource(ctx, config.Source{Name: "main", URL: "https://console.example.com"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SaveSource(ctx, src, 0, "other"); !errors.Is(err, store.ErrSettingChanged) {
		t.Fatalf("lost update accepted: %v", err)
	}
	if err := m.Remove(ctx, SourceKey("main")); err != nil {
		t.Fatal(err)
	}
	if got, _ = m.State().Source("main"); got.Origin != File || got.Token != "file-token-abc" {
		t.Fatalf("the file does not apply again: %+v", got)
	}
}

func TestSecretStaysAtItsAddress(t *testing.T) {
	m, _ := newManager(t)
	save(t, m, config.Source{Name: "pay", Type: "clientxcms", URL: "https://a.example.com", Token: token}, true, 0)
	for url, want := range map[string]error{
		"https://a.example.com/sub":     nil,
		"https://A.example.com:443":     nil,
		"https://b.example.com":         ErrSecretAgain,
		"https://a.example.com:8443":    ErrSecretAgain,
		"http://a.example.com":          ErrHTTPS,
		"https://u:p@a.example.com":     ErrAddress,
		"https://a.example.com?x=1":     ErrAddress,
		"file:///etc/passwd":            ErrAddress,
		"http://127.0.0.1:1/":           ErrSecretAgain,
		"http://127.0.0.1.example.com/": ErrHTTPS,
	} {
		src, err := m.PrepareSource(ctx, config.Source{Name: "pay", URL: url}, false)
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", url, err, want)
		}
		if want == nil && src.Token != token {
			t.Errorf("%s: stored secret not kept", url)
		}
	}
}

func TestRefusedSources(t *testing.T) {
	m, _ := newManager(t)
	for name, c := range map[string]struct {
		in   config.Source
		new  bool
		want error
	}{
		"folder":        {config.Source{Name: "x", Type: "dir", Path: "/etc"}, true, ErrDir},
		"folder edit":   {config.Source{Name: "disk", Path: "/etc"}, false, ErrDir},
		"taken":         {config.Source{Name: "main", Type: "whmcs"}, true, ErrExists},
		"name":          {config.Source{Name: "a:b", Type: "whmcs"}, true, ErrName},
		"no token":      {config.Source{Name: "x", Type: "pelican", URL: "https://x.example.com"}, true, ErrSecret},
		"header":        {config.Source{Name: "x", Type: "pelican", URL: "https://x.example.com", Token: "a\r\nb"}, true, ErrSecretChars},
		"ca path":       {config.Source{Name: "x", Type: "pelican", URL: "https://x.example.com", Token: "a", CAPEM: "/etc/passwd"}, true, ErrCA},
		"gdrive path":   {config.Source{Name: "x", Type: "gdrive", Folder: "f", Token: "/etc/passwd"}, true, ErrGoogleKey},
		"pve token":     {config.Source{Name: "x", Type: "proxmox", URL: "https://x.example.com", Token: "abc"}, true, ErrPVEToken},
		"link":          {config.Source{Name: "x", Type: "pbs", URL: "https://x.example.com", Token: "a@b!c:d", Link: "nope"}, true, ErrLink},
		"ovh, two keys": {config.Source{Name: "x", Type: "ovh", URL: "https://x.example.com", Token: "a", Identifier: "b"}, true, ErrSecret},
		"unknown to me": {config.Source{Name: "ghost", URL: "https://x.example.com"}, false, ErrUnknown},
	} {
		if _, err := m.PrepareSource(ctx, c.in, c.new); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// ca_file of a form is ignored: only cairn.json names files.
	src, err := m.PrepareSource(ctx, config.Source{Name: "x", Type: "pelican", URL: "https://x.example.com", Token: "a", CAFile: "/etc/passwd"}, true)
	if err != nil || src.CAFile != "" {
		t.Errorf("ca_file kept: %q %v", src.CAFile, err)
	}
}

func TestImportKeepsTheClientKey(t *testing.T) {
	m, _ := newManager(t)
	m.File.Sources = append(m.File.Sources, config.Source{Name: "eu", Type: "pelican", URL: "https://p.example.com", TokenEnv: "A", Token: "papp_x", ClientTokenEnv: "C", ClientToken: "pacc_x"})
	if err := m.Import(ctx, SourceKey("eu"), "keny"); !errors.Is(err, ErrUnknown) { // not loaded yet
		t.Fatal(err)
	}
	if err := m.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.Import(ctx, SourceKey("eu"), "keny"); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.State().Source("eu"); s.Origin != Console || s.ClientToken != "pacc_x" || s.Err != nil {
		t.Fatalf("client key lost: %s %v", s.Origin, s.Err)
	}
}

func TestPause(t *testing.T) {
	m, _ := newManager(t)
	for _, paused := range []bool{true, true, false} {
		if err := m.PauseSource(ctx, "main", paused, "keny"); err != nil {
			t.Fatal(err)
		}
		if s, _ := m.State().Source("main"); s.Paused != paused || s.Origin != File {
			t.Fatalf("paused = %v, %s", s.Paused, s.Origin)
		}
	}
}

func TestImport(t *testing.T) {
	m, st := newManager(t)
	dir := t.TempDir()
	m.FinancePath = filepath.Join(dir, "finance.json")
	os.WriteFile(m.FinancePath, []byte(`{"regime":"micro","activity":"bic_services","creation_date":"2025-03-01"}`), 0o600)
	var err error
	if m.FileTasks, err = tasks.ParseConfig([]byte(`{"overdue":{"schedule":"daily 09:00","mode":"apply","grace_days":3}}`), "tasks.json"); err != nil {
		t.Fatal(err)
	}
	m.File.Alerts = &alert.Config{Repeat: "1h", Channels: []alert.Channel{{Name: "chat", Type: "discord", URLEnv: "D"}}}
	if err := m.File.Alerts.Resolve(func(string) string { return "https://discord.example.com/hook-secret" }); err != nil {
		t.Fatal(err)
	}
	if err := m.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	keys := m.Importable()
	if want := []string{"source:main", "channel:chat", KeyAlerts, KeyTasks, KeyFinance}; !slices.Equal(keys, want) {
		t.Fatalf("importable = %v", keys)
	}
	for _, k := range keys {
		if err := m.Import(ctx, k, "keny"); err != nil {
			t.Fatalf("%s: %v", k, err)
		}
	}
	if left := m.Importable(); len(left) != 0 {
		t.Fatalf("left = %v", left)
	}
	s := m.State()
	src, _ := s.Source("main")
	ch, _ := s.Channel("chat")
	if src.Token != "file-token-abc" || ch.Secret() != "https://discord.example.com/hook-secret" || s.RepeatEvery != time.Hour || s.Tasks.Overdue.Mode != tasks.ModeApply || s.Tasks.Overdue.GraceDays != 3 {
		t.Fatalf("not the same settings: %+v %+v", src, s.Tasks.Overdue)
	}
	if f, err := m.Finance(); err != nil || f.Activity != "bic_services" || m.FinanceOrigin() != Console {
		t.Fatalf("finance: %v", err)
	}
	list, _ := st.Settings(ctx)
	raw, _ := json.Marshal(list)
	if strings.Contains(string(raw), "hook-secret") || strings.Contains(string(raw), "file-token-abc") {
		t.Fatal("a secret is stored in clear")
	}
	if err := m.Import(ctx, SourceKey("disk"), "keny"); err == nil {
		t.Error("folder imported")
	}
}

func TestLostKey(t *testing.T) {
	m, _ := newManager(t)
	save(t, m, config.Source{Name: "pay", Type: "clientxcms", URL: "https://a.example.com", Token: token}, true, 0)
	m.Box = &secret.Box{Path: filepath.Join(t.TempDir(), "other.key")}
	if err := m.Reload(ctx); err != nil {
		t.Fatal("one unreadable secret stops everything:", err)
	}
	if s, _ := m.State().Source("pay"); !errors.Is(s.Err, ErrUnreadable) {
		t.Fatalf("err = %v", s.Err)
	}
	if s, _ := m.State().Source("main"); s.Err != nil || s.Token == "" {
		t.Fatal("the other source is lost")
	}
}

// Refused and unanswered connections must look the same, and nothing the
// address answers may be shown.
func TestTestSaysLittle(t *testing.T) {
	m, _ := newManager(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal-banner "+r.Header.Get("Authorization"), 401)
	}))
	defer srv.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for url, want := range map[string]error{srv.URL: errDenied, closed.URL: errNoAnswer, "https://169.254.169.254": errForbidden} {
		_, _, shown, _ := m.ReadSource(ctx, config.Source{Name: "x", Type: "clientxcms", URL: url, Token: token})
		if !errors.Is(shown, want) {
			t.Errorf("%s: %v", url, shown)
		}
	}
}

func TestDefaults(t *testing.T) {
	m, _ := newManager(t)
	m.Refresh = 15 * time.Minute
	if err := m.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	st := m.State()
	if st.TasksOrigin != Default || !st.Tasks.SavesInventory() || st.Tasks.Expiry == nil || st.Tasks.Expiry.DomainDays != 30 || st.Tasks.Overdue != nil {
		t.Fatalf("defaults: %+v", st.Tasks)
	}
}

// cairn.json accepts capitals in names: such a source or channel is edited
// under its own name, and none can be added that differs only by capitals.
func TestNamesWithCapitals(t *testing.T) {
	m, _ := newManager(t)
	m.File.Sources = append(m.File.Sources, config.Source{Name: "Ptero-1", Type: "pterodactyl", URL: "https://panel.example.com", TokenEnv: "P", Token: "file-token-ptero"})
	m.File.Alerts = &alert.Config{Channels: []alert.Channel{{Type: "webhook", Name: "Equipe-Tech", Events: []alert.Kind{alert.KindDrift}, URLEnv: "W"}}}
	if err := m.File.Alerts.Resolve(func(string) string { return "https://hooks.example.com/abc" }); err != nil {
		t.Fatal(err)
	}
	if err := m.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	save(t, m, config.Source{Name: "Ptero-1", URL: "https://panel.example.com"}, false, 0)
	if got, ok := m.State().Source("Ptero-1"); !ok || got.Origin != Console || got.Token != "file-token-ptero" {
		t.Errorf("source: %+v", got)
	}
	ch, err := m.PrepareChannel(alert.Channel{Name: "Equipe-Tech", Events: []alert.Kind{alert.KindAction}}, "", false)
	if err == nil {
		err = m.SaveChannel(ctx, ch, 0, "keny")
	}
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m.State().Channel("Equipe-Tech"); !ok || got.Origin != Console || got.Secret() != "https://hooks.example.com/abc" || got.Events[0] != alert.KindAction {
		t.Errorf("channel: %+v", got)
	}
	if n := len(m.State().Sources) + len(m.State().Channels); n != 4 {
		t.Errorf("%d settings: one was doubled", n)
	}
	if _, err := m.PrepareSource(ctx, config.Source{Name: "ptero-1", Type: "pterodactyl", URL: "https://b.example.com", Token: "x"}, true); !errors.Is(err, ErrExists) {
		t.Errorf("same source name: %v", err)
	}
	if _, err := m.PrepareChannel(alert.Channel{Name: "equipe-tech", Type: "webhook"}, "https://hooks.example.com/b", true); !errors.Is(err, ErrExists) {
		t.Errorf("same channel name: %v", err)
	}

	// Entries typed by hand point to such a source by its exact name.
	server := "pterodactyl:Ptero-1:7"
	if err := m.SaveLink(ctx, "clientxcms:ClientXCMS-test:3", server, "keny"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SaveService(ctx, "", ManualService{Name: "Site", Status: core.StatusActive, Customer: "clientxcms:ClientXCMS-test:1", Host: server}, 0, "keny"); err != nil {
		t.Fatal(err)
	}
	st := m.State()
	if v := st.Services[0].V; st.Links["clientxcms:ClientXCMS-test:3"] != server || v.Customer != "clientxcms:ClientXCMS-test:1" || v.Host != server {
		t.Errorf("names changed: %+v %+v", st.Links, v)
	}
}

func TestJobLimits(t *testing.T) {
	m, st := newManager(t)
	if l := m.State().JobLimits; l != DefaultJobLimits {
		t.Errorf("default: %+v", l)
	}
	for _, n := range []int{-1, 0, MaxCopies + 1} {
		if err := m.SaveJobLimits(ctx, JobLimits{Copies: n}, 0, "keny"); !errors.Is(err, ErrJobLimits) {
			t.Errorf("%d: %v", n, err)
		}
	}
	if err := m.SaveJobLimits(ctx, JobLimits{Copies: 4}, 0, "keny"); err != nil || m.State().JobLimits.Copies != 4 {
		t.Errorf("%v, %+v", err, m.State().JobLimits)
	}
	if err := m.SaveJobLimits(ctx, JobLimits{Copies: 1}, 0, "bob"); !errors.Is(err, store.ErrSettingChanged) {
		t.Errorf("an old page overwrote it: %v", err)
	}
	// Damaged in the database: the default, never zero.
	v := m.State().JobLimitsMeta
	v.Value = `{"copies":0}`
	if err := st.SaveSetting(ctx, v); err != nil {
		t.Fatal(err)
	}
	if err := m.Reload(ctx); err != nil || m.State().JobLimits != DefaultJobLimits {
		t.Errorf("%v, %+v", err, m.State().JobLimits)
	}
}

// TestCatchUp: a second Cairn, or a command, writes in the same database.
func TestCatchUp(t *testing.T) {
	m, st := newManager(t)
	if err := m.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	applied := 0
	m.OnChange = func(context.Context, *State) error { applied++; return nil }
	if changed, err := m.CatchUp(t.Context()); changed || err != nil || applied != 0 {
		t.Errorf("nothing changed: %v %v", changed, err)
	}
	other := &Manager{Store: st, Box: m.Box, File: m.File, FinancePath: m.FinancePath, Build: m.Build}
	if err := other.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := other.SaveRepeat(t.Context(), "12h", 0, "marie"); err != nil {
		t.Fatal(err)
	}
	if changed, err := m.CatchUp(t.Context()); !changed || err != nil || applied != 1 || m.State().RepeatEvery != 12*time.Hour {
		t.Errorf("a change made elsewhere: %v %v, applied %d times", changed, err, applied)
	}
	if changed, _ := m.CatchUp(t.Context()); changed {
		t.Error("applied twice")
	}
}

// OVHcloud signs in with three keys: all are sealed, and an empty field keeps
// the saved one, except towards another address.
func TestThreeKeys(t *testing.T) {
	m, _ := newManager(t)
	in := config.Source{Name: "dom", Type: "ovh", URL: "https://api.example.com/1.0", Identifier: "app", Token: token, ClientToken: "consumer-key"}
	save(t, m, in, true, 0)
	src, err := m.PrepareSource(ctx, config.Source{Name: "dom", URL: in.URL, Token: token + "2"}, false)
	if err != nil || src.Identifier != "app" || src.ClientToken != "consumer-key" || src.Token != token+"2" {
		t.Errorf("%+v, %v", src, err)
	}
	if src, err = m.PrepareSource(ctx, config.Source{Name: "dom", URL: "https://other.example.com", Token: token, Identifier: "app"}, false); err == nil {
		t.Errorf("the consumer key goes to another address: %+v", src)
	}
}

// The password of a list of devices only goes to those it was typed for.
func TestDeviceSecrets(t *testing.T) {
	m, _ := newManager(t)
	in := config.Source{Name: "rack", Type: "redfish", Hosts: []string{"192.0.2.5 pve1", "192.0.2.6"}, Identifier: "cairn", Token: token}
	save(t, m, in, true, 0)
	pin := " sha256:" + strings.Repeat("ab", 32)
	for hosts, want := range map[string]error{
		"192.0.2.6":                  nil,
		"192.0.2.5 pve2\n192.0.2.6":  nil,
		"192.0.2.5\n192.0.2.7":       ErrSecretAgain,
		"192.0.2.5:8443":             ErrSecretAgain,
		"192.0.2.5 pve1" + pin:       ErrSecretAgain,
		"":                           ErrDevices,
		"https://192.0.2.5/redfish/": ErrDevices,
	} {
		src, err := m.PrepareSource(ctx, config.Source{Name: "rack", Hosts: strings.Split(hosts, "\n")}, false)
		if !errors.Is(err, want) || want == nil && (src.Token != token || src.Identifier != "cairn" || src.URL != "") {
			t.Errorf("%q: %+v %v, want %v", hosts, src, err, want)
		}
	}
	for name, c := range map[string]struct {
		in   config.Source
		want error
	}{
		"v2c":            {config.Source{Token: "public"}, nil},
		"v3":             {config.Source{Identifier: "cairn", Token: "longenough", ClientToken: "alsolongenough"}, nil},
		"v3, one":        {config.Source{Identifier: "cairn", Token: "longenough"}, nil},
		"v3, too short":  {config.Source{Identifier: "cairn", Token: "short"}, ErrSNMPShort},
		"no community":   {config.Source{}, ErrSecret},
		"ipmi, no user":  {config.Source{Type: "ipmi", Token: "secret"}, ErrSecret},
		"ipmi, stripped": {config.Source{Type: "ipmi", Identifier: "u", Token: "secret", ClientToken: "useless"}, nil},
	} {
		c.in.Name, c.in.Hosts = "dev", []string{"192.0.2.9"}
		if c.in.Type == "" {
			c.in.Type = "snmp"
		}
		src, err := m.PrepareSource(ctx, c.in, true)
		if !errors.Is(err, c.want) || c.in.Type == "ipmi" && src.ClientToken != "" {
			t.Errorf("%s: %+v %v", name, src, err)
		}
	}
	if err := Explain(&gear.CertError{Print: "ab"}); !strings.Contains(err.Error(), "Certificat inconnu") || !strings.HasSuffix(err.Error(), "sha256:ab") {
		t.Error(err)
	}
}

// The table of the connectors says how far each one was tried: a new one
// must not be left out.
func TestConnectorsAreDocumented(t *testing.T) {
	raw, err := os.ReadFile("../../docs/CONNECTEURS.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range SourceTypes {
		if !strings.Contains(string(raw), "`"+typ+"`") {
			t.Errorf("docs/CONNECTEURS.md does not name %s", typ)
		}
	}
}
