package extension

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func TestProposals(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	inv := sampleInventory(time.Now())
	for i := range 30 {
		inv.Servers = append(inv.Servers, core.Server{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: fmt.Sprint(100 + i)}})
	}
	if err := b.st.SaveInventory(t.Context(), inv); err != nil {
		t.Fatal(err)
	}
	b.running("", perms(PermInfra, PermPropose))

	ask := func(action, target, reason string) string {
		raw, _ := json.Marshal(protocol.ProposeParams{Action: action, Target: target, Reason: reason})
		return b.ask(probeID, "call", "actions.propose "+string(raw))
	}
	idOf := func(answer string) string {
		var p protocol.Proposal
		if err := json.Unmarshal([]byte(strings.TrimPrefix(answer, "ok: ")), &p); err != nil {
			t.Fatalf("%s: %v", answer, err)
		}
		return p.ID
	}
	server := inv.Servers[0].Ref.String()

	for _, tc := range []struct{ action, target, reason, want string }{
		{"server.delete", server, "x", "-32602"},
		{"server.restart", server, " ", "-32602"},
		{"server.restart", server, strings.Repeat("é", 501), "-32602"},
		{"server.restart", "pterodactyl:eu:999", "x", fmt.Sprint(protocol.CodeNotFound)},
		// It cannot see the services: it may not name one either.
		{"service.suspend", inv.Services[0].Ref.String(), "x", "-32002"},
	} {
		if got := ask(tc.action, tc.target, tc.reason); !strings.Contains(got, tc.want) {
			t.Errorf("%+v: %s", tc, got)
		}
	}

	first := idOf(ask("server.restart", server, "it no longer answers"))
	if again := idOf(ask("server.restart", server, "again")); again != first {
		t.Error("the same request twice")
	}
	if err := b.st.DecideProposal(t.Context(), first, store.ProposalRefused, "keny", time.Now()); err != nil {
		t.Fatal(err)
	}
	if again := idOf(ask("server.restart", server, "please")); again != first {
		t.Error("asked again right after a refusal")
	}
	if list := b.ask(probeID, "call", "actions.list {}"); !strings.Contains(list, `"refused"`) || strings.Contains(list, "keny") {
		t.Errorf("list: %s", list)
	}

	for i := range proposalsOpen {
		if got := ask("server.restart", inv.Servers[1+i].Ref.String(), "x"); !strings.HasPrefix(got, "ok") {
			t.Fatalf("%d: %s", i, got)
		}
	}
	if got := ask("server.restart", inv.Servers[25].Ref.String(), "x"); !strings.Contains(got, fmt.Sprint(protocol.CodeQuota)) {
		t.Errorf("no limit: %s", got)
	}

	audit, err := b.st.ListAudit(context.Background(), store.AuditFilter{Target: server})
	if err != nil || len(audit) != 1 || audit[0].Actor != "extension:"+probeID {
		t.Errorf("audit: %+v, %v", audit, err)
	}
	if err := b.a.Disable(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	b.waitState(probeID, StateDisabled)
	if err := b.a.Uninstall(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	if left, _ := b.st.Proposals(t.Context(), "", 100); len(left) != 0 {
		t.Errorf("%d requests left after uninstalling", len(left))
	}
}

func TestMayPropose(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		e    store.Extension
		want bool
	}{
		{store.Extension{Enabled: true, Granted: []string{PermPropose}}, true},
		{store.Extension{Granted: []string{PermPropose}}, false},
		{store.Extension{Enabled: true, Granted: []string{PermInfra}}, false},
		{store.Extension{Enabled: true, Granted: []string{PermPropose}, RevokedAt: &now}, false},
	} {
		if MayPropose(tc.e) != tc.want {
			t.Errorf("%+v: want %v", tc.e, tc.want)
		}
	}
}
