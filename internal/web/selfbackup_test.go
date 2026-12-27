package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/selfbackup"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
)

// oneDoc is a database with a single document.
type oneDoc struct{}

func (oneDoc) Collections() []string                      { return []string{"users"} }
func (oneDoc) SchemaVersion(context.Context) (int, error) { return 1, nil }
func (oneDoc) Dump(_ context.Context, _ string, _ bool, fn func([]byte) error) error {
	return fn([]byte{5, 0, 0, 0, 0})
}

// withSelfBackup gives a server with settings the backups of Cairn itself.
func withSelfBackup(t testing.TB, s *Server) {
	s.SelfBackup = &selfbackup.Service{Folder: &selfbackup.Folder{Dir: filepath.Join(t.TempDir(), "backups"), Now: s.Now},
		Setting: func() *selfbackup.Setting { return s.Settings.State().SelfBackup },
		Content: func() (selfbackup.Content, error) {
			return selfbackup.Content{DB: oneDoc{}, Version: "test", Database: "cairn"}, nil
		}}
}

func TestSelfBackupPage(t *testing.T) {
	s, st, b := settingsBrowser(t)
	withSelfBackup(t, s)
	const p, secret = selfBackupPath, "cheval pile agrafe correct"
	if _, body := b.get(p); !strings.Contains(body, "Pas encore réglée") {
		t.Error("the page does not say that nothing is set up")
	}
	b.post(p, p+"/lancer", url.Values{})
	s.Wait(context.Background())
	if list, _ := s.SelfBackup.Folder.List(); len(list) != 0 {
		t.Fatal("a backup without a password")
	}

	form := func(kv ...string) url.Values {
		v := url.Values{"new_password": {secret}, "again": {secret}, "password": {testPassword}, "keep": {"14"}, "auto": {"1"}, "version": {"0"}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	for name, v := range map[string]url.Values{
		"wrong account password": form("password", "not-the-right-one"),
		"two different":          form("again", "autre chose de long"),
		"too short":              form("new_password", "court", "again", "court"),
		"same as the account":    form("new_password", testPassword, "again", testPassword),
		"keep too few":           form("keep", "1"),
		"no password":            form("new_password", "", "again", ""),
	} {
		if res, body := b.post(p, p, v); res.StatusCode != http.StatusUnprocessableEntity || strings.Contains(body, secret) {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if s.Settings.State().SelfBackup != nil {
		t.Fatal("a refused form was saved")
	}
	if res, body := b.post(p, p, form()); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	state := s.Settings.State()
	if state.SelfBackup == nil || !state.SelfBackup.Opens(secret) || state.Tasks.SelfBackup == nil || state.Tasks.SelfBackup.Disabled || state.Tasks.Inventory == nil {
		t.Fatalf("state: %+v %+v", state.SelfBackup, state.Tasks)
	}

	b.post(p, p+"/lancer", url.Values{})
	s.Wait(context.Background())
	list, _ := s.SelfBackup.Folder.List()
	if len(list) != 1 {
		t.Fatalf("list: %v", list)
	}
	name := list[0].Name
	if _, body := b.get(p); !strings.Contains(body, name) || !strings.Contains(body, "relue et complète") {
		t.Error("the backup is not on the page")
	}
	res, body := b.get(p + "/" + name)
	want, _ := os.ReadFile(filepath.Join(s.SelfBackup.Folder.Dir, name))
	if res.StatusCode != 200 || body != string(want) || !strings.Contains(res.Header.Get("Content-Disposition"), name) {
		t.Errorf("download: %d, %d bytes of %d", res.StatusCode, len(body), len(want))
	}
	if res, _ := b.get(p + "/" + url.PathEscape("../cairn.key")); res.StatusCode != http.StatusNotFound {
		t.Errorf("other file: %d", res.StatusCode)
	}
	for pw, text := range map[string]string{secret: "sauvegarde complète", "un autre mot de passe": "pas le mot de passe de cette sauvegarde"} {
		b.post(p, p+"/verifier", url.Values{"name": {name}, "backup_password": {pw}})
		if _, body := b.get(p); !strings.Contains(body, text) {
			t.Errorf("check with %q: no %q", pw, text)
		}
	}

	// Keeping more does not ask for the password again.
	if res, _ := b.post(p, p, url.Values{"keep": {"30"}, "version": {"1"}}); res.StatusCode != http.StatusSeeOther || s.Settings.State().SelfBackup.Keep != 30 || !s.Settings.State().SelfBackup.Opens(secret) {
		t.Error("keep was not changed alone")
	}
	// The goals leave the password and the number kept alone.
	for _, bad := range []url.Values{{"rpo": {"0"}}, {"rpo": {"745"}}, {"rpo": {"24"}, "rto": {"-1"}}, {"rpo": {"24"}, "rto": {"vite"}}} {
		bad.Set("version", "2")
		if res, _ := b.post(p, p+"/objectifs", bad); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("goals %v: %d", bad, res.StatusCode)
		}
	}
	if res, _ := b.post(p, p+"/objectifs", url.Values{"rpo": {"12"}, "rto": {"15"}, "version": {"2"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("goals: %d", res.StatusCode)
	}
	if set := s.Settings.State().SelfBackup; set.RPO() != 12*time.Hour || set.RTO() != 15*time.Minute || set.Keep != 30 || !set.Opens(secret) {
		t.Errorf("goals: %+v", set)
	}
	b.post(p, p, url.Values{"keep": {"20"}, "auto": {"1"}, "version": {"3"}})
	if set := s.Settings.State().SelfBackup; set.Keep != 20 || set.RPOHours != 12 || set.RTOMinutes != 15 {
		t.Errorf("the goals were lost: %+v", set)
	}
	late := s.Now
	s.Now = func() time.Time { return late().Add(13 * time.Hour) }
	if _, body := loginAs(t, st, handler(t, s), "keny").get(p); !strings.Contains(body, "plus que la perte que tu acceptes") {
		t.Error("a backup older than the goal is not told")
	}
	s.Now = late

	log := auditText(t, st)
	for _, act := range []string{"selfbackup.settings", "selfbackup.create", "selfbackup.verify", "selfbackup.download"} {
		if !strings.Contains(log, act) {
			t.Errorf("%s is not in the audit log", act)
		}
	}
	if strings.Contains(log, secret) {
		t.Error("the password is in the audit log")
	}
	if v, _ := st.Settings(context.Background()); strings.Contains(fmt.Sprint(v), secret) {
		t.Error("the password is stored")
	}
}

// TestRecommendedTasksWaitForAPassword: a task that can only fail is not
// turned on.
func TestRecommendedTasksWaitForAPassword(t *testing.T) {
	s, _, b := settingsBrowser(t)
	b.post(tasksPath, tasksPath+"/conseil", url.Values{})
	c := s.Settings.State().Tasks
	if c.DriftReport == nil || c.SelfBackup != nil || c.RestoreTest != nil {
		t.Errorf("tasks: %v, %s", c.EnabledTasks(), tasks.NameSelfBackup)
	}
}

// fakeTrial counts what it is given, and fails when told to.
type fakeTrial struct {
	docs map[string]int64
	fail error
}

func (f *fakeTrial) Load(_ context.Context, c string, docs [][]byte) error {
	f.docs[c] += int64(len(docs))
	return nil
}
func (f *fakeTrial) Count(_ context.Context, c string) (int64, error) { return f.docs[c], nil }
func (f *fakeTrial) Prepare(context.Context, int) error               { return nil }
func (f *fakeTrial) Check(context.Context, map[string][]byte) error   { return f.fail }
func (f *fakeTrial) End(context.Context) error                        { return nil }

func TestRestoreTestFromTheConsole(t *testing.T) {
	s, st, _ := settingsBrowser(t)
	withSelfBackup(t, s)
	trial := &fakeTrial{docs: map[string]int64{}}
	s.SelfBackup.Trial = func(context.Context) (selfbackup.Trial, error) { clear(trial.docs); return trial, nil }
	s.SelfBackup.Tested = func(ctx context.Context, r selfbackup.Tested) error {
		x := store.RestoreTest{At: r.At, Backup: r.Backup, OK: r.Err == nil, Documents: int(r.Documents), Took: r.Took}
		if r.Err != nil {
			x.Detail = r.Err.Error()
		}
		return st.SaveRestoreTest(ctx, x)
	}
	s.Jobs = &jobs.Runner{Store: st, Lock: s.actionLock(), Now: s.Now, Logf: s.Logf}
	s.RegisterJobs()
	b := loginAs(t, st, handler(t, s), "keny")
	const p, secret = selfBackupPath, "cheval pile agrafe correct"

	b.post(p, p+"/essayer", url.Values{})
	if list, _ := st.Jobs(t.Context(), 10); len(list) != 0 {
		t.Fatal("a test without a password")
	}
	b.post(p, p, url.Values{"new_password": {secret}, "again": {secret}, "password": {testPassword}, "keep": {"14"}, "version": {"0"}})
	if _, body := b.get(p); !strings.Contains(body, "Jamais essayé") || !strings.Contains(body, "Essayer maintenant") {
		t.Error("the page does not offer a test")
	}

	loop, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); s.Jobs.Loop(loop) }()
	defer func() { stop(); <-ended }()
	run := func() store.Job {
		t.Helper()
		res, _ := b.post(p, p+"/essayer", url.Values{})
		id := strings.TrimPrefix(res.Header.Get("Location"), jobsPath+"/")
		for range 500 {
			if j, err := st.JobByID(loop, id); err == nil && !j.Open() {
				return j
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("the test %q does not end", id)
		return store.Job{}
	}
	if j := run(); j.State != store.JobDone {
		t.Fatalf("%+v", j)
	}
	if _, body := b.get(p); !strings.Contains(body, "Le dernier a réussi") || !strings.Contains(body, "au dernier essai") {
		t.Error("the good test is not on the page")
	}
	now := s.Now
	s.SelfBackup.Folder.Now = func() time.Time { return now().Add(time.Hour) } // another file, a later result
	trial.fail = errors.New("livre des recettes illisible")
	if j := run(); j.State != store.JobFailed {
		t.Fatalf("%+v", j)
	}
	if _, body := b.get(p); !strings.Contains(body, "Le dernier a échoué") || !strings.Contains(body, "livre des recettes illisible") {
		t.Error("the failed test is not on the page")
	}
	if !strings.Contains(auditText(t, st), "selfbackup.test") {
		t.Error("the test is not in the audit log")
	}
}
