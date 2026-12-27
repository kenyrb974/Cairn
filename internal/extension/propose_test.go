package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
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

// A customer asks from their page, for their own server only, and an
// administrator may let Cairn do it at once.
func TestCustomersAct(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.customers()
	var acted []store.Proposal
	var mu sync.Mutex
	b.sup.Act = func(_ context.Context, p store.Proposal) (Outcome, error) {
		mu.Lock()
		defer mu.Unlock()
		if acted = append(acted, p); p.Customer == bob {
			return Outcome{}, errors.New("the panel refused")
		}
		return Outcome{State: store.ProposalDone, Note: "seen"}, nil
	}
	id := b.running("entries-act", perms(PermInfra, PermPropose), forms, withJobs)
	mine := func(customer string) string { return b.pages(customer)[0].Views["fr"].Blocks[0].Text }

	// Each their own server, by the name they know it by; a server by its
	// reference, or a suspension, never.
	if e := b.send(id, alice, "order", order("restart")); e.Message != fmt.Sprintf("open,true,0 ,false,%d", protocol.CodeNotFound) {
		t.Fatalf("%+v", e)
	}
	if e := b.send(id, alice, "order", order("suspend")); !strings.HasPrefix(e.Message, ",false,-32002") {
		t.Errorf("suspension: %+v", e)
	}
	if got := mine(alice); got != "mine=-32002 <nil> server.restart:open:true" {
		t.Errorf("page of Alice: %s", got)
	}
	if got := mine(bob); got != "mine=-32002 <nil>" {
		t.Errorf("page of Bob: %s", got)
	}
	list, _ := b.st.Proposals(t.Context(), id, 10)
	if len(list) != 1 || list[0].Target != "pterodactyl:eu:1" || list[0].Customer != alice || list[0].Auto {
		t.Fatalf("%+v", list)
	}
	if err := b.st.DecideProposal(t.Context(), list[0].ID, store.ProposalDone, "keny", time.Now().Add(-4*time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Allowed in advance: at once, and the customer sees the outcome.
	if err := b.a.SetAuto(t.Context(), "keny", id, []string{store.ProposeSuspend}, 5); err == nil {
		t.Error("suspensions without a person")
	}
	if err := b.a.SetAuto(t.Context(), "keny", id, []string{store.ProposeRestart, store.ProposeJob}, 3); err != nil {
		t.Fatal(err)
	}
	// A person did it four minutes ago: not again so soon.
	if e := b.send(id, alice, "order", order("restart")); !strings.HasPrefix(e.Message, fmt.Sprintf(",false,%d", protocol.CodeRateLimited)) {
		t.Errorf("just after a person: %+v", e)
	}
	b.ahead.Store(int64(2 * time.Minute))
	if e := b.send(id, alice, "order", order("restart")); !strings.HasPrefix(e.Message, "running,true,0") {
		t.Errorf("allowed: %+v", e)
	}
	b.until("the outcome", func() bool { return strings.HasPrefix(mine(alice), "mine=-32002 <nil> server.restart:done:true") })
	b.send(id, bob, "order", order("restart"))
	b.until("the failure", func() bool { return mine(bob) == "mine=-32002 <nil> server.restart:failed:true" })
	mu.Lock()
	if len(acted) != 2 || acted[0].Target != "pterodactyl:eu:1" || acted[1].Target != "pterodactyl:eu:2" {
		t.Errorf("acted: %+v", acted)
	}
	mu.Unlock()
	if e := b.send(id, alice, "order", order("restart")); !strings.HasPrefix(e.Message, fmt.Sprintf(",false,%d", protocol.CodeRateLimited)) {
		t.Errorf("twice in a row: %+v", e)
	}
	// Its own work, started once; then the hour is used up and a person decides.
	if e := b.send(id, alice, "order", order("work")); !strings.HasPrefix(e.Message, "done,true,0") {
		t.Errorf("work: %+v", e)
	}
	b.until("the work", func() bool {
		jobs, _ := b.st.Jobs(t.Context(), 10)
		return slices.ContainsFunc(jobs, func(j store.Job) bool { return j.Subject == id+"/copy/"+alice && j.State == store.JobDone })
	})
	if e := b.send(id, bob, "order", order("work")); !strings.HasPrefix(e.Message, "open,true,0") {
		t.Errorf("above the limit: %+v", e)
	}
	// What is no longer allowed is not done, even if it was waiting.
	p := store.Proposal{ID: "late", Extension: id, Action: store.ProposeRestart, Target: "pterodactyl:eu:1", State: store.ProposalRunning, Auto: true, CreatedAt: time.Now()}
	if err := b.st.AddProposal(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if err := b.a.SetAuto(t.Context(), "keny", id, nil, 0); err != nil {
		t.Fatal(err)
	}
	if err := b.sup.runAction(t.Context(), "late", func(string) {}); err == nil {
		t.Error("done although it was taken back")
	}
	if p, _ = b.st.ProposalByID(t.Context(), "late"); p.State != store.ProposalFailed {
		t.Errorf("left %s", p.State)
	}
}

// The program that runs all the time asks for a backup in the name of a
// customer, who planned it: for their server only.
func TestPlannedBackups(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.customers()
	var mu sync.Mutex
	var acted []store.Proposal
	b.sup.Act = func(_ context.Context, p store.Proposal) (Outcome, error) {
		mu.Lock()
		defer mu.Unlock()
		if acted = append(acted, p); p.Customer == bob {
			return Outcome{State: store.ProposalFailed, Problem: protocol.ProblemFull}, errors.New("no room")
		}
		return Outcome{State: store.ProposalDone, Backup: "b-1"}, nil
	}
	// It cannot read the servers: portal:form is enough for what customers planned.
	id := b.running("entries-act", perms(PermPropose), forms, withJobs)
	b.until("the pages", func() bool { return len(b.pages(alice)) == 1 && len(b.pages(bob)) == 1 })
	view := func(customer string) string {
		v, err := b.sup.customerView(t.Context(), customer)
		if err != nil {
			t.Fatal(err)
		}
		return v.Services[0].ID
	}
	ask := func(action, customer, target string) string {
		raw, _ := json.Marshal(protocol.ProposeParams{Action: action, Customer: customer, Target: target, Reason: "planned"})
		return b.ask(id, "call", "actions.propose "+string(raw))
	}
	for _, tc := range []struct{ why, action, customer, target, want string }{
		{"a server without inventory:infra", "server.backup", "", "pterodactyl:eu:1", "-32002"},
		{"the service of another", "server.backup", alice, view(bob), fmt.Sprint(protocol.CodeNotFound)},
		{"a server by its reference", "server.backup", alice, "pterodactyl:eu:1", fmt.Sprint(protocol.CodeNotFound)},
		{"nobody", "server.backup", "clientxcms:main:99", view(alice), fmt.Sprint(protocol.CodeNotFound)},
		{"a suspension", "service.suspend", alice, view(alice), "-32002"},
	} {
		if got := ask(tc.action, tc.customer, tc.target); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %s", tc.why, got)
		}
	}

	// Without a word of an administrator, a person decides.
	if got := ask("server.backup", alice, view(alice)); !strings.Contains(got, `"state":"open"`) {
		t.Fatalf("asked: %s", got)
	}
	list, _ := b.st.Proposals(t.Context(), id, 10)
	if len(list) != 1 || list[0].Target != "pterodactyl:eu:1" || list[0].Customer != alice || list[0].Title == "" {
		t.Fatalf("%+v", list)
	}
	state := func(id string) store.Proposal { p, _ := b.st.ProposalByID(context.Background(), id); return p }
	if err := b.sup.StartBackup(t.Context(), list[0], "keny"); err != nil {
		t.Fatal(err)
	}
	b.until("the approved one", func() bool { return state(list[0].ID).State == store.ProposalDone })
	if p := state(list[0].ID); p.Backup != "b-1" || p.DecidedBy != "keny" {
		t.Errorf("approved: %+v", p)
	}

	if err := b.a.SetAuto(t.Context(), "keny", id, []string{store.ProposeBackup}, 10); err != nil {
		t.Fatal(err)
	}
	if got := ask("server.backup", bob, view(bob)); !strings.Contains(got, `"state":"running"`) {
		t.Fatalf("allowed in advance: %s", got)
	}
	b.until("what prevented it", func() bool {
		return strings.Contains(b.ask(id, "call", "actions.list {}"), `"problem":"full"`)
	})
	mu.Lock()
	defer mu.Unlock()
	if len(acted) != 2 || acted[1].Target != "pterodactyl:eu:2" {
		t.Errorf("acted: %+v", acted)
	}
}

// Deleting old backups takes a word of its own from an administrator, looked
// at when asked and again when done.
func TestRotationIsAllowedApart(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.customers()
	acted := make(chan store.Proposal, 9)
	b.sup.Act = func(_ context.Context, p store.Proposal) (Outcome, error) {
		acted <- p
		return Outcome{State: store.ProposalDone, Backup: "b"}, nil
	}
	id := b.running("", perms(PermPropose, PermInfra), withJobs)
	ask := func(server, more string) string {
		return b.ask(id, "call", `actions.propose {"action":"server.backup","target":"pterodactyl:eu:`+server+`","reason":"r"`+more+`}`)
	}
	for _, more := range []string{`,"keep":-1`, `,"keep":101`} {
		if got := ask("1", more); !strings.Contains(got, "-32602") {
			t.Errorf("%s: %s", more, got)
		}
	}
	allow := func(actions ...string) {
		if err := b.a.SetAuto(t.Context(), "keny", id, actions, 10); err != nil {
			t.Fatal(err)
		}
	}
	allow(store.ProposeBackup)
	if got := ask("1", `,"keep":2`); !strings.Contains(got, `"state":"running"`) || strings.Contains(got, `"keep"`) {
		t.Errorf("not allowed: %s", got)
	}
	if p := <-acted; p.Keep != 0 {
		t.Errorf("not allowed, yet %+v", p)
	}
	allow(store.ProposeBackup, store.AllowRotate)
	if got := ask("2", `,"keep":2`); !strings.Contains(got, `"keep":2`) {
		t.Errorf("allowed: %s", got)
	}
	if p := <-acted; p.Keep != 2 {
		t.Errorf("allowed: %+v", p)
	}
	// Taken back while a person decides.
	allow()
	if err := b.st.AddProposal(t.Context(), store.Proposal{ID: "late", Extension: id, Action: store.ProposeBackup, Target: "pterodactyl:eu:1", Keep: 2, State: store.ProposalOpen, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	p, _ := b.st.ProposalByID(t.Context(), "late")
	if err := b.sup.StartBackup(t.Context(), p, "keny"); err != nil {
		t.Fatal(err)
	}
	if p := <-acted; p.Keep != 0 {
		t.Errorf("taken back, yet %+v", p)
	}
}
