package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/mongostore"
)

const backupPassword = "cheval pile agrafe correct"

// machine is a folder with a cairn.json and a database of its own.
type machine struct {
	t        *testing.T
	dir, db  string
	uri      string
	vars     map[string]string
	out, err bytes.Buffer
}

func newMachine(t *testing.T, name string) *machine {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set")
	}
	m := &machine{t: t, dir: t.TempDir(), db: fmt.Sprintf("cairn_test_%s_%d", name, time.Now().UnixNano()), uri: uri, vars: map[string]string{"CAIRN_MONGO_URI": uri, "USER": "test"}}
	m.write("cairn.json", fmt.Sprintf(`{"sources":[],"store":{"type":"mongo","uri_env":"CAIRN_MONGO_URI","database":%q}}`, m.db))
	t.Cleanup(func() {
		st := m.open(true)
		defer st.Close(context.Background())
		_ = st.DropStaged(context.Background())
		_ = st.Commit(context.Background(), nil, 0) // empties it
	})
	return m
}

func (m *machine) path(name string) string { return filepath.Join(m.dir, filepath.FromSlash(name)) }

func (m *machine) write(name, body string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(m.path(name)), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(m.path(name), []byte(body), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) read(name string) string {
	raw, _ := os.ReadFile(m.path(name))
	return string(raw)
}

func (m *machine) open(restoring bool) *mongostore.Store {
	m.t.Helper()
	st, err := mongostore.Open(context.Background(), mongostore.Options{URI: m.uri, Database: m.db, Restoring: restoring})
	if err != nil {
		m.t.Fatal(err)
	}
	return st
}

func (m *machine) run(input string, args ...string) error {
	m.out.Reset()
	m.err.Reset()
	args = append([]string{"selfbackup", args[0], "-password-stdin"}, args[1:]...)
	if args[1] == "create" || args[1] == "restore" {
		args = append(args, "-config", m.path("cairn.json"), "-finance", m.path("finance.json"), "-tasks", m.path("tasks.json"))
	}
	return Run(args, Env{In: strings.NewReader(input), Out: &m.out, Err: &m.err, Getenv: func(k string) string { return m.vars[k] }})
}

func (m *machine) restore(file string) error {
	return m.run(backupPassword+"\n"+m.db+"\n", "restore", file)
}

func (m *machine) users() string {
	st := m.open(false)
	defer st.Close(context.Background())
	list, err := st.ListUsers(context.Background())
	if err != nil {
		m.t.Fatal(err)
	}
	var out []string
	for _, u := range list {
		out = append(out, u.Name)
	}
	return strings.Join(out, ",")
}

func (m *machine) addUser(name string) {
	m.t.Helper()
	st := m.open(false)
	defer st.Close(context.Background())
	u, err := store.NewUser(name, "a-long-enough-password", []string{store.RoleAdmin}, "test", time.Now())
	if err == nil {
		err = st.CreateUser(context.Background(), u)
	}
	if err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) box() *secret.Box {
	return &secret.Box{Env: m.vars[secret.KeyEnv], Path: m.path("cairn.key")}
}

// fill gives the machine an account, a sealed token, real suspensions,
// a finance file and an extension.
func (m *machine) fill() {
	m.t.Helper()
	ctx := context.Background()
	m.addUser("keny")
	m.write("finance.json", `{"original":true}`)
	m.write("extensions/packages/org.x/1.0.0/run", "program")
	st := m.open(false)
	defer st.Close(ctx)
	sealed, err := m.box().Seal(`{"token":"secret-token"}`, "setting:source:main")
	if err != nil {
		m.t.Fatal(err)
	}
	for _, id := range []string{"waiting", "under way"} {
		if err := st.AddJob(ctx, store.Job{ID: id, Kind: "transfer.copy", Subject: id, State: store.JobQueued}); err != nil {
			m.t.Fatal(err)
		}
	}
	if _, err := st.StartJob(ctx, "under way", time.Now()); err != nil {
		m.t.Fatal(err)
	}
	for _, v := range []store.Setting{
		{Key: "source:main", Value: `{"type":"clientxcms"}`, Sealed: sealed},
		{Key: settings.KeyTasks, Value: `{"inventory":{"schedule":"every 1h"},"overdue":{"schedule":"daily 09:00","mode":"apply","grace_days":7,"max_per_run":3,"abort_above":5}}`},
	} {
		if err := st.SaveSetting(ctx, v); err != nil {
			m.t.Fatal(err)
		}
	}
}

func (m *machine) backup() string {
	m.t.Helper()
	if err := m.run(backupPassword+"\n", "create"); err != nil {
		m.t.Fatalf("%v\n%s", err, m.err.String())
	}
	list, _ := filepath.Glob(m.path("backups/*.cairnbak"))
	if len(list) == 0 {
		m.t.Fatal("no backup")
	}
	return list[len(list)-1]
}

func (m *machine) setting(key string) store.Setting {
	st := m.open(false)
	defer st.Close(context.Background())
	list, err := st.Settings(context.Background())
	if err != nil {
		m.t.Fatal(err)
	}
	for _, v := range list {
		if v.Key == key {
			return v
		}
	}
	return store.Setting{}
}

func TestRestoreOnTheSameMachine(t *testing.T) {
	m := newMachine(t, "same")
	m.fill()
	key := m.read("cairn.key")
	file := m.backup()

	m.addUser("intruder")
	m.write("finance.json", `{"changed":true}`)
	m.write("extensions/packages/org.y/1.0.0/run", "later")

	for name, input := range map[string]string{"wrong password": "pas le bon mot de passe\n" + m.db + "\n", "wrong confirmation": backupPassword + "\nautre\n", "no confirmation": backupPassword + "\n"} {
		if err := m.run(input, "restore", file); err == nil || m.users() != "intruder,keny" {
			t.Fatalf("%s: err %v, users %s", name, err, m.users())
		}
	}
	if err := m.restore(file); err != nil {
		t.Fatalf("%v\n%s%s", err, m.out.String(), m.err.String())
	}
	if got := m.users(); got != "keny" {
		t.Errorf("users = %s", got)
	}
	if m.read("cairn.key") != key || m.read("finance.json") != `{"changed":true}` || m.read("finance.json.restaure") != `{"original":true}` {
		t.Error("files are not as announced")
	}
	if m.read("extensions/packages/org.x/1.0.0/run") != "program" || m.read("extensions/packages/org.y/1.0.0/run") != "" {
		t.Error("extensions are not those of the backup")
	}
	if left, _ := filepath.Glob(m.path("*.restauration")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	v := m.setting(settings.KeyTasks)
	var c struct{ Overdue struct{ Mode string } }
	if err := json.Unmarshal([]byte(v.Value), &c); err != nil || c.Overdue.Mode != "simulation" || !strings.Contains(m.out.String(), "remise en simulation") {
		t.Errorf("overdue: %s, %v", v.Value, err)
	}
	st := m.open(false)
	defer st.Close(context.Background())
	// Old operations do not start by themselves.
	if j, err := st.JobByID(context.Background(), "waiting"); err != nil || j.State != store.JobCanceled {
		t.Errorf("waiting job: %+v, %v", j, err)
	}
	if j, err := st.JobByID(context.Background(), "under way"); err != nil || j.CancelBy == "" {
		t.Errorf("job under way: %+v, %v", j, err)
	}
	if !strings.Contains(m.out.String(), "non terminées dans la sauvegarde : 2") {
		t.Error("the person is not told about the operations")
	}
	ev, _ := st.ListAudit(context.Background(), store.AuditFilter{})
	if len(ev) == 0 || ev[0].Action != "selfbackup.restore" {
		t.Errorf("audit: %+v", ev)
	}
	// The unique indexes are back.
	u, _ := store.NewUser("keny", "a-long-enough-password", []string{store.RoleAdmin}, "test", time.Now())
	if err := st.CreateUser(context.Background(), u); err == nil {
		t.Error("two accounts with the same name")
	}

	// The copy made before brings back what was replaced.
	before, _ := filepath.Glob(m.path("backups/*-avant-restauration.cairnbak"))
	if len(before) != 1 {
		t.Fatalf("copies: %v", before)
	}
	if err := m.restore(before[0]); err != nil {
		t.Fatal(err)
	}
	if got := m.users(); got != "intruder,keny" {
		t.Errorf("after going back: %s", got)
	}
}

func TestRestoreOnANewMachine(t *testing.T) {
	old := newMachine(t, "old")
	old.vars[secret.KeyEnv] = "a-key-given-by-the-environment-0123456789"
	old.fill()
	file := old.backup()

	// The new one has another key in its environment: refused, untouched.
	m := newMachine(t, "new")
	m.vars[secret.KeyEnv] = "another-key-of-the-environment-0123456789"
	if err := m.restore(file); err == nil || !strings.Contains(m.out.String(), secret.KeyEnv) || m.users() != "" {
		t.Fatalf("other key: %v\n%s", err, m.out.String())
	}
	// Without it, the key goes to a file and opens the tokens.
	delete(m.vars, secret.KeyEnv)
	if err := m.restore(file); err != nil {
		t.Fatalf("%v\n%s%s", err, m.out.String(), m.err.String())
	}
	if copies, _ := filepath.Glob(m.path("backups/*")); len(copies) != 0 {
		t.Errorf("copied an empty Cairn: %v", copies)
	}
	v := m.setting("source:main")
	if plain, err := m.box().Open(v.Sealed, "setting:source:main"); err != nil || !strings.Contains(plain, "secret-token") {
		t.Errorf("token: %v", err)
	}
	if m.users() != "keny" || m.read("finance.json") != `{"original":true}` || m.read("extensions/packages/org.x/1.0.0/run") != "program" {
		t.Error("not everything is back")
	}
	if !strings.Contains(m.out.String(), "CAIRN_MONGO_URI") {
		t.Error("the variables to set again are not named")
	}
}

func TestRestoreSafeguards(t *testing.T) {
	ctx := context.Background()
	m := newMachine(t, "guard")
	m.fill()
	file := m.backup()
	m.addUser("later")
	st := m.open(false)
	defer st.Close(ctx)

	// A running console.
	stop := keepBeat(st, t.Logf)
	if err := m.restore(file); err == nil || !strings.Contains(m.out.String(), "arrête-le") {
		t.Fatalf("under a running Cairn: %v", err)
	}
	stop()

	// A damaged file.
	raw, _ := os.ReadFile(file)
	raw[len(raw)/2] ^= 1
	bad := m.path("bad.cairnbak")
	_ = os.WriteFile(bad, raw, 0o600)
	if err := m.restore(bad); err == nil {
		t.Fatal("damaged file accepted")
	}

	// The copy of the current state cannot be written: nothing is replaced.
	_ = os.Rename(m.path("backups"), m.path("elsewhere"))
	moved := m.path("elsewhere/" + filepath.Base(file))
	m.write("backups", "a file, not a folder")
	if err := m.restore(moved); err == nil || !strings.Contains(err.Error(), "copie de sécurité impossible") {
		t.Fatalf("no copy: %v", err)
	}
	_ = os.Remove(m.path("backups"))

	// The key cannot be written.
	delete(m.vars, secret.KeyEnv)
	_ = os.Remove(m.path("cairn.key"))
	m.write("cairn.key/in-the-way/x", "")
	if err := m.restore(moved); err == nil {
		t.Fatal("the key could not be read, yet it went on")
	}
	_ = os.RemoveAll(m.path("cairn.key"))
	if got := m.users(); got != "keny,later" {
		t.Fatalf("a refused restore changed the accounts: %s", got)
	}

	// Cut in the middle: Cairn does not open it, the same command ends it.
	if err := st.SetRestoring(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := mongostore.Open(ctx, mongostore.Options{URI: m.uri, Database: m.db}); err == nil {
		t.Fatal("opened a half-restored database")
	}
	if _, err := mongostore.Open(ctx, mongostore.Options{URI: m.uri, Database: m.db, Portal: true}); err == nil {
		t.Fatal("the portal opened a half-restored database")
	}
	if err := m.restore(moved); err != nil {
		t.Fatal(err)
	}
	if got := m.users(); got != "keny" {
		t.Errorf("users = %s", got)
	}
}
