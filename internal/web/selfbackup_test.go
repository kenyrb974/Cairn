package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/selfbackup"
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
	if c.DriftReport == nil || c.SelfBackup != nil {
		t.Errorf("tasks: %v, %s", c.EnabledTasks(), tasks.NameSelfBackup)
	}
}
