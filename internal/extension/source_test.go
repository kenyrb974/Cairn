package extension

import (
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestCollectedIsChecked(t *testing.T) {
	srv := func(s ...protocol.CollectedServer) *protocol.Collected {
		return &protocol.Collected{Servers: s, Nodes: []protocol.CollectedNode{{ID: "n1", Name: "host"}}}
	}
	p, err := collected("com.example.x", srv(protocol.CollectedServer{ID: "a/1", Name: "one", NodeID: "n1", IPs: []string{"::ffff:203.0.113.9", "203.0.113.9"}}))
	if err != nil || len(p.Servers) != 1 || len(p.Servers[0].IPs) != 1 || p.Servers[0].IPs[0].String() != "203.0.113.9" ||
		p.Servers[0].Ref != (core.SourceRef{System: "extension", Instance: "com.example.x", ID: "a/1"}) {
		t.Fatalf("%+v, %v", p, err)
	}
	for name, c := range map[string]*protocol.Collected{
		"twice":        srv(protocol.CollectedServer{ID: "1", Name: "a"}, protocol.CollectedServer{ID: "1", Name: "b"}),
		"no name":      srv(protocol.CollectedServer{ID: "1", Name: " "}),
		"bad id":       srv(protocol.CollectedServer{ID: "1:2", Name: "a"}),
		"unknown node": srv(protocol.CollectedServer{ID: "1", Name: "a", NodeID: "n2"}),
		"bad address":  srv(protocol.CollectedServer{ID: "1", Name: "a", IPs: []string{"host"}}),
		"zone":         srv(protocol.CollectedServer{ID: "1", Name: "a", IPs: []string{"fe80::1%eth0"}}),
		"too many":     srv(make([]protocol.CollectedServer, maxCollected+1)...),
		"node status":  {Nodes: []protocol.CollectedNode{{ID: "1", Name: "a", Status: "maybe"}}},
	} {
		if _, err := collected("com.example.x", c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSourceTooOld(t *testing.T) {
	st := newStoreWith(t, time.Now().Add(-time.Hour))
	s := &source{id: probeID, st: st}
	if _, err := s.Collect(t.Context()); err == nil || !strings.Contains(err.Error(), "depuis le") {
		t.Errorf("old: %v", err)
	}
	if _, err := (&source{id: "com.example.none", st: st}).Collect(t.Context()); err == nil {
		t.Error("nothing sent yet, no error")
	}
}

func newStoreWith(t *testing.T, at time.Time) store.ExtensionStore {
	t.Helper()
	_, st := newAdmin(t)
	if err := st.SetExtensionObjects(t.Context(), store.ExtensionObjects{ID: probeID, At: at, Objects: "{}"}); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestExtensionAsSource(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("", perms(PermProvide))
	list := Sources(t.Context(), b.st)
	if len(list) != 1 {
		t.Fatalf("%d sources", len(list))
	}
	inv := core.Collect(t.Context(), list, nil, time.Now)
	if len(inv.Servers) != 1 || inv.Servers[0].Name != "outside" || len(inv.Nodes) != 1 || !inv.Sources[0].OK {
		t.Fatalf("%+v", inv)
	}
	if err := b.a.Disable(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	if list := Sources(t.Context(), b.st); len(list) != 0 {
		t.Error("still a source once stopped")
	}
}

func TestExtensionSourceFailures(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	for _, mode := range []string{"collect-bad", "collect-fail"} {
		b := newBench(t, fast)
		b.running(mode, perms(PermProvide))
		b.until(mode+" in the log", func() bool {
			lines, _ := ReadLog(b.a.Dir, probeID, 50)
			return strings.Contains(strings.Join(lines, "\n"), "non lus")
		})
		if _, err := b.st.ExtensionObjects(t.Context(), probeID); err == nil {
			t.Errorf("%s: stored", mode)
		}
	}
	// Without the permission, nothing is asked.
	b := newBench(t, fast)
	b.running("", perms(PermInfra))
	time.Sleep(200 * time.Millisecond)
	if _, err := b.st.ExtensionObjects(t.Context(), probeID); err == nil || len(Sources(t.Context(), b.st)) != 0 {
		t.Error("read without the permission")
	}
}
