package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/adapters/clientxcms"
	"github.com/kenyrb974/cairn/adapters/pterodactyl"
	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/tasks"
)

// withConsoleSettings gives a demo server its configuration pages. The
// scheduler does not loop: tests start its tasks.
func withConsoleSettings(t testing.TB, s *Server, st *memory.Store) {
	t.Helper()
	s.Scheduler = &tasks.Scheduler{Store: st, Runs: st, Now: s.Now}
	s.Settings = &settings.Manager{Store: st, Box: &secret.Box{Path: filepath.Join(t.TempDir(), "cairn.key")}, Now: s.Now,
		File: &config.Config{Sources: []config.Source{
			{Name: "main", Type: "clientxcms", URL: "https://clients.example.net", Token: "file-token"},
			{Name: "eu", Type: "pterodactyl", URL: "https://panel.example.net", Token: "file-token"},
			{Name: "disk", Type: "dir", Path: "/var/backups"},
		}},
		FinancePath: s.SettingsPath, Refresh: 15 * time.Minute,
		Build: func(c config.Source) (core.Collector, error) { return clientxcms.New(c.Name, c.URL, c.Token), nil },
		OnChange: func(_ context.Context, state *settings.State) error {
			var list []tasks.Task
			for _, n := range state.Tasks.EnabledTasks() {
				list = append(list, tasks.Task{Name: n, Schedule: mustSchedule(t, "daily 09:00"), Run: func(context.Context) (string, error) { return "3 services, 2 serveurs, 0 source(s) en erreur", nil }})
			}
			s.Scheduler.Set(list)
			return nil
		}}
	if err := s.Settings.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func mustSchedule(t testing.TB, spec string) tasks.Schedule {
	sc, err := tasks.ParseSchedule(spec, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

const consoleToken = "cx-very-secret-token"

// fakeXCMS answers like ClientXCMS, to the right token only.
func fakeXCMS(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+consoleToken {
			http.Error(w, "private banner", 401)
			return
		}
		io.WriteString(w, `{"data":[],"meta":{"current_page":1,"last_page":1}}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func settingsBrowser(t *testing.T) (*Server, *memory.Store, *browser) {
	s, st, _, h := liveServer(t)
	withConsoleSettings(t, s, st)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	return s, st, b
}

func auditText(t *testing.T, st *memory.Store) string {
	ev, err := st.ListAudit(context.Background(), store.AuditFilter{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(ev)
	return string(raw)
}

func TestConnectASystem(t *testing.T) {
	s, st, b := settingsBrowser(t)
	var logs strings.Builder
	s.Logf = func(f string, a ...any) { logs.WriteString(f); json.NewEncoder(&logs).Encode(a) }
	addr := fakeXCMS(t)
	page := "/systeme/reglages/systemes/nouveau?type=clientxcms"
	form := func(token string, extra ...string) url.Values {
		v := url.Values{"type": {"clientxcms"}, "name": {"boutique"}, "url": {addr}, "token": {token}, "version": {"0"}}
		for i := 0; i+1 < len(extra); i += 2 {
			v.Set(extra[i], extra[i+1])
		}
		return v
	}
	res, body := b.post(page, "/systeme/reglages/systemes/nouveau", form("wrong-token-xyz"))
	if res.StatusCode != 422 || !strings.Contains(body, "refuse la connexion") || !strings.Contains(body, `name="force"`) {
		t.Fatalf("bad token: %d", res.StatusCode)
	}
	if strings.Contains(body, "private banner") || strings.Contains(body, "wrong-token-xyz") {
		t.Error("the page shows the answer or the token")
	}
	if _, ok := s.Settings.State().Source("boutique"); ok {
		t.Fatal("saved although the test failed")
	}
	if res, body = b.post(page, "/systeme/reglages/systemes/nouveau", form(consoleToken)); res.StatusCode != 303 {
		t.Fatalf("save: %d %s", res.StatusCode, body)
	}
	src, ok := s.Settings.State().Source("boutique")
	if !ok || src.Token != consoleToken {
		t.Fatal("not saved")
	}
	edit := "/systeme/reglages/systemes/boutique"
	for _, p := range []string{"/systeme/reglages", "/systeme/reglages/systemes", edit, "/systeme/journal"} {
		if res, body := b.get(p); res.StatusCode != 200 || strings.Contains(body, consoleToken) {
			t.Errorf("%s: %d, or shows the secret", p, res.StatusCode)
		}
	}
	version := strconv.Itoa(src.Meta.Version)
	// Same address, empty secret: kept. Other address: asked again.
	if res, _ = b.post(edit, edit, form("", "version", version)); res.StatusCode != 303 {
		t.Errorf("keep the secret: %d", res.StatusCode)
	}
	if res, body = b.post(edit, edit, form("", "version", version)); res.StatusCode != 422 || !strings.Contains(body, "entre-temps") {
		t.Errorf("stale form: %d", res.StatusCode)
	}
	if res, body = b.post(edit, edit, form("", "url", "https://evil.example.com")); res.StatusCode != 422 || !strings.Contains(body, "retape le jeton") {
		t.Errorf("secret sent elsewhere: %d", res.StatusCode)
	}
	log := auditText(t, st)
	for _, secret := range []string{consoleToken, "wrong-token-xyz"} {
		if strings.Contains(log+logs.String(), secret) {
			t.Error("a secret is in the audit log or the server log")
		}
	}
	for _, act := range []string{"settings.test", "settings.source"} {
		if !strings.Contains(log, act) {
			t.Errorf("%s not audited", act)
		}
	}
	if res, _ = b.post(edit, edit+"/retirer", url.Values{}); res.StatusCode != 303 {
		t.Errorf("remove: %d", res.StatusCode)
	}
	if _, ok := s.Settings.State().Source("boutique"); ok {
		t.Error("still there")
	}
	// A folder of the machine cannot be opened nor created here.
	if res, _ := b.get("/systeme/reglages/systemes/disk"); res.StatusCode != 404 {
		t.Errorf("folder form: %d", res.StatusCode)
	}
	if res, _ := b.get("/systeme/reglages/systemes/nouveau?type=dir"); res.StatusCode != 404 {
		t.Errorf("new folder: %d", res.StatusCode)
	}
}

func TestClientKeyFromTheConsole(t *testing.T) {
	const app, client = "ptla_console_app", "ptlc_console_client"
	s, st, b := settingsBrowser(t)
	s.Settings.Build = func(c config.Source) (core.Collector, error) {
		a, err := pterodactyl.New(c.Name, c.Type, c.URL, c.Token, c.CA())
		if err == nil && c.ClientToken != "" {
			err = a.AllowPower(c.ClientToken, c.CA())
		}
		return a, err
	}
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/client") && (key == client || key == "ptlc_customer"):
			io.WriteString(w, `{"attributes":{"admin":`+strconv.FormatBool(key == client)+`}}`)
		case strings.HasPrefix(r.URL.Path, "/api/application") && key == app:
			io.WriteString(w, `{"data":[],"meta":{"pagination":{"current_page":1,"total_pages":1}}}`)
		default:
			http.Error(w, "no", 403)
		}
	}))
	defer panel.Close()
	stored := func() settings.Source {
		x, _ := s.Settings.State().Source("panel")
		return x
	}
	edit := "/systeme/reglages/systemes/panel"
	send := func(token, key string, extra ...string) (int, string) {
		t.Helper()
		v := url.Values{"type": {"pterodactyl"}, "name": {"panel"}, "url": {panel.URL}, "token": {token}, "client_token": {key}, "version": {strconv.Itoa(stored().Meta.Version)}}
		for i := 0; i+1 < len(extra); i += 2 {
			v.Set(extra[i], extra[i+1])
		}
		from, to := edit, edit
		if stored().Name == "" {
			from, to = "/systeme/reglages/systemes/nouveau?type=pterodactyl", "/systeme/reglages/systemes/nouveau"
		}
		res, body := b.post(from, to, v)
		return res.StatusCode, body
	}
	if code, body := send(app, app); code != 422 || !strings.Contains(body, "refuse la clé client") {
		t.Errorf("application key as client key: %d", code)
	}
	if code, body := send(app, "ptlc_customer"); code != 422 || !strings.Contains(body, "celle d") {
		t.Errorf("key of a customer: %d", code)
	}
	if code, body := send(app, client); code != 303 || stored().ClientToken != client {
		t.Fatalf("save: %d %s", code, body)
	}
	if code, _ := send("", ""); code != 303 || stored().ClientToken != client || stored().Token != app {
		t.Errorf("keys not kept: %d", code)
	}
	if code, body := send(app, "", "url", "https://evil.example.com"); code != 422 || !strings.Contains(body, "retape le jeton") {
		t.Errorf("client key sent elsewhere: %d", code)
	}
	_, body := b.get(edit)
	list, _ := st.Settings(context.Background())
	raw, _ := json.Marshal(list)
	if all := body + string(raw) + auditText(t, st); strings.Contains(all, client) || strings.Contains(all, app) {
		t.Error("a key is shown, audited or stored in clear")
	}
	if code, _ := send("", "", "client_forget", "1"); code != 303 || stored().ClientToken != "" || stored().Token != app {
		t.Errorf("client key not removed: %d", code)
	}
	if !strings.Contains(auditText(t, st), "clé client retirée") {
		t.Error("removal not audited")
	}
}

func TestSettingsTestsAreLimited(t *testing.T) {
	_, _, b := settingsBrowser(t)
	addr := fakeXCMS(t)
	page := "/systeme/reglages/systemes/nouveau?type=clientxcms"
	for range 15 {
		_, body := b.post(page, "/systeme/reglages/systemes/nouveau", url.Values{"type": {"clientxcms"}, "name": {"x"}, "url": {addr}, "token": {"no"}, "do": {"test"}})
		if strings.Contains(body, "Trop de tests") {
			return
		}
	}
	t.Error("15 tests in a row accepted")
}

func tasksForm(s *Server, extra ...string) url.Values {
	v := url.Values{"time_zone": {"Europe/Paris"}, "version": {strconv.Itoa(s.Settings.State().TasksMeta.Version)}, "mode": {"simulation"},
		"grace_days": {"5"}, "max_per_run": {"5"}, "abort_above": {"10"}, "max_days": {"90"}}
	for _, t := range taskInfos {
		v.Set("rhythm_"+t.Name, "daily")
		v.Set("at_"+t.Name, "07:30")
	}
	v.Set("rhythm_inventory", "every 15m")
	v.Set("on_inventory", "1")
	for i := 0; i+1 < len(extra); i += 2 {
		v.Set(extra[i], extra[i+1])
	}
	return v
}

func TestTasksFromTheConsole(t *testing.T) {
	s, st, b := settingsBrowser(t)
	const p = "/systeme/reglages/taches"
	if res, _ := b.post(p, p+"/conseil", url.Values{}); res.StatusCode != 303 {
		t.Fatalf("recommended: %d", res.StatusCode)
	}
	c := s.Settings.State().Tasks
	if len(c.EnabledTasks()) != 7 || c.Overdue != nil && !c.Overdue.Disabled {
		t.Fatalf("recommended = %v", c.EnabledTasks())
	}
	overdue := func() *tasks.OverdueSpec { return s.Settings.State().Tasks.Overdue }
	if res, body := b.post(p, p, tasksForm(s, "on_"+tasks.NameOverdue, "1", "mode", "apply")); res.StatusCode != 422 || !strings.Contains(body, "Rien n&#39;a été enregistré") {
		t.Fatalf("apply without confirmation: %d", res.StatusCode)
	}
	if o := overdue(); o != nil && o.Mode == tasks.ModeApply {
		t.Fatal("real suspension without confirmation")
	}
	if res, body := b.post(p, p, tasksForm(s, "on_"+tasks.NameOverdue, "1")); res.StatusCode != 303 {
		t.Fatalf("simulation: %d %s", res.StatusCode, body)
	}
	if o := overdue(); o.Mode != tasks.ModeSimulation || o.Policy.Apply || o.GraceDays != 5 {
		t.Fatalf("overdue = %+v", o)
	}
	if res, _ := b.post(p, p, tasksForm(s, "on_"+tasks.NameOverdue, "1", "mode", "apply", "confirm_apply", "1")); res.StatusCode != 303 || overdue().Mode != tasks.ModeApply || !overdue().Policy.Apply {
		t.Fatal("real suspension not turned on")
	}
	if !strings.Contains(auditText(t, st), "SUSPENSION RÉELLE ACTIVÉE") {
		t.Error("turning it on is not in the audit log")
	}
	if res, _ := b.post(p, p, tasksForm(s, "check_gb", "0")); res.StatusCode != 422 {
		t.Errorf("no limit for the backups: %d", res.StatusCode)
	}
	b.post(p, p, tasksForm(s, "on_"+tasks.NameBackupCheck, "1", "check_gb", "150", "on_"+tasks.NameOverdue, "1", "mode", "apply", "confirm_apply", "1"))
	if c := s.Settings.State().Tasks.BackupCheck; c == nil || c.Disabled || c.MaxGB != 150 {
		t.Errorf("check of the backups: %+v", c)
	}
	b.post(p, p+"/"+tasks.NameOverdue+"/lancer", url.Values{})
	b.post(p, p+"/"+tasks.NameInventory+"/lancer", url.Values{})
	s.Wait(context.Background())
	runs, _ := st.TaskRuns(context.Background())
	if len(runs) != 1 || runs[0].Task != tasks.NameInventory {
		t.Errorf("runs = %+v", runs)
	}
	if _, body := b.get(p); !strings.Contains(body, "Réussi") || !strings.Contains(body, "Réelle") {
		t.Error("the page does not show the last run")
	}
	bad := tasksForm(s, "at_"+tasks.NameDriftReport, "25:99")
	if res, _ := b.post(p, p, bad); res.StatusCode != 422 {
		t.Errorf("bad time: %d", res.StatusCode)
	}
}

func TestAlertsFromTheConsole(t *testing.T) {
	s, _, b := settingsBrowser(t)
	var got string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = string(raw)
	}))
	defer hook.Close()
	const p = "/systeme/reglages/alertes"
	page := p + "/nouveau?type=webhook"
	v := url.Values{"type": {"webhook"}, "name": {"equipe"}, "secret": {hook.URL + "/k-secret"}, "event": {"source", "drift"}}
	if res, body := b.post(page, p+"/nouveau", v); res.StatusCode != 303 {
		t.Fatalf("add: %d %s", res.StatusCode, body)
	}
	if got == "" {
		t.Error("no test message")
	}
	ch, _ := s.Settings.State().Channel("equipe")
	if len(ch.Events) != 2 {
		t.Errorf("events = %v", ch.Events)
	}
	for _, path := range []string{p, p + "/equipe", "/systeme/journal"} {
		if _, body := b.get(path); strings.Contains(body, "k-secret") {
			t.Errorf("%s shows the address of the webhook", path)
		}
	}
	if res, _ := b.post(p, p, url.Values{"repeat": {"24h"}, "version": {"0"}}); res.StatusCode != 303 || s.Settings.State().RepeatEvery != 24*time.Hour {
		t.Error("reminder not saved")
	}
}

func TestUsageLimits(t *testing.T) {
	s, st, b := settingsBrowser(t)
	const p = "/systeme/reglages/alertes"
	if s.usageLimits().All != metrics.DefaultLimits {
		t.Fatalf("by default: %+v", s.usageLimits().All)
	}
	if _, body := b.get(p); !strings.Contains(body, `name="full_days" min="1" max="180" step="1" value="30"`) {
		t.Error("the page does not show the limits")
	}
	for _, v := range []url.Values{{"cpu": {"49"}}, {"disk": {"101"}}, {"full_days": {"181"}}, {"memory": {"0"}}, {"cpu": {"-90"}}, {"cpu": {"many"}}} {
		b.post(p, limitsPath, v)
		if s.usageLimits().All != metrics.DefaultLimits {
			t.Fatalf("%v accepted: %+v", v, s.usageLimits().All)
		}
	}
	v := url.Values{"cpu": {"75"}, "memory": {""}, "disk": {"80"}, "full_days": {"60"}, "version": {"0"}}
	want := metrics.Limits{CPU: 75, Disk: 80, FullDays: 60}
	if res, _ := b.post(p, limitsPath, v); res.StatusCode != 303 || s.usageLimits().All != want {
		t.Fatalf("saved: %+v", s.usageLimits().All)
	}
	v.Set("cpu", "95") // typed on a page that is out of date
	if b.post(p, limitsPath, v); s.usageLimits().All != want {
		t.Error("a change made in between was lost")
	}
	if !strings.Contains(auditText(t, st), "cpu=75 memory=0 disk=80 full_days=60 load_days=0") {
		t.Error("not in the journal")
	}
	b2 := &browser{t: t, h: b.h}
	b2.login("ops", testPassword)
	v.Set("version", "1")
	if res, _ := b2.post("/compte", limitsPath, v); res.StatusCode != 403 || s.usageLimits().All != want {
		t.Error("changed without the right")
	}
}

func TestOwnLimits(t *testing.T) {
	s, st, b := settingsBrowser(t)
	ref := core.SourceRef{System: "proxmox", Instance: "pve", ID: "storage/pve1/slow"}
	disk := 94.0
	if err := st.SaveUsage(t.Context(), []metrics.Sample{{Ref: ref, Kind: core.UsageStorage, Name: "slow", At: s.Now(), Disk: &disk}}); err != nil {
		t.Fatal(err)
	}
	page, save := performancePath+"/"+refURL(ref), limitsPath+"/"+refURL(ref)
	if _, body := b.get(page); !strings.Contains(body, `name="disk"`) || strings.Contains(body, `name="cpu"`) {
		t.Fatal("a storage has limits for its disk only")
	}
	b.post(page, save, url.Values{"disk": {"20"}, "version": {"0"}})
	if len(s.usageLimits().Own) != 0 {
		t.Fatal("a wrong limit was saved")
	}
	if len(s.usageWarnings(httptest.NewRequest("GET", "/", nil))) != 1 {
		t.Fatal("no warning with the shared limits")
	}
	if res, _ := b.post(page, save, url.Values{"disk": {"100"}, "full_days": {""}, "version": {"0"}}); res.StatusCode != 303 {
		t.Fatal(res.StatusCode)
	}
	want := metrics.DefaultLimits
	want.Disk, want.FullDays = 100, 0
	if got := s.usageLimits(); got.For(ref.String()) != want || got.For("another") != metrics.DefaultLimits {
		t.Fatalf("%+v", got)
	}
	if len(s.usageWarnings(httptest.NewRequest("GET", "/", nil))) != 0 {
		t.Error("still watched with the shared limits")
	}
	if _, body := b.get(page); !strings.Contains(body, "Cette machine a ses propres seuils.") || !strings.Contains(body, `value="100"`) {
		t.Error("machine page")
	}
	if _, body := b.get(alertsPath); !strings.Contains(body, "slow</a>") || !strings.Contains(body, "Disque rempli (%) : 100") || strings.Contains(body, "Mémoire, moyenne d'une heure (%) : ") {
		t.Error("alerts page")
	}
	if res, _ := b.post(page, limitsPath+"/nobody", url.Values{"disk": {"100"}}); res.StatusCode != 404 {
		t.Errorf("unknown machine: %d", res.StatusCode)
	}
	b2 := &browser{t: t, h: b.h}
	b2.login("ops", testPassword)
	if res, _ := b2.post("/compte", save, url.Values{"disk": {"60"}, "version": {"1"}}); res.StatusCode != 403 {
		t.Error("changed without the right")
	}
	if _, body := b2.get(page); strings.Contains(body, "Seuils de cette machine") {
		t.Error("the form shows without the right")
	}
	b.post(alertsPath, save+"/retirer", url.Values{})
	if len(s.usageLimits().Own) != 0 {
		t.Error("not removed")
	}
}

// The form must give back exactly what the file held.
func TestFinanceFormKeepsEverything(t *testing.T) {
	s, _, b := settingsBrowser(t)
	before, err := s.Settings.Finance()
	if err != nil {
		t.Fatal(err)
	}
	again, err := financeFromForm(financeValues(before), nil)
	if err != nil {
		t.Fatal(err)
	}
	x, _ := json.Marshal(before)
	y, _ := json.Marshal(again)
	if string(x) != string(y) {
		t.Fatalf("form changed the settings:\n%s\n%s", x, y)
	}
	const p = "/systeme/reglages/finances"
	v := financeValues(before)
	v.Set("version", "0")
	v["node_rent"][0] = "abc"
	if res, body := b.post(p, p, v); res.StatusCode != 422 || !strings.Contains(body, `value="abc"`) {
		t.Errorf("bad amount: %d", res.StatusCode)
	}
	v["node_rent"][0] = "70,5"
	if res, body := b.post(p, p, v); res.StatusCode != 303 {
		t.Fatalf("save: %d %s", res.StatusCode, body)
	}
	if f, _ := s.Settings.Finance(); f.Nodes[0].Rent != 7050 || s.Settings.FinanceOrigin() != settings.Console {
		t.Error("not applied")
	}
}

func TestImportFromThePage(t *testing.T) {
	s, _, b := settingsBrowser(t)
	if _, body := b.get("/systeme/reglages"); !strings.Contains(body, "Tout reprendre dans la console") {
		t.Fatal("import not offered")
	}
	b.post("/systeme/reglages", "/systeme/reglages/importer", url.Values{})
	if left := s.Settings.Importable(); len(left) != 0 {
		t.Fatalf("left: %v", left)
	}
	if _, body := b.get("/systeme/reglages"); strings.Contains(body, "Tout reprendre dans la console") || strings.Contains(body, "file-token") {
		t.Error("import still offered, or token shown")
	}
}

// Without any system, every page opens and says what one would add.
func TestNoSystemAtAll(t *testing.T) {
	st := memory.New()
	s := &Server{Store: st, Loc: mustLoc(t, "Europe/Paris"), Now: func() time.Time { return demoNow }, Version: "test"}
	withConsoleSettings(t, s, st)
	s.Settings.File, s.Settings.FinancePath = &config.Config{BackupDirs: []string{"/srv/backups"}}, ""
	if err := s.Settings.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	addUser(t, st, "keny", store.RoleAdmin)
	b := &browser{t: t, h: handler(t, s)}
	b.login("keny", testPassword)
	for path, want := range map[string]string{
		"/": "Bienvenue dans Cairn", "/facturation/clients": "ClientXCMS ou WHMCS", "/facturation/services": "ClientXCMS ou WHMCS",
		"/facturation/livre": "ClientXCMS ou WHMCS", "/facturation/impayes": "ClientXCMS ou WHMCS", "/infra/serveurs": "Pterodactyl ou Pelican",
		logsPath: "Branche Loki", "/infra/nodes": "Proxmox VE", "/infra/capacite": "Pterodactyl ou Pelican", "/infra/sauvegardes": "Proxmox Backup Server",
		"/reseau": "Cloudflare", "/reseau/adresses": "Inscrire ma première plage", netguardPath: "Pterodactyl ou Pelican", "/anomalies": "ta facturation et ton panel", "/infra/statut": "Tu peux publier la page",
		"/facturation/rentabilite": "Régler les finances", "/facturation/a-payer": "Régler les finances",
		"/systeme/reglages": "Où en est Cairn", "/systeme/reglages/systemes": "Aucun système branché", "/systeme/reglages/taches": "Laisser Cairn travailler seul",
		"/systeme/reglages/alertes": "Aucune alerte réglée", "/systeme/reglages/finances": "Ton activité", "/systeme/sources": "",
	} {
		res, body := b.get(path)
		if res.StatusCode != 200 || !strings.Contains(body, want) {
			t.Errorf("%s: %d, %q missing", path, res.StatusCode, want)
		}
	}
	for _, i := range sourceInfos {
		res, body := b.get("/systeme/reglages/systemes/nouveau?type=" + i.Type)
		if i.Page != "" {
			if res.StatusCode != 303 {
				t.Errorf("%s: %d", i.Type, res.StatusCode)
			}
		} else if res.StatusCode != 200 || !strings.Contains(body, i.Label) {
			t.Errorf("%s: %d", i.Type, res.StatusCode)
		}
	}
	for _, i := range channelInfos {
		if res, _ := b.get(alertsPath + "/nouveau?type=" + i.Type); res.StatusCode != 200 {
			t.Errorf("%s: %d", i.Type, res.StatusCode)
		}
	}
}

func TestEnglishSettings(t *testing.T) {
	s, st, _, _ := liveServer(t)
	withConsoleSettings(t, s, st)
	s.Lang = "en"
	withSelfBackup(t, s)
	b := &browser{t: t, h: handler(t, s)}
	b.login("keny", testPassword)
	for _, p := range []string{selfBackupPath, settingsHome, sourcesPath, sourcesPath + "/main", tasksPath, alertsPath, alertsPath + "/nouveau?type=email", financePath, sourcesPath + "/nouveau?type=s3", sourcesPath + "/nouveau?type=loki", sourcesPath + "/nouveau?type=prometheus", sourcesPath + "/nouveau?type=redfish", sourcesPath + "/nouveau?type=ipmi", sourcesPath + "/nouveau?type=snmp", logsPath} {
		res, body := b.get(p)
		if res.StatusCode != 200 {
			t.Errorf("%s: %d", p, res.StatusCode)
		}
		for _, l := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if l = strings.TrimSpace(l); isFrench(l) && !strings.Contains(l, "libératoire") {
				t.Errorf("%s: French left: %q", p, l)
			}
		}
	}
}

// demoCollector answers for any system connected in the demo: nothing
// real is reached.
type demoCollector struct{ name, system string }

func (d demoCollector) Name() string    { return d.name }
func (d demoCollector) System() string  { return d.system }
func (d demoCollector) Kind() core.Kind { return settings.KindOf(d.system) }
func (d demoCollector) Collect(context.Context) (*core.Partial, error) {
	return &core.Partial{Customers: demoInventory().Customers[:2], Servers: demoInventory().Servers[:3]}, nil
}

// demoConfiguration fills the configuration pages of the demo console.
func demoConfiguration(t testing.TB, s *Server, st *memory.Store) {
	withConsoleSettings(t, s, st)
	s.Settings.Build = func(c config.Source) (core.Collector, error) { return demoCollector{c.Name, c.Type}, nil }
	s.Settings.File = &config.Config{Sources: []config.Source{
		{Name: "main", Type: "clientxcms", URL: "https://clients.example.net", Token: "demo"},
		{Name: "eu", Type: "pterodactyl", URL: "https://panel.example.net", Token: "demo"},
		{Name: "pve", Type: "proxmox", URL: "https://pve.example.net:8006", Token: "demo"},
		{Name: "pbs", Type: "pbs", URL: "https://pbs.example.net:8007", Token: "demo"},
		{Name: "wings", Type: "pterodactyl-backups", URL: "https://panel.example.net", Token: "demo"},
		{Name: "discord", Type: "discord", URL: config.DiscordAPI, Token: "demo", Guild: "100000000000000001", Channels: "110000000000000001"},
		{Name: "drive", Type: "gdrive", URL: config.GoogleAPI, Token: "demo", Folder: "demo"},
		{Name: "journaux", Type: "loki", URL: "http://127.0.0.1:3100"},
	}}
	ctx := context.Background()
	if err := s.Settings.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i, r := range []store.TaskRun{{Task: tasks.NameInventory, OK: true, Summary: "6 services, 5 serveurs, 0 source(s) en erreur"}, {Task: tasks.NameDriftReport, OK: true, Summary: "haute 2, moyenne 4, basse 3, info 1"}} {
		r.Start = now.Add(-time.Duration(1+i*300) * time.Minute)
		r.End = r.Start.Add(3 * time.Second)
		if err := st.SaveTaskRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SaveTaskReport(ctx, store.TaskReport{Task: tasks.NameDriftReport, At: now, Text: "Rapport d'écarts de démonstration\n\nhaute 2, moyenne 4, basse 3, info 1"}); err != nil {
		t.Fatal(err)
	}
}

func TestEveryAlertKindHasALabel(t *testing.T) {
	for _, k := range alert.Kinds {
		if eventLabels[k] == "" {
			t.Errorf("no label for %q", k)
		}
	}
}

// Every kind of system can be added from the page that lists them.
func TestSourceGroupsAreComplete(t *testing.T) {
	n := 0
	for _, g := range sourceGroups() {
		n += len(g.Types)
	}
	if n != len(sourceInfos) {
		t.Errorf("%d of %d types are offered", n, len(sourceInfos))
	}
}
