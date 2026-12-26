package extension

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

var connectorPerms = []string{PermProvide, PermBackups, PermUsage, PermRestart, PermVault, "network:files.example.com"}

func (b *bench) resolve(name string) (any, bool) {
	id, ok := strings.CutPrefix(name, action.ExtensionName(""))
	return b.sup.Power(id), ok
}

// brings waits for the first list and returns the inventory it gives.
func (b *bench) brings() *core.Inventory {
	b.t.Helper()
	b.until("a first list", func() bool { _, err := b.st.ExtensionObjects(b.t.Context(), probeID); return err == nil })
	inv := core.Collect(b.t.Context(), Sources(b.t.Context(), b.st), nil, time.Now)
	if len(inv.Errors) > 0 {
		b.t.Fatal(inv.Errors)
	}
	return inv
}

func TestConnectorRestarts(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("connector", perms(connectorPerms...))
	inv, ctx := b.brings(), t.Context()
	if s := inv.Servers[0]; !s.Can(core.DoesRestart) || !s.Can(core.DoesBackups) {
		t.Errorf("%+v", s)
	}
	run := func(id string) error {
		plan, err := action.NewRestart(ctx, inv, "extension:"+probeID+":"+id, b.resolve)
		if err != nil {
			return err
		}
		r := &action.RestartRunner{Watch: 2 * time.Second, Every: 20 * time.Millisecond, Settle: 50 * time.Millisecond, Runner: action.Runner{Store: b.st, Actor: "keny", Out: io.Discard,
			Now: time.Now, Confirm: func(_, want string) bool { return want == id }}}
		return r.Run(ctx, plan)
	}
	if err := run("101"); err != nil {
		t.Error(err)
	}
	var no *core.Refusal
	if err := run("102"); !errors.As(err, &no) || no.Reason != "not this one" {
		t.Errorf("refused: %v", err)
	}
	list, _ := b.st.ListAudit(ctx, store.AuditFilter{Target: "extension:" + probeID + ":101"})
	if len(list) != 2 {
		t.Errorf("audit: %+v", list)
	}
	if err := b.a.Disable(ctx, "keny", probeID); err != nil {
		t.Fatal(err)
	}
	b.waitState(probeID, StateDisabled)
	if err := run("101"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("once stopped: %v", err)
	}
}

func TestConnectorBackups(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("connector", perms(connectorPerms...))
	inv, ctx := b.brings(), t.Context()
	run := action.BackupRunner{Server: inv.Servers[0].Ref.String(), Place: b.sup.Vault(inv.Servers[0].Ref), Runner: action.Runner{Store: b.st, Actor: "client:a", Now: time.Now}}
	if id, err := run.Make(ctx, "x"); err != nil || id != "b2" {
		t.Errorf("made %q, %v", id, err)
	}
	if n := len(b.brings().Backups); n != 3 {
		t.Errorf("%d backups listed after a new one", n)
	}
	if link, err := run.Link(ctx, "b1"); err != nil || link != "https://files.example.com/b1" {
		t.Errorf("link %q, %v", link, err)
	}
	if link, err := run.Link(ctx, "evil"); err == nil || link != "" {
		t.Errorf("a customer is sent to %q", link)
	}
	if _, err := run.Restore(ctx, "other"); !errors.Is(err, action.ErrNoBackup) {
		t.Errorf("unknown: %v", err)
	}
	if up, err := run.Restore(ctx, "b1"); err != nil || !up {
		t.Errorf("restored: %v %v", up, err)
	}
	if _, err := run.Restore(ctx, "evil"); !errors.Is(err, core.ErrFailedThere) {
		t.Errorf("failed there: %v", err)
	}
}

func TestConnectorNeedsPermissions(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("connector", perms(PermProvide, PermBackups))
	inv := b.brings()
	if s := inv.Servers[0]; s.Can(core.DoesRestart) || s.Can(core.DoesBackups) || len(b.sup.Meters()) != 0 {
		t.Error("allowed without a permission")
	}
	var no *core.Refusal
	if _, err := b.sup.Vault(inv.Servers[0].Ref).State(t.Context()); !errors.As(err, &no) {
		t.Errorf("backups: %v", err)
	}
	if err := b.sup.Power(probeID).Restart(t.Context(), inv.Servers[0]); !errors.As(err, &no) {
		t.Errorf("restart: %v", err)
	}
	for _, p := range [][]string{{PermRestart}, {PermUsage}, {PermProvide, PermVault}, {PermBackups, PermVault}} {
		if _, err := ParseManifest(manifestJSON(t, probeManifest(perms(p...)))); err == nil {
			t.Errorf("%v accepted", p)
		}
	}
}

func TestConnectorMeasures(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("connector", perms(connectorPerms...))
	b.brings()
	m := b.sup.Meters()["extension:"+probeID]
	if m == nil {
		t.Fatal("no meter")
	}
	list, err := m.Usage(t.Context())
	if err != nil || len(list) != 2 { // not the one it never listed
		t.Fatalf("%+v, %v", list, err)
	}
	if u := list[0]; u.Ref.String() != "extension:"+probeID+":101" || u.Kind != core.UsageServer || u.Host != "host" || u.Name != "outside" || *u.CPU != 0.5 {
		t.Errorf("%+v", u)
	}
	if list[1].Kind != core.UsageNode {
		t.Errorf("%+v", list[1])
	}
}

func TestPlausible(t *testing.T) {
	now, nan, neg := time.Now(), math.NaN(), int64(-1)
	for name, u := range map[string]core.Usage{
		"not a number": {CPU: &nan}, "memory": {MemUsed: -1}, "counter": {NetInTotal: &neg}, "future": {At: now.Add(time.Hour)}, "old": {At: now.Add(-time.Hour)},
	} {
		if plausible(u, now) == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := plausible(core.Usage{At: now, MemUsed: 1}, now); err != nil {
		t.Error(err)
	}
}

// TestDockerExample: the connector given as a model, on an API that answers
// like Docker.
func TestDockerExample(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	var mu sync.Mutex
	since, orders := time.Now().Add(-time.Hour), 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /info":
			io.WriteString(w, `{"Name":"box"}`)
		case "GET /containers/json":
			if f := r.URL.Query().Get("filters"); f != `{"label":["cairn"]}` {
				t.Errorf("filters %q", f)
			}
			io.WriteString(w, `[{"Names":["/other/alias","/game"]}]`)
		case "GET /containers/game/json":
			json.NewEncoder(w).Encode(map[string]any{"State": map[string]any{"Status": "running", "StartedAt": since}})
		case "POST /containers/game/restart":
			since, orders = time.Now(), orders+1
			w.WriteHeader(http.StatusNoContent)
		case "GET /containers/game/stats":
			io.WriteString(w, `{"cpu_stats":{"cpu_usage":{"total_usage":300},"system_cpu_usage":2000},"precpu_stats":{"cpu_usage":{"total_usage":100},"system_cpu_usage":1000},
				"memory_stats":{"usage":500,"limit":1000,"stats":{"inactive_file":100}},"networks":{"eth0":{"rx_bytes":5,"tx_bytes":6},"eth1":{"rx_bytes":1,"tx_bytes":1}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	b := newBench(t, fast)
	raw, _ := packExample(t, "cairn-extension-docker")
	id := b.install(raw).Extension.ID
	if err := b.a.Configure(t.Context(), "keny", id, map[string]string{"url": srv.URL, "label": "cairn"}); err != nil {
		t.Fatal(err)
	}
	b.enable(id)
	b.waitState(id, StateRunning)
	b.until("a first list", func() bool { _, err := b.st.ExtensionObjects(t.Context(), id); return err == nil })
	inv := core.Collect(t.Context(), Sources(t.Context(), b.st), nil, time.Now)
	if len(inv.Servers) != 1 || inv.Servers[0].Ref.ID != "game" || inv.Nodes[0].Name != "box" {
		t.Fatalf("%+v", inv)
	}
	list, err := b.sup.Meters()["extension:"+id].Usage(t.Context())
	if err != nil || len(list) != 1 || *list[0].CPU != 0.2 || list[0].MemUsed != 400 || *list[0].NetInTotal != 6 {
		t.Errorf("%+v, %v", list, err)
	}
	plan, err := action.NewRestart(t.Context(), inv, inv.Servers[0].Ref.String(), b.resolve)
	if err != nil {
		t.Fatal(err)
	}
	r := &action.RestartRunner{Watch: 3 * time.Second, Every: 20 * time.Millisecond, Settle: 50 * time.Millisecond, Runner: action.Runner{Store: b.st, Actor: "keny", Out: io.Discard,
		Now: time.Now, Confirm: func(string, string) bool { return true }}}
	if err := r.Run(context.WithoutCancel(t.Context()), plan); err != nil || orders != 1 {
		t.Errorf("%v, %d orders", err, orders)
	}
}
