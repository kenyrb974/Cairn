package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// box is a machine whose programs are files that hold their version.
type box struct {
	t        *testing.T
	unit     *Unit
	on       map[string]bool
	restarts map[string]int
	broken   map[string]bool // by version: the console never answers
	loops    map[string]bool // by version: stops as soon as it starts
	schema   int             // of the database
	knows    map[string]int  // schema of each version
	noBackup bool
	badWord  bool // the password of the backup is wrong
	calls    []string
	envFile  string
}

func (b *box) version() string {
	raw, err := os.ReadFile(b.unit.Program)
	if err != nil {
		b.t.Fatal(err)
	}
	return string(raw)
}

func (b *box) Unit(_ context.Context, name string) (*Unit, error) {
	if name != "cairn" {
		return nil, nil
	}
	return b.unit, nil
}

func (b *box) Start(_ context.Context, name string) error {
	b.calls = append(b.calls, "start "+name+" "+b.version())
	b.on[name] = true
	if name == "cairn" {
		b.schema = max(b.schema, b.knows[b.version()])
	}
	return nil
}

func (b *box) Stop(_ context.Context, name string) error {
	b.calls = append(b.calls, "stop "+name)
	b.on[name] = false
	return nil
}

func (b *box) Active(_ context.Context, name string) (bool, int, error) {
	if b.on[name] && b.loops[b.version()] {
		b.restarts[name]++
	}
	return b.on[name], b.restarts[name], nil
}

func (b *box) Ready(context.Context, *Unit) error {
	if b.broken[b.version()] {
		return errors.New("503")
	}
	return nil
}

func (b *box) Logs(context.Context, string, time.Time) string { return "the last lines" }

func (b *box) Run(_ context.Context, _ *Unit, c Command) error {
	raw, err := os.ReadFile(c.Program)
	if err != nil {
		return err
	}
	v := string(raw)
	switch what := strings.Join(c.Args, " "); {
	case what == "version":
		fmt.Fprintln(c.Out, "cairn "+v)
	case strings.HasPrefix(what, "selfbackup create"):
		b.calls = append(b.calls, "backup "+v)
		if b.on["cairn"] {
			b.t.Error("backup while the console runs")
		}
		if b.noBackup {
			fmt.Fprintln(c.Err, "nothing was typed")
			return errors.New("exit status 1")
		}
		fmt.Fprint(c.Out, "Sauvegarde cairn-20270101-033000.cairnbak, relue et complète : 4 documents, 1 fichier(s)\nDossier : /var/lib/cairn/backups\n")
	case strings.HasPrefix(what, "user list"):
		if b.schema > b.knows[v] {
			fmt.Fprintln(c.Err, "cairn: this database was "+newerData+": update Cairn")
			return errors.New("exit status 1")
		}
	case strings.HasPrefix(what, "selfbackup restore"):
		b.calls = append(b.calls, "restore "+v+" "+c.Args[len(c.Args)-1])
		if b.badWord {
			return errors.New("exit status 1")
		}
		b.schema, b.envFile = b.knows[v], c.EnvFile
	default:
		b.t.Errorf("unexpected: %s", what)
	}
	return nil
}

func setup(t *testing.T) (*box, *Updater, string) {
	dir := t.TempDir()
	b := &box{t: t, on: map[string]bool{"cairn": true, "cairn-portal": true}, restarts: map[string]int{}, schema: 1, knows: map[string]int{"v1": 1, "v2": 1, "v3": 2},
		unit: &Unit{Name: "cairn", Program: filepath.Join(dir, "bin", "cairn"), Args: []string{"web", "-config", "/etc/cairn/cairn.json"}}}
	for name, v := range map[string]string{"bin/cairn": "v1", "v2": "v2", "v3": "v3"} {
		p := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(v), 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	keep := filepath.Join(dir, "keep")
	if err := os.Mkdir(keep, 0o755); err != nil {
		t.Fatal(err)
	}
	return b, &Updater{Machine: b, Console: "cairn", Portal: "cairn-portal", Dir: keep, Say: t.Logf, Wait: 50 * time.Millisecond, Pause: time.Millisecond, Now: time.Now}, dir
}

func apply(t *testing.T, b *box, u *Updater, program, to string, back Back) (Record, error) {
	t.Helper()
	staged, v, err := u.Stage(t.Context(), b.unit, program)
	if err != nil || v != to {
		t.Fatal(v, err)
	}
	r, err := u.Apply(t.Context(), b.unit, staged, "v1", to, "dana", back)
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(b.unit.Program), ".cairn-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	return r, err
}

func (b *box) expect(version string, calls ...string) {
	b.t.Helper()
	if v := b.version(); v != version {
		b.t.Errorf("%s in service, want %s", v, version)
	}
	if !slices.Equal(b.calls, calls) {
		b.t.Errorf("calls %q\n want %q", b.calls, calls)
	}
}

func TestApply(t *testing.T) {
	b, u, dir := setup(t)
	r, err := apply(t, b, u, filepath.Join(dir, "v2"), "v2", Back{})
	if err != nil || r.Backup != "/var/lib/cairn/backups/cairn-20270101-033000.cairnbak" {
		t.Fatalf("%+v, %v", r, err)
	}
	b.expect("v2", "stop cairn-portal", "stop cairn", "backup v1", "start cairn v2", "start cairn-portal v2")

	// Later, by hand.
	b.calls = nil
	last, err := u.Last()
	if err != nil || last == nil || last.From != "v1" || last.Undone {
		t.Fatalf("%+v, %v", last, err)
	}
	if r, err := u.Rollback(t.Context(), b.unit, *last, Back{}); err != nil || !r.Undone {
		t.Fatalf("%+v, %v", r, err)
	}
	b.expect("v1", "stop cairn-portal", "stop cairn", "start cairn v1", "start cairn-portal v1")
	if last, _ := u.Last(); !last.Undone {
		t.Error("it could be undone twice")
	}
}

func TestApplyWithoutPortal(t *testing.T) {
	b, u, dir := setup(t)
	b.on["cairn-portal"] = false
	if _, err := apply(t, b, u, filepath.Join(dir, "v2"), "v2", Back{}); err != nil {
		t.Fatal(err)
	}
	b.expect("v2", "stop cairn", "backup v1", "start cairn v2")
}

func TestNoBackupNoUpdate(t *testing.T) {
	b, u, dir := setup(t)
	b.noBackup = true
	if _, err := apply(t, b, u, filepath.Join(dir, "v2"), "v2", Back{}); err == nil || errors.Is(err, ErrUndone) {
		t.Fatal(err)
	}
	b.expect("v1", "stop cairn-portal", "stop cairn", "backup v1", "start cairn v1", "start cairn-portal v1")
	if last, _ := u.Last(); last != nil {
		t.Errorf("recorded: %+v", last)
	}
}

func TestNewVersionFails(t *testing.T) {
	for what, set := range map[string]func(*box){
		"no answer":      func(b *box) { b.broken = map[string]bool{"v2": true} },
		"stops at start": func(b *box) { b.loops = map[string]bool{"v2": true} },
	} {
		t.Run(what, func(t *testing.T) {
			b, u, dir := setup(t)
			set(b)
			if _, err := apply(t, b, u, filepath.Join(dir, "v2"), "v2", Back{}); !errors.Is(err, ErrUndone) {
				t.Fatal(err)
			}
			b.expect("v1", "stop cairn-portal", "stop cairn", "backup v1", "start cairn v2",
				"stop cairn-portal", "stop cairn", "start cairn v1", "start cairn-portal v1")
		})
	}
}

// v3 changes the database, then fails: v1 needs the backup, and the backup
// its password.
func TestNewVersionFailsAfterMigration(t *testing.T) {
	b, u, dir := setup(t)
	b.broken = map[string]bool{"v3": true}
	_, err := apply(t, b, u, filepath.Join(dir, "v3"), "v3", Back{})
	if !errors.Is(err, ErrNeedsData) || errors.Is(err, ErrUndone) {
		t.Fatal(err)
	}
	if b.on["cairn"] || b.on["cairn-portal"] {
		t.Error("something runs on data it cannot read")
	}
	b.calls = nil
	last, err := u.Last()
	if err != nil || last.Undone {
		t.Fatalf("%+v, %v", last, err)
	}
	// The portal, stopped by the update, comes back too.
	if _, err := u.Rollback(t.Context(), b.unit, *last, Back{In: strings.NewReader("password\ncairn\n"), EnvFile: "/root/restore.env"}); err != nil {
		t.Fatal(err)
	}
	b.expect("v1", "stop cairn-portal", "stop cairn", "restore v1 /var/lib/cairn/backups/cairn-20270101-033000.cairnbak", "start cairn v1", "start cairn-portal v1")
	if b.envFile != "/root/restore.env" {
		t.Errorf("account of the restore: %q", b.envFile)
	}
}

// A console that cannot be checked before cannot be checked after.
func TestUnreachableConsoleStopsNothing(t *testing.T) {
	b, u, dir := setup(t)
	b.broken = map[string]bool{"v1": true}
	if _, err := apply(t, b, u, filepath.Join(dir, "v2"), "v2", Back{}); err == nil || errors.Is(err, ErrUndone) {
		t.Fatal(err)
	}
	b.expect("v1")
}

func TestDeployFiles(t *testing.T) {
	_, u, _ := setup(t)
	put := func(version, text string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(u.deploy(unpacked), 0o755), os.WriteFile(filepath.Join(u.deploy(unpacked), "x.js"), []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
		if _, err := u.KeepDeploy(version); err != nil {
			t.Fatal(err)
		}
	}
	put("v1", "a")
	put("v2", "a")
	put("v3", "b")
	put("v3", "c") // tried again
	if !u.SameDeploy("x.js", "v1", "v2") || u.SameDeploy("x.js", "v2", "v3") || u.SameDeploy("x.js", "v0", "v1") {
		t.Error("compared wrong")
	}
	if u.DeployFile("v1", "x.js") == "" || u.DeployFile("v0", "x.js") != "" {
		t.Error("found wrong")
	}
	for _, v := range []string{"", ".", "..", "../v1", "a/b", unpacked} {
		if _, err := u.KeepDeploy(v); err == nil {
			t.Errorf("version %q accepted", v)
		}
	}
}

// What was asked is in the command to run again: without -data, it would
// start the old program on the data of today.
func TestFailedRestoreTellsTheWholeCommand(t *testing.T) {
	b, u, dir := setup(t)
	u.Again = "sudo cairn update rollback"
	r, err := apply(t, b, u, filepath.Join(dir, "v2"), "v2", Back{})
	if err != nil {
		t.Fatal(err)
	}
	b.badWord = true
	_, err = u.Rollback(t.Context(), b.unit, r, Back{Data: true, In: strings.NewReader("wrong\n"), EnvFile: "/root/restore.env"})
	if err == nil || !strings.HasSuffix(err.Error(), "sudo cairn update rollback -data -restore-env /root/restore.env") {
		t.Errorf("%v", err)
	}
	if b.on["cairn"] {
		t.Error("the console runs without the data asked for")
	}
	// The new version changed the database: the backup is needed, asked or not.
	b.schema = 2
	if _, err = u.Rollback(t.Context(), b.unit, r, Back{In: strings.NewReader("wrong\n")}); err == nil || !strings.HasSuffix(err.Error(), "sudo cairn update rollback -data") {
		t.Errorf("%v", err)
	}
}

func TestStageRefusesAnotherProgram(t *testing.T) {
	b, u, dir := setup(t)
	if _, _, err := u.Stage(t.Context(), b.unit, filepath.Join(dir, "missing")); err == nil {
		t.Error("nothing to stage")
	}
	b.expect("v1")
}

func TestParseUnit(t *testing.T) {
	u, err := parseUnit("cairn", `ExecStart={ path=/usr/local/bin/cairn ; argv[]=/usr/local/bin/cairn web -listen 127.0.0.1:9000 -tls-proxy --config=/etc/cairn/c.json -finance /etc/cairn/finance.json ; ignore_errors=no ; start_time=[n/a] ; pid=0 }
Environment=CAIRN_WEB_REFRESH=15m "A=b c"
EnvironmentFiles=/etc/cairn/cairn.env (ignore_errors=no)
EnvironmentFiles=/etc/cairn/more.env (ignore_errors=yes)
WorkingDirectory=/etc/cairn
User=cairn
Group=cairn
LoadState=loaded
`)
	want := &Unit{Name: "cairn", Program: "/usr/local/bin/cairn", User: "cairn", Group: "cairn", WorkDir: "/etc/cairn", Env: `CAIRN_WEB_REFRESH=15m "A=b c"`,
		Args:     []string{"web", "-listen", "127.0.0.1:9000", "-tls-proxy", "--config=/etc/cairn/c.json", "-finance", "/etc/cairn/finance.json"},
		EnvFiles: []string{"/etc/cairn/cairn.env", "-/etc/cairn/more.env"}}
	if err != nil || !reflect.DeepEqual(u, want) {
		t.Fatalf("%+v, %v", u, err)
	}
	if got := u.files(); !slices.Equal(got, []string{"-config", "/etc/cairn/c.json", "-finance", "/etc/cairn/finance.json"}) {
		t.Errorf("files: %q", got)
	}
	if at, _, err := u.address(); at != "http://127.0.0.1:9000" || err != nil {
		t.Errorf("address: %s, %v", at, err)
	}
	u.Args = []string{"web", "-listen", ":8080"}
	if at, _, _ := u.address(); at != "http://127.0.0.1:8080" {
		t.Errorf("address: %s", at)
	}
	if u, err := parseUnit("x", "LoadState=not-found\n"); u != nil || err != nil {
		t.Errorf("missing: %+v, %v", u, err)
	}
	if _, err := parseUnit("x", "LoadState=loaded\n"); err == nil {
		t.Error("a unit without a program")
	}
}

func archive(t *testing.T, files ...string) ([]byte, string) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, f := range files {
		if err := w.WriteHeader(&tar.Header{Name: f, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(f))}); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, f)
	}
	if err := errors.Join(w.Close(), z.Close()); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b.Bytes())
	return b.Bytes(), hex.EncodeToString(sum[:])
}

func TestUnpack(t *testing.T) {
	dir := t.TempDir()
	raw, sum := archive(t, "cairn_v2/cairn", "cairn_v2/README.md", "cairn_v2/deploy/systemd/cairn.service", "cairn_v2/deploy/../../../evil", "cairn_v2/../evil")
	p, err := Unpack(bytes.NewReader(raw), sum, dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "cairn_v2/cairn" {
		t.Errorf("program: %q", b)
	}
	var got []string
	_ = filepath.Walk(filepath.Dir(dir), func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			got = append(got, filepath.ToSlash(rel))
		}
		return nil
	})
	if !slices.Equal(got, []string{"deploy/next/systemd/cairn.service", "next"}) {
		t.Errorf("written: %q", got)
	}

	if _, err := Unpack(bytes.NewReader(raw), strings.Repeat("0", 64), t.TempDir()); err == nil {
		t.Error("another archive taken")
	}
	raw, sum = archive(t, "cairn_v2/README.md")
	if _, err := Unpack(bytes.NewReader(raw), sum, t.TempDir()); err == nil {
		t.Error("no program, no error")
	}
}
