package extension

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension/sandbox"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/turn"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

var probeBinary []byte

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == sandbox.LaunchArg {
		sandbox.Launch(os.Args[2:])
	}
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "probe")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		bin := os.Getenv("CAIRN_TEST_PROBE") // already built, to run the tests without Go
		if bin == "" {
			bin = filepath.Join(dir, "probe.exe")
			cmd := exec.Command("go", "build", "-o", bin, "./testdata/probe")
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
			if out, err := cmd.CombinedOutput(); err != nil {
				fmt.Fprintf(os.Stderr, "probe: %v\n%s", err, out)
				return 1
			}
		}
		if probeBinary, err = os.ReadFile(bin); err != nil {
			panic(err)
		}
		return m.Run()
	}())
}

type file struct {
	name string
	body []byte
	typ  byte
	link string
}

func archiveOf(t testing.TB, files ...file) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	tw := tar.NewWriter(zw)
	for _, f := range files {
		typ := f.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: f.name, Mode: 0o4777, Size: int64(len(f.body)), Typeflag: typ, Linkname: f.link}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(f.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const probeID = "org.cairn.probe"

func probeManifest(edit ...func(*Manifest)) *Manifest {
	m := &Manifest{ManifestVersion: 1, ID: probeID, Name: "Probe", Description: "Test extension", Version: "1.0.0", Author: "Cairn", License: "Apache-2.0",
		Compatibility: Compatibility{APIVersion: "v1"},
		Runtime:       Runtime{Type: "process", Protocol: "jsonrpc-stdio", Commands: map[string]string{runtime.GOOS + "/" + runtime.GOARCH: "bin/probe.exe"}},
		Permissions:   []string{PermInfra, PermPage},
		UI:            &UI{Menu: "Probe"},
	}
	for _, f := range edit {
		f(m)
	}
	return m
}

func manifestJSON(t testing.TB, m *Manifest) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func probeArchive(t testing.TB, mode string, edit ...func(*Manifest)) []byte {
	return archiveOf(t, file{name: ManifestFile, body: manifestJSON(t, probeManifest(edit...))},
		file{name: "bin/probe.exe", body: probeBinary}, file{name: "mode", body: []byte(mode)})
}

func version(v string) func(*Manifest) { return func(m *Manifest) { m.Version = v } }

func id(v string) func(*Manifest) { return func(m *Manifest) { m.ID = v } }

func perms(p ...string) func(*Manifest) {
	return func(m *Manifest) {
		m.Permissions = append([]string{PermPage}, p...)
	}
}

type bench struct {
	t   *testing.T
	st  *memory.Store
	a   *Admin
	sup *Supervisor
	// stop ends the supervisor, like Cairn stopping, and waits.
	stop  func()
	ahead atomic.Int64 // of the clock of the supervisor
	still atomic.Pointer[time.Time]
}

// patience is how long a test waits for what must happen. Only a failure
// takes that long.
const patience = time.Minute

// fast shortens what Cairn waits for between two looks, never what it leaves
// to an extension: on a busy machine, a healthy one would be stopped for being
// late. A test about a limit shortens that one, for itself.
var fast = Timing{Poll: 20 * time.Millisecond, Start: 30 * time.Second, Stop: 5 * time.Second, Health: 100 * time.Millisecond, HealthTimeout: 5 * time.Second,
	Watch: 50 * time.Millisecond, Trial: 300 * time.Millisecond, Backoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond, FailureWindow: time.Minute, MaxFailures: 3,
	CPUWindow: time.Minute, Call: 30 * time.Second, Portal: 20 * time.Millisecond, PortalEvery: time.Minute, Entries: 10 * time.Millisecond, Source: 50 * time.Millisecond}

// newBench prepares an administrator and, unless the machine cannot run
// extensions safely, a supervisor.
func newBench(t *testing.T, timing Timing) *bench {
	t.Helper()
	st := memory.New()
	dir := t.TempDir()
	b := &bench{t: t, st: st}
	box := &secret.Box{Env: strings.Repeat("k", 40)}
	b.a = &Admin{Store: st, Dir: filepath.Join(dir, "ext"), Version: "0.3.0", Secrets: box}
	b.stop = func() {}
	b.boot(timing)
	t.Cleanup(func() { b.stop() })
	return b
}

func (b *bench) now() time.Time {
	if at := b.still.Load(); at != nil {
		return *at
	}
	return time.Now().Add(time.Duration(b.ahead.Load()))
}

// freeze stops the clock of the supervisor. A limit of so many a second never
// shows on a machine that asks slower than that.
func (b *bench) freeze() {
	at := b.now()
	b.still.Store(&at)
}

func (b *bench) boot(timing Timing) {
	b.sup = &Supervisor{Store: b.st, Dir: b.a.Dir, Version: "0.3.0", Secrets: b.a.Secrets, Zone: "Europe/Paris", Timing: timing, Logf: b.t.Logf,
		Portal:    b.st,
		Transfers: func(context.Context) (protocol.Transfers, error) { return tryTransfers(tryInventory(time.Now())), nil },
		Now:       b.now}
	b.a.Wake, b.a.Cut = b.sup.Wake, b.sup.Cut
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	q := &jobs.Runner{Store: b.st, Keys: &turn.Keys{}, Limits: JobPools, Now: time.Now, Logf: b.t.Logf}
	b.sup.RegisterJobs(q)
	go func() {
		defer close(done)
		var all sync.WaitGroup
		all.Go(func() { q.Loop(ctx) })
		b.sup.Run(ctx)
		all.Wait()
	}()
	b.stop = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(patience):
			b.t.Fatal("the supervisor does not stop")
		}
	}
}

// needSandbox skips where extensions cannot run at all.
func needSandbox(t *testing.T) {
	t.Helper()
	if _, err := sandbox.Check(); err != nil {
		if os.Getenv("CAIRN_TEST_SANDBOX") == "required" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
}

func (b *bench) install(raw []byte) *Installed {
	b.t.Helper()
	in, err := b.a.Install(b.t.Context(), "keny", Offer{Archive: bytes.NewReader(raw), Source: "test", AllowUnsigned: true})
	if err != nil {
		b.t.Fatal(err)
	}
	return in
}

func (b *bench) enable(id string) {
	b.t.Helper()
	e, err := b.st.ExtensionByID(b.t.Context(), id)
	if err != nil {
		b.t.Fatal(err)
	}
	m, err := ManifestOf(e, e.Version)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := b.a.Enable(b.t.Context(), "keny", id, e.Version, m.Permissions); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) status(id string) store.ExtensionStatus {
	all, err := b.st.ExtensionStatuses(context.Background())
	if err != nil {
		b.t.Fatal(err)
	}
	return all[id]
}

func (b *bench) wait(id, what string, ok func(store.ExtensionStatus) bool) store.ExtensionStatus {
	b.t.Helper()
	deadline := time.Now().Add(patience)
	for {
		st := b.status(id)
		if ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			log, _ := ReadLog(b.a.Dir, id, 20)
			b.t.Fatalf("%s: waiting for %s, still %s %q\n%s", id, what, st.State, st.Detail, strings.Join(log, "\n"))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (b *bench) waitState(id string, states ...string) store.ExtensionStatus {
	b.t.Helper()
	return b.wait(id, strings.Join(states, " or "), func(st store.ExtensionStatus) bool { return slices.Contains(states, st.State) })
}

func (b *bench) waitVersion(id, v string) {
	b.t.Helper()
	b.wait(id, "version "+v, func(st store.ExtensionStatus) bool { return st.State == StateRunning && st.Version == v })
}

// running installs and starts a probe.
func (b *bench) running(mode string, edit ...func(*Manifest)) string {
	b.t.Helper()
	in := b.install(probeArchive(b.t, mode, edit...))
	b.enable(in.Extension.ID)
	b.waitState(in.Extension.ID, StateRunning)
	return in.Extension.ID
}

// ask runs a command of the probe and returns its text.
func (b *bench) ask(id, cmd, arg string) string {
	b.t.Helper()
	return b.askWith(id, cmd, map[string]string{"arg": arg})
}

func (b *bench) askWith(id, cmd string, q map[string]string) string {
	b.t.Helper()
	v, err := b.sup.Page(b.t.Context(), id, protocol.PageParams{Path: cmd, Query: q})
	if err != nil {
		b.t.Fatalf("%s %v: %v", cmd, q, err)
	}
	return v.Blocks[0].Text
}

func sampleInventory(at time.Time) *core.Inventory {
	ref := func(sys, inst, id string) core.SourceRef { return core.SourceRef{System: sys, Instance: inst, ID: id} }
	return &core.Inventory{CollectedAt: at,
		Sources:   []core.SourceInfo{{Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: true}, {Name: "main", System: "clientxcms", Kind: core.KindBilling, OK: true}},
		Servers:   []core.Server{{Ref: ref("pterodactyl", "eu", "1"), Name: "alpha", OwnerEmail: "alice@example.net"}},
		Nodes:     []core.Node{{Ref: ref("pterodactyl", "eu", "1"), Name: "node1", Status: "online"}},
		Customers: []core.Customer{{Ref: ref("clientxcms", "main", "7"), Name: "Alice", Email: "alice@example.net"}},
		Services:  []core.Service{{Ref: ref("clientxcms", "main", "101"), CustomerEmail: "alice@example.net", Status: core.StatusActive}},
	}
}
