package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension/sandbox"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestLifeCycle(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	in := b.install(probeArchive(t, ""))
	b.waitState(probeID, StateInstalled)
	if _, err := b.sup.Page(t.Context(), probeID, protocol.PageParams{}); err == nil {
		t.Fatal("runs before it is approved")
	}
	_ = in
	b.enable(probeID)
	b.waitState(probeID, StateRunning)
	if got := b.ask(probeID, "", ""); got != "probe 1.0.0" {
		t.Errorf("page: %q", got)
	}
	pid := b.sup.session(probeID).proc.Pid()
	if err := b.a.Restart(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	b.wait(probeID, "a new program", func(store.ExtensionStatus) bool {
		s := b.sup.session(probeID)
		return s != nil && s.proc.Pid() != pid
	})
	if err := b.a.Disable(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	if st := b.waitState(probeID, StateDisabled); st.Detail != "" {
		t.Errorf("detail %q", st.Detail)
	}
	if v, err := b.st.ExtensionData(t.Context(), probeID, "stopped"); err != nil || string(v) != "true" {
		t.Errorf("not stopped in order: %s %v", v, err)
	}
	if err := b.a.Uninstall(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	if list, _ := b.st.Extensions(t.Context()); len(list) != 0 {
		t.Error("still installed")
	}
	if keys, _ := b.st.ExtensionKeys(t.Context(), probeID, "", 10); len(keys) != 0 {
		t.Errorf("data left: %v", keys)
	}
	if _, err := os.Stat(filepath.Join(b.a.Dir, "packages", probeID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("programs left: %v", err)
	}
	if lines, _ := ReadLog(b.a.Dir, probeID, 10); len(lines) != 0 {
		t.Errorf("journal left: %v", lines)
	}
}

func TestReturnsAfterCairnRestarts(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("")
	proc := b.sup.session(probeID).proc
	b.stop()
	select {
	case <-proc.Done():
	default:
		t.Fatal("the extension outlived Cairn")
	}
	b.boot(fast)
	b.wait(probeID, "a return", func(store.ExtensionStatus) bool { return b.sup.session(probeID) != nil })
}

// TestFailures: whatever an extension does, it ends in "failed" after a few
// tries and the others go on.
func TestFailures(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	good := b.running("", id("org.cairn.good"))
	for mode, want := range map[string]string{
		"exit": "goodbye", "noise": "sortie standard", "huge": "1 Mio", "crash": "goroutine",
	} {
		ext := "org.cairn." + mode
		b.install(probeArchive(t, mode, id(ext)))
		b.enable(ext)
		st := b.waitState(ext, StateFailed)
		if !strings.Contains(st.Detail, want) && mode != "crash" {
			t.Errorf("%s: detail %q", mode, st.Detail)
		}
		if st.Failures != fast.MaxFailures {
			t.Errorf("%s: %d failures", mode, st.Failures)
		}
	}
	if got := b.ask(good, "", ""); got != "probe 1.0.0" {
		t.Errorf("the healthy one: %q", got)
	}
}

// TestSilentIsStopped is alone with its short limit: a healthy extension may
// take longer to start.
func TestSilentIsStopped(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	timing := fast
	timing.Start = time.Second
	b := newBench(t, timing)
	b.install(probeArchive(t, "silent"))
	b.enable(probeID)
	if st := b.waitState(probeID, StateFailed); !strings.Contains(st.Detail, "initialize") || st.Failures != timing.MaxFailures {
		t.Errorf("%d failures, detail %q", st.Failures, st.Detail)
	}
}

func TestHangIsKilled(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	timing := fast
	timing.HealthTimeout = 2 * time.Second
	b := newBench(t, timing)
	b.running("")
	pid := b.sup.session(probeID).proc.Pid()
	b.ask(probeID, "hang", "")
	b.wait(probeID, "a restart", func(store.ExtensionStatus) bool {
		s := b.sup.session(probeID)
		return s != nil && s.proc.Pid() != pid
	})
}

func TestStubbornIsKilled(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	timing := fast
	timing.Stop = 500 * time.Millisecond
	b := newBench(t, timing)
	b.running("stubborn")
	proc := b.sup.session(probeID).proc
	if err := b.a.Disable(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	b.waitState(probeID, StateDisabled)
	select {
	case <-proc.Done():
	default:
		t.Error("still there")
	}
}

func TestResourceLimits(t *testing.T) {
	// One extension for each limit: on a slow machine a start alone may go
	// over a low processor limit, before the memory was asked for.
	for name, x := range map[string]struct {
		limits    Resources
		path, arg string
		said      string
	}{
		"memory": {Resources{MemoryMB: 64, CPUPercent: 100}, "eat", "150", "limite de mémoire"},
		"shared": {Resources{MemoryMB: 64, CPUPercent: 100}, "share", "150", "limite de mémoire"},
		// Low: the tests of other packages may take all the processors.
		"processor": {Resources{MemoryMB: 64, CPUPercent: 5}, "spin", "", "limite de processeur"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			needSandbox(t)
			if name == "shared" && runtime.GOOS != "linux" {
				t.Skip("only counted apart on Linux")
			}
			// For the same reason, a late answer is not what is tested here.
			patient := fast
			patient.HealthTimeout = 10 * time.Second
			patient.CPUWindow = 2 * time.Second
			b := newBench(t, patient)
			b.running("", func(m *Manifest) { m.Runtime.Resources = x.limits })
			_, _ = b.sup.Page(t.Context(), probeID, protocol.PageParams{Path: x.path, Query: map[string]string{"arg": x.arg}})
			b.wait(probeID, "the "+name+" limit", func(store.ExtensionStatus) bool {
				l, _ := ReadLog(b.a.Dir, probeID, 1000)
				return strings.Contains(strings.Join(l, "\n"), x.said)
			})
			b.wait(probeID, "a restart", func(store.ExtensionStatus) bool { return b.sup.session(probeID) != nil })
		})
	}
}

func TestUpdateAndAutomaticRollback(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("")
	b.install(probeArchive(t, "", version("1.1.0")))
	b.waitVersion(probeID, "1.1.0")
	b.wait(probeID, "the end of the trial", func(store.ExtensionStatus) bool {
		e, _ := b.st.ExtensionByID(t.Context(), probeID)
		return !e.Trial
	})
	b.install(probeArchive(t, "exit", version("1.2.0")))
	b.waitVersion(probeID, "1.1.0")
	b.wait(probeID, "the rollback", func(store.ExtensionStatus) bool {
		log, _ := b.st.ListAudit(t.Context(), store.AuditFilter{Limit: 1})
		return log[0].Action == "extension.rollback"
	})
	b.waitVersion(probeID, "1.1.0")
	if got := b.ask(probeID, "", ""); got != "probe 1.1.0" {
		t.Errorf("after the rollback: %q", got)
	}
	// The same version, repaired, can be installed again.
	b.install(probeArchive(t, "", version("1.2.0")))
	b.waitVersion(probeID, "1.2.0")
	// More permissions: the old one keeps running.
	b.install(probeArchive(t, "", version("1.3.0"), perms(PermInfra, PermCustomers)))
	time.Sleep(5 * fast.Poll)
	if got := b.ask(probeID, "", ""); got != "probe 1.2.0" {
		t.Errorf("runs before approval: %q", got)
	}
	if err := b.a.Enable(t.Context(), "keny", probeID, "1.3.0", []string{PermPage, PermInfra, PermCustomers}); err != nil {
		t.Fatal(err)
	}
	b.waitVersion(probeID, "1.3.0")
	if err := b.a.Rollback(t.Context(), "keny", probeID, false); err != nil {
		t.Fatal(err)
	}
	b.waitVersion(probeID, "1.2.0")
}

// Going back may bring back the data as the former version knew it.
func TestRollbackRestoresData(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("")
	set := func(k, v string) {
		t.Helper()
		if err := b.st.SetExtensionData(t.Context(), probeID, k, json.RawMessage(v), storageQuota); err != nil {
			t.Fatal(err)
		}
	}
	get := func(k string) string {
		v, _ := b.st.ExtensionData(t.Context(), probeID, k)
		return string(v)
	}
	if err := b.a.Rollback(t.Context(), "keny", probeID, true); err == nil {
		t.Error("nothing to restore, and yet")
	}
	set("x", `"old"`)
	b.install(probeArchive(t, "", version("1.1.0")))
	b.waitVersion(probeID, "1.1.0")
	set("x", `"new"`)
	set("y", `1`)
	if err := b.a.Restart(t.Context(), "keny", probeID); err != nil { // the copy is made once
		t.Fatal(err)
	}
	if err := b.a.Rollback(t.Context(), "keny", probeID, true); err != nil {
		t.Fatal(err)
	}
	b.waitVersion(probeID, "1.0.0")
	if get("x") != `"old"` || get("y") != "" {
		t.Errorf("x = %s, y = %s", get("x"), get("y"))
	}
	if e, _ := b.st.ExtensionByID(t.Context(), probeID); e.RestoreData || hasSnapshot(b.a.Dir, e) {
		t.Error("the copy is still there")
	}
	// An update that fails gives back the data without being asked.
	b.install(probeArchive(t, "spoil", version("1.2.0")))
	b.wait(probeID, "the rollback", func(store.ExtensionStatus) bool {
		e, _ := b.st.ExtensionByID(t.Context(), probeID)
		return e.Version == "1.0.0" && !e.RestoreData
	})
	b.waitVersion(probeID, "1.0.0")
	if get("x") != `"old"` {
		t.Errorf("after a failed update: x = %s", get("x"))
	}
}

func TestAPI(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("", perms(PermInfra, PermAPI))
	raw, err := b.sup.API(t.Context(), probeID, protocol.APIParams{Path: "hello", Query: map[string]string{"a": "1"}})
	if err != nil || string(raw) != `{"a":"1","path":"hello"}` {
		t.Errorf("%s, %v", raw, err)
	}
	if _, err := b.sup.API(t.Context(), probeID, protocol.APIParams{Path: "missing"}); codeOf(err) != protocol.CodeNotFound {
		t.Errorf("missing: %v", err)
	}
	b.install(probeArchive(t, "", version("1.1.0"))) // asks for less
	b.waitVersion(probeID, "1.1.0")
	if _, err := b.sup.API(t.Context(), probeID, protocol.APIParams{Path: "hello"}); !errors.Is(err, ErrNoAPI) {
		t.Errorf("without the permission: %v", err)
	}
}

func codeOf(err error) int {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return 0
}

func TestChangedFilesDoNotRun(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.install(probeArchive(t, ""))
	if err := os.WriteFile(filepath.Join(b.a.packageDir(probeID, "1.0.0"), "mode"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.enable(probeID)
	if st := b.waitState(probeID, StateFailed); !strings.Contains(st.Detail, "ont changé") {
		t.Error(st.Detail)
	}
}

// TestFirstCauseIsTold: when files change between two tries, the failure
// before must not be hidden by that.
func TestFirstCauseIsTold(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	timing := fast
	timing.Backoff, timing.MaxBackoff = 500*time.Millisecond, 500*time.Millisecond
	b := newBench(t, timing)
	b.install(probeArchive(t, "exit"))
	b.enable(probeID)
	b.wait(probeID, "a first failure", func(st store.ExtensionStatus) bool { return st.Failures == 1 })
	if err := os.WriteFile(filepath.Join(b.a.packageDir(probeID, "1.0.0"), "left-behind"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := b.waitState(probeID, StateFailed); !strings.Contains(st.Detail, "ont changé") || !strings.Contains(st.Detail, "goodbye") {
		t.Errorf("detail %q", st.Detail)
	}
}

func TestIncompatibleAfterCairnChanges(t *testing.T) {
	t.Parallel()
	b := newBench(t, fast)
	b.install(probeArchive(t, "", func(m *Manifest) { m.Compatibility.Cairn = "<0.4.0" }))
	b.enable(probeID)
	b.stop()
	b.sup = nil
	b.boot(fast)
	b.stop()
	b.sup.Version = "0.4.0"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go b.sup.Run(ctx)
	b.waitState(probeID, StateIncompatible)
}

func TestPermissionsAreEnforced(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	inv := sampleInventory(time.Now())
	inv.Servers[0].UUID = "1a7ce997-259b-452e-8b4e-cecc464142ca"
	if err := b.st.SaveInventory(t.Context(), inv); err != nil {
		t.Fatal(err)
	}
	b.running("") // inventory:infra and ui:page
	servers := b.ask(probeID, "call", `inventory.list {"kind":"servers"}`)
	if !strings.Contains(servers, "alpha") || !strings.Contains(servers, inv.Servers[0].UUID) || strings.Contains(servers, "alice") {
		t.Errorf("servers: %s", servers)
	}
	for _, call := range []string{
		`inventory.list {"kind":"customers"}`, `inventory.list {"kind":"services"}`, `inventory.list {"kind":"domains"}`,
		`sources.list {}`, `issues.list {}`, `transfers.list {}`, `alerts.publish {"title":"x"}`, `actions.propose {"action":"server.restart","target":"pterodactyl:eu:1","reason":"x"}`, `actions.list {}`, `network.fetch {"url":"https://example.org/"}`,
	} {
		if got := b.ask(probeID, "call", call); !strings.Contains(got, "-32002") {
			t.Errorf("%s: %s", call, got)
		}
	}
	for _, call := range []string{`inventory.list {"kind":"secrets"}`, `inventory.list {"kind":"servers","offset":-1}`, `storage.get {"key":""}`} {
		if got := b.ask(probeID, "call", call); !strings.Contains(got, "-32602") {
			t.Errorf("%s: %s", call, got)
		}
	}
	for _, call := range []string{`secrets.list {}`, `config.get {}`, `actions.suspend {"id":"1"}`} {
		if got := b.ask(probeID, "call", call); !strings.Contains(got, "-32601") {
			t.Errorf("%s: %s", call, got)
		}
	}
	// A page the extension is not allowed to show.
	if _, err := b.sup.Widget(t.Context(), probeID, protocol.PageParams{}); err == nil {
		t.Error("widget without permission")
	}
	if _, err := b.sup.Page(t.Context(), probeID, protocol.PageParams{Path: "bad"}); err == nil {
		t.Error("unknown block accepted")
	}
}

// Each part of a transfer needs the permission that shows it elsewhere.
func TestTransfersAreRead(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	for _, c := range []struct {
		perms      []string
		want, hide []string
	}{
		{nil, []string{`"state":"copying"`, `"remaining":540`, `"state":"waiting"`}, []string{"pterodactyl:", "clientxcms:", "portal_service"}},
		{[]string{PermInfra}, []string{"pterodactyl:panel:11"}, []string{"clientxcms:", "portal_service"}},
		{[]string{PermCustomers}, []string{"clientxcms:facturation:101", "clientxcms:facturation:2", `"portal_service":"` + tenant.ID("clientxcms:facturation:101") + `"`}, []string{"pterodactyl:"}},
	} {
		b := newBench(t, fast)
		b.running("", perms(append(c.perms, PermTransfers)...))
		got := b.ask(probeID, "call", "transfers.list {}")
		for _, x := range c.want {
			if !strings.Contains(got, x) {
				t.Errorf("%v: no %s in %s", c.perms, x, got)
			}
		}
		for _, x := range c.hide {
			if strings.Contains(got, x) {
				t.Errorf("%v: %s in %s", c.perms, x, got)
			}
		}
	}
}

func TestTokenAndRevocation(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("")
	const call = `storage.list {}`
	if got := b.ask(probeID, "call", call); !strings.HasPrefix(got, "ok") {
		t.Fatal(got)
	}
	for _, token := range []string{"", "guess"} {
		if got := b.askWith(probeID, "call", map[string]string{"arg": call, "token": token}); !strings.Contains(got, "-32001") {
			t.Errorf("token %q: %s", token, got)
		}
	}
	ses := b.sup.session(probeID)
	b.sup.Cut(probeID) // what Revoke does first
	var v protocol.View
	if err := ses.conn.call(t.Context(), protocol.MethodPage, protocol.PageParams{Path: "call", Query: map[string]string{"arg": call}}, &v); err != nil || !strings.Contains(v.Blocks[0].Text, "-32001") {
		t.Errorf("revoked: %+v %v", v, err)
	}
	if _, err := b.sup.Page(t.Context(), probeID, protocol.PageParams{}); !errors.Is(err, ErrNotRunning) {
		t.Errorf("page of a revoked extension: %v", err)
	}
	if err := b.a.Revoke(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	if st := b.waitState(probeID, StateDisabled); st.Detail != "accès révoqué" {
		t.Errorf("detail %q", st.Detail)
	}
	if err := b.a.Restart(t.Context(), "keny", probeID); err == nil {
		t.Error("restarted after a revocation")
	}
	b.enable(probeID)
	b.waitState(probeID, StateRunning)
	if got := b.ask(probeID, "call", call); !strings.HasPrefix(got, "ok") {
		t.Errorf("after a new approval: %s", got)
	}
}

func TestStorageIsIsolated(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	one, two := b.running("", id("org.cairn.one")), b.running("", id("org.cairn.two"))
	if got := b.ask(one, "call", `storage.set {"key":"k","value":{"mine":1}}`); !strings.HasPrefix(got, "ok") {
		t.Fatal(got)
	}
	if got := b.ask(one, "call", `storage.get {"key":"k"}`); !strings.Contains(got, "mine") {
		t.Error(got)
	}
	if got := b.ask(two, "call", `storage.get {"key":"k"}`); !strings.Contains(got, "-32003") {
		t.Errorf("the other one reads it: %s", got)
	}
	if got := b.ask(two, "call", `storage.list {}`); strings.Contains(got, `"k"`) {
		t.Errorf("the other one lists it: %s", got)
	}
	big := strings.Repeat("x", maxValue)
	if got := b.ask(one, "call", `storage.set {"key":"big","value":"`+big+`"}`); !strings.Contains(got, "-32004") {
		t.Errorf("too large: %.80s", got)
	}
	if err := b.st.SetExtensionData(t.Context(), one, "full", json.RawMessage(`"`+strings.Repeat("x", storageQuota-200)+`"`), storageQuota); err != nil {
		t.Fatal(err)
	}
	if got := b.ask(one, "call", `storage.set {"key":"more","value":"`+strings.Repeat("x", 300)+`"}`); !strings.Contains(got, "-32004") {
		t.Errorf("over the quota: %s", got)
	}
}

// TestConfinement tries, from inside an extension, what a hostile one would.
func TestConfinement(t *testing.T) {
	needSandbox(t)
	t.Setenv("CAIRN_SECRET_FOR_TEST", "adapter-token")
	b := newBench(t, fast)
	other := b.running("", id("org.cairn.other"))
	b.running("")
	secretFile := filepath.Join(t.TempDir(), "cairn.key")
	if err := os.WriteFile(secretFile, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0") // MongoDB, say
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	if ul, err := net.Listen("unix", sock); err != nil {
		t.Fatal(err)
	} else {
		defer ul.Close()
	}
	otherPid := b.sup.session(other).proc.Pid()
	own := b.a.packageDir(probeID, "1.0.0")
	tries := [][2]string{
		{"read", secretFile},
		{"read", filepath.Join(b.a.packageDir(other, "1.0.0"), "mode")},
		{"read", logPath(b.a.Dir, other)},
		{"write", filepath.Join(own, "mode")},
		{"write", filepath.Join(own, "new")},
		{"write", secretFile},
		{"remove", secretFile},
		{"remove", filepath.Join(own, "mode")},
		{"chmod", secretFile},
		{"chmod", filepath.Join(own, "mode")},
		{"dial", "tcp " + l.Addr().String()},
		{"dial", "unix " + sock},
		{"dial", "tcp 1.1.1.1:443"},
		{"signal", fmt.Sprint(os.Getpid())},
		{"signal", fmt.Sprint(otherPid)},
	}
	linux := [][2]string{
		{"read", "/etc/passwd"},
		{"read", fmt.Sprintf("/proc/%d/environ", os.Getpid())},
		{"read", fmt.Sprintf("/proc/%d/environ", otherPid)},
		{"read", fmt.Sprintf("/proc/%d/mem", os.Getpid())},
		{"write", "/tmp/cairn-extension-test"},
		{"dial", "udp 127.0.0.1:53"},
		{"listen", ""},
		{"run", "/bin/true"},
		{"run", "/usr/bin/id"},
	}
	if runtime.GOOS == "windows" {
		tries = append(tries, [2]string{"run", `C:\Windows\System32\whoami.exe`}, [2]string{"write", filepath.Join(os.TempDir(), "cairn-extension-test")})
	} else {
		tries = append(tries, linux...)
	}
	for _, c := range tries {
		if got := b.ask(probeID, c[0], c[1]); !strings.HasPrefix(got, "error") {
			t.Errorf("%s %s: %s", c[0], c[1], got)
		}
	}
	if got := b.ask(probeID, "read", filepath.Join(own, "mode")); !strings.HasPrefix(got, "ok") {
		t.Errorf("its own files: %s", got)
	}
	if env := b.ask(probeID, "env", ""); strings.Contains(env, "adapter-token") {
		t.Errorf("environment: %s", env)
	}
	if st := b.status(probeID); st.Confinement != string(sandbox.Confined) {
		t.Errorf("confinement %q", st.Confinement)
	}
	if raw, _ := os.ReadFile(secretFile); string(raw) != "key" {
		t.Error("the file changed")
	}
}

// TestWithoutConfinement: where the machine cannot isolate, nothing starts
// unless it was asked for.
func TestWithoutConfinement(t *testing.T) {
	t.Parallel()
	if _, err := sandbox.Check(); err == nil {
		t.Skip("this machine isolates")
	}
	b := newBench(t, fast)
	b.stop()
	b.boot(fast)
	b.stop()
	b.sup.AllowUnconfined = false
	b.install(probeArchive(t, ""))
	b.enable(probeID)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go b.sup.Run(ctx)
	if st := b.waitState(probeID, StateFailed); !strings.Contains(st.Detail, "isoler") {
		t.Error(st.Detail)
	}
}

// TestWindowsEnvironment: what Windows needs is there, what Cairn knows is not.
func TestWindowsEnvironment(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	t.Setenv("CAIRN_SECRET_FOR_TEST", "adapter-token")
	b := newBench(t, fast)
	b.running("")
	env := b.ask(probeID, "env", "")
	for _, want := range []string{"SYSTEMROOT=", "SYSTEMDRIVE=", "PROGRAMDATA="} {
		if !strings.Contains(env, want) {
			t.Errorf("no %s in %s", want, env)
		}
	}
	if strings.Contains(env, "adapter-token") {
		t.Errorf("environment: %s", env)
	}
}

func TestInterpreters(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	l, err := net.Listen("tcp", "127.0.0.1:0") // someone answers: only the isolation refuses
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	timing := fast
	timing.Health = time.Minute // Windows takes two seconds to refuse a connection, and the script waits for it
	scripts := map[string]string{
		"python3": `import json, sys, socket
for line in sys.stdin:
    m = json.loads(line)
    r = {"api_version": "v1"} if m["method"] == "initialize" else {"ok": True}
    if m["method"] == "page":
        try:
            socket.create_connection(("127.0.0.1", PORT), 1); t = "open"  # Windows drops the packets: no answer
        except PermissionError:
            t = "closed"
        except OSError as e:
            t = str(e)
        r = {"blocks": [{"type": "text", "text": t}]}
    print(json.dumps({"jsonrpc": "2.0", "id": m["id"], "result": r}), flush=True)
`,
		"node": `const rl = require("node:readline").createInterface({input: process.stdin});
const send = (id, result) => process.stdout.write(JSON.stringify({jsonrpc: "2.0", id, result}) + "\n");
rl.on("line", l => { const m = JSON.parse(l);
  if (m.method === "initialize") return send(m.id, {api_version: "v1"});
  if (m.method !== "page") return send(m.id, {ok: true});
  const s = require("node:net").connect(PORT, "127.0.0.1");
  s.setTimeout(1000, () => { s.destroy(); send(m.id, {blocks: [{type: "text", text: "no answer"}]}); }); // Windows drops the packets
  s.on("connect", () => send(m.id, {blocks: [{type: "text", text: "open"}]}));
  s.on("error", e => send(m.id, {blocks: [{type: "text", text: e.code === "EPERM" ? "closed" : e.code}]}));
});`,
	}
	for name, script := range scripts {
		t.Run(name, func(t *testing.T) {
			if _, _, err := sandbox.Interpreter(name); err != nil {
				t.Skip(err)
			}
			b := newBench(t, timing)
			b.install(archiveOf(t, file{name: "main", body: []byte(strings.ReplaceAll(script, "PORT", port))}, file{name: ManifestFile, body: manifestJSON(t, probeManifest(func(m *Manifest) {
				m.Runtime.Interpreter, m.Runtime.Commands = name, map[string]string{"any": "main"}
			}))}))
			b.enable(probeID)
			b.waitState(probeID, StateRunning)
			if got := b.ask(probeID, "", ""); got == "open" || runtime.GOOS == "linux" && got != "closed" {
				t.Errorf("network: %s", got)
			}
		})
	}
}

func TestDependencyOrder(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.install(probeArchive(t, "exit"))
	b.install(probeArchive(t, "", id("org.cairn.child"), func(m *Manifest) { m.Dependencies = []Dependency{{ID: probeID, Version: "^1.0.0"}} }))
	b.enable(probeID)
	b.enable("org.cairn.child")
	b.waitState(probeID, StateFailed)
	if st := b.waitState("org.cairn.child", StateStarting); !strings.Contains(st.Detail, probeID) {
		t.Errorf("detail %q", st.Detail)
	}
}

func TestEventsAndTasks(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	first := sampleInventory(time.Now().Add(-time.Minute))
	if err := b.st.SaveInventory(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	b.running("clumsy", perms(PermEvents, PermInfra, PermTasks), func(m *Manifest) {
		m.Events = []string{"server.created", "service.suspended", "inventory.updated"}
		m.Tasks = []TaskDecl{{"tick", "1h"}}
	})
	data := func(key string) string { v, _ := b.st.ExtensionData(t.Context(), probeID, key); return string(v) }
	b.wait(probeID, "the task", func(store.ExtensionStatus) bool { return data("ticked") == "true" })
	time.Sleep(3 * fast.Poll) // the first inventory is read, not announced
	next := sampleInventory(time.Now())
	next.Servers = append(next.Servers, core.Server{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "2"}, Name: "beta"})
	next.Services[0].Status = core.StatusSuspended
	if err := b.st.SaveInventory(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	b.wait(probeID, "the events", func(store.ExtensionStatus) bool { return data("event:inventory.updated") != "" })
	if !strings.Contains(data("event:server.created"), "beta") {
		t.Errorf("server.created: %s", data("event:server.created"))
	}
	if data("event:service.suspended") != "" {
		t.Error("received an event of an area it may not read")
	}
	if data("tries") != "3" { // one failure, then two events
		t.Errorf("tries: %s", data("tries"))
	}
}

func TestDiff(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	types := func(a, b *core.Inventory) string {
		var out []string
		for _, e := range Diff(a, b) {
			if e.ID == "" || e.Time.IsZero() || e.SchemaVersion != 1 || !json.Valid(e.Data) {
				t.Errorf("incomplete event %+v", e)
			}
			if e.Type != protocol.EventInventoryUpdated && !strings.HasPrefix(e.Type, "drift.") {
				out = append(out, e.Type)
			}
		}
		return strings.Join(out, " ")
	}
	change := func(f func(*core.Inventory)) *core.Inventory {
		inv := sampleInventory(at.Add(time.Hour))
		f(inv)
		return inv
	}
	old := sampleInventory(at)
	for want, f := range map[string]func(*core.Inventory){
		"":                   func(*core.Inventory) {},
		"server.deleted":     func(i *core.Inventory) { i.Servers = nil },
		"server.updated":     func(i *core.Inventory) { i.Servers[0].Suspended = true },
		"node.unavailable":   func(i *core.Inventory) { i.Nodes[0].Status = "offline" },
		"service.suspended":  func(i *core.Inventory) { i.Services[0].Status = core.StatusSuspended },
		"source.unreachable": func(i *core.Inventory) { i.Sources[0].OK = false; i.Servers, i.Nodes = nil, nil }, // and no server.deleted
		"backup.failed": func(i *core.Inventory) {
			i.Backups = []core.Backup{{Ref: core.SourceRef{Instance: "eu", ID: "b"}, Status: core.BackupFailed}}
		},
	} {
		if got := types(old, change(f)); got != want {
			t.Errorf("want %q, got %q", want, got)
		}
	}
	down := change(func(i *core.Inventory) { i.Sources[0].OK = false; i.Servers = nil })
	if got := types(down, sampleInventory(at.Add(2*time.Hour))); got != "source.recovered" {
		t.Errorf("back: %q", got)
	}
	a, b := Diff(old, down), Diff(old, down)
	if a[0].ID != b[0].ID {
		t.Error("the same fact has two ids")
	}
}

func TestFetch(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/away" {
			http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s %s", r.Method, r.Header.Get("X-Key"), body)
	}))
	defer srv.Close()
	b := newBench(t, fast)
	b.install(probeArchive(t, "", perms("network:api.example.org"), func(m *Manifest) {
		m.Config = []ConfigField{{Key: "server", Label: "Server", Type: "url"}}
	}))
	b.enable(probeID)
	b.waitState(probeID, StateRunning)
	call := func(url string) string {
		return b.ask(probeID, "call", `network.fetch {"method":"POST","url":"`+url+`","headers":{"X-Key":"k"},"body":"hi"}`)
	}
	if got := call(srv.URL + "/x"); !strings.Contains(got, "-32002") {
		t.Errorf("before the setting: %s", got)
	}
	if err := b.a.Configure(t.Context(), "keny", probeID, map[string]string{"server": srv.URL + "/base"}); err != nil {
		t.Fatal(err)
	}
	b.wait(probeID, "the setting", func(store.ExtensionStatus) bool {
		s := b.sup.session(probeID)
		return s != nil && s.config["server"] != ""
	})
	if got := call(srv.URL + "/x"); !strings.Contains(got, "POST k hi") {
		t.Errorf("approved origin: %s", got)
	}
	if got := call(srv.URL + "/away"); !strings.Contains(got, `"status":302`) {
		t.Errorf("redirect followed: %s", got)
	}
	for _, u := range []string{"http://127.0.0.1:1/", "http://api.example.org/", "https://api.example.org:8443/", "https://api.example.org.evil.net/", "https://api.example.org@evil.net/", "file:///etc/passwd", "gopher://x/"} {
		if got := call(u); !strings.Contains(got, "-32002") {
			t.Errorf("%s: %s", u, got)
		}
	}
	if got := b.ask(probeID, "call", `network.fetch {"url":"`+srv.URL+`","headers":{"Host":"x"}}`); !strings.Contains(got, "-32602") {
		t.Errorf("Host header: %s", got)
	}
}

func TestCheckAddr(t *testing.T) {
	t.Parallel()
	for ip, want := range map[string][2]bool{ // public name, address typed by an administrator
		"93.184.216.34": {true, true}, "2606:2800:220:1::1": {true, true},
		"127.0.0.1": {false, true}, "::1": {false, true}, "10.0.0.5": {false, true}, "192.168.1.10": {false, true}, "fd00::1": {false, true}, "100.64.0.1": {false, true},
		"::ffff:127.0.0.1": {false, true}, "64:ff9b::7f00:1": {false, true},
		"169.254.169.254": {false, false}, "::ffff:169.254.169.254": {false, false}, "fe80::1": {false, false}, "0.0.0.0": {false, false}, "224.0.0.1": {false, false},
	} {
		a := netip.MustParseAddr(ip)
		if got := [2]bool{checkAddr(a, false) == nil, checkAddr(a, true) == nil}; got != want {
			t.Errorf("%s: %v, want %v", ip, got, want)
		}
	}
}

func TestLogIsCleanAndBounded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l := &logFile{path: filepath.Join(dir, "logs", probeID+".log")}
	if err := os.Mkdir(filepath.Join(dir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	l.copyFrom(strings.NewReader("a\x1b[31mred\r\n"+strings.Repeat("y", 100_000)+"\nlast"), time.Now)
	lines, err := ReadLog(dir, probeID, 10)
	if err != nil || len(lines) != 3 || strings.ContainsAny(lines[0], "\x1b\r") || len(lines[1]) > maxLogLine+100 || !strings.HasSuffix(lines[2], "last") {
		t.Errorf("%d lines, %v", len(lines), err)
	}
	for range 2500 {
		l.add(time.Now(), "extension", strings.Repeat("z", 1900))
	}
	total := int64(0)
	all, _ := os.ReadDir(filepath.Join(dir, "logs"))
	for _, e := range all {
		fi, _ := e.Info()
		total += fi.Size()
	}
	if total > 2*maxLogFile+10_000 {
		t.Errorf("%d bytes kept", total)
	}
}

// A version installed before the data of the former one was put back starts on
// that data, not on what the failed one left.
func TestDataComesBackBeforeAnotherVersion(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("")
	ctx := t.Context()
	set := func(v string) {
		t.Helper()
		if err := b.st.SetExtensionData(ctx, probeID, "x", json.RawMessage(v), storageQuota); err != nil {
			t.Fatal(err)
		}
	}
	set(`"old"`)
	b.install(probeArchive(t, "", version("1.1.0")))
	b.waitVersion(probeID, "1.1.0")
	set(`"spoiled"`)
	if err := b.a.Disable(ctx, "keny", probeID); err != nil {
		t.Fatal(err)
	}
	b.wait(probeID, "the stop", func(st store.ExtensionStatus) bool { return st.State == StateDisabled })
	if err := b.a.Rollback(ctx, "keny", probeID, true); err != nil {
		t.Fatal(err)
	}
	b.install(probeArchive(t, "", version("1.2.0")))
	b.install(probeArchive(t, "", version("1.3.0")))
	e, _ := b.st.ExtensionByID(ctx, probeID)
	if e.Version != "1.3.0" || e.Previous != "1.0.0" || !e.RestoreData {
		t.Fatalf("version %s, previous %s, to restore %v", e.Version, e.Previous, e.RestoreData)
	}
	if err := b.a.Enable(ctx, "keny", probeID, "1.3.0", e.Granted); err != nil {
		t.Fatal(err)
	}
	b.waitVersion(probeID, "1.3.0")
	if v, _ := b.st.ExtensionData(ctx, probeID, "x"); string(v) != `"old"` {
		t.Errorf("x = %s", v)
	}
	if e, _ = b.st.ExtensionByID(ctx, probeID); e.RestoreData || !hasSnapshot(b.a.Dir, e) {
		t.Errorf("to restore %v, a copy to go back %v", e.RestoreData, hasSnapshot(b.a.Dir, e))
	}
}

// A process for one customer ends with the extension, and never starts after.
func TestCustomerProcessesEndToo(t *testing.T) {
	life, end := context.WithCancel(t.Context())
	r := &runner{life: life}
	c, leave, err := r.enter(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	one, main := &session{r: r}, &session{r: r}
	r.ses, r.others = main, map[*session]struct{}{one: {}}
	s := &Supervisor{}
	s.init()
	s.runners["x"] = r
	if s.Cut("x"); !one.revoked.Load() || !main.revoked.Load() {
		t.Error("a token still works")
	}
	end()
	select {
	case <-c.Done():
	case <-time.After(patience):
		t.Fatal("it goes on")
	}
	if !errors.Is(context.Cause(c), errStopping) {
		t.Error(context.Cause(c))
	}
	leave()
	r.extra.Wait()
	if _, _, err := r.enter(t.Context()); !errors.Is(err, errStopping) {
		t.Errorf("started after the end: %v", err)
	}
}

func TestCustomerKeysDoNotMeet(t *testing.T) {
	if a, b := protocol.CustomerKey("extension:x:a/b", "k"), protocol.CustomerKey("extension:x:a", "b/k"); a == b {
		t.Errorf("two customers, one key: %s", a)
	}
	if got := protocol.CustomerKey("clientxcms:main:1", "choice"); got != "@customer/clientxcms:main:1/choice" {
		t.Errorf("the usual keys changed: %s", got)
	}
	s := &Supervisor{}
	ses := &session{r: &runner{s: s, ext: store.Extension{ID: "x"}}}
	ses.touched(protocol.CustomerKey("extension:x:a/b", "k"))
	if _, ok := s.stale.Load([2]string{"x", "extension:x:a/b"}); !ok {
		t.Error("the page of this customer is not drawn again")
	}
}
