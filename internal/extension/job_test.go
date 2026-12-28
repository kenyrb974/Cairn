package extension

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func withJobs(m *Manifest) {
	m.Permissions = append(m.Permissions, PermJobs)
	m.Jobs = []JobDecl{{Name: "copy", Label: "Copie"}, {Name: "wait", Label: "Attente"},
		{Name: "fragile", Label: "Fragile", Resume: true}, {Name: "brittle", Label: "Cassant"}}
}

func (b *bench) startJob(id, name, key, args string) protocol.Job {
	b.t.Helper()
	raw, _ := json.Marshal(protocol.JobStartParams{Name: name, Key: key, Args: json.RawMessage(args)})
	got := b.ask(id, "call", "jobs.start "+string(raw))
	var j protocol.Job
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got, "ok: ")), &j); err != nil {
		b.t.Fatalf("%s: %s", name, got)
	}
	return j
}

func (b *bench) waitJob(id string, states ...string) store.Job {
	b.t.Helper()
	for end := time.Now().Add(patience); ; time.Sleep(10 * time.Millisecond) {
		j, _ := b.st.JobByID(context.Background(), id)
		if slices.Contains(states, j.State) {
			return j
		}
		if time.Now().After(end) {
			b.t.Fatalf("job %+v, want %v", j, states)
		}
	}
}

func (b *bench) stored(key string) bool {
	b.t.Helper()
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if strings.HasPrefix(b.ask(probeID, "call", `storage.get {"key":"`+key+`"}`), "ok") {
			return true
		}
	}
	return false
}

func TestJobs(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("", perms(PermInfra), withJobs)

	j := b.waitJob(b.startJob(probeID, "copy", "srv-1", "300").ID, store.JobDone)
	if st := j.Steps[0]; st.Done != 300 || st.Total != 300 || st.Note != "300 copied" || st.About != "srv-1" {
		t.Errorf("%+v", st)
	}
	if j.Extension != probeID || j.Title != "Copie" || j.By != "extension:"+probeID || !slices.Equal(j.Needs, []string{store.PermInfra}) {
		t.Errorf("%+v", j)
	}
	j = b.waitJob(b.startJob(probeID, "copy", "", "-1").ID, store.JobFailed)
	if !strings.Contains(j.Steps[0].Note, "refused") {
		t.Errorf("%+v", j)
	}

	// One at a time for an extension; the same one is not started twice.
	first, second := b.startJob(probeID, "wait", "a", "1"), b.startJob(probeID, "wait", "b", "1")
	if again := b.startJob(probeID, "wait", "a", "2"); again.ID != first.ID {
		t.Error("started twice")
	}
	if !b.stored("began:a") {
		t.Fatal("never began")
	}
	if x, _ := b.st.JobByID(t.Context(), second.ID); x.State != store.JobQueued {
		t.Errorf("the second one: %s", x.State)
	}
	// Someone stops it: it ends properly, and the next one begins.
	if err := b.st.CancelJob(t.Context(), first.ID, "keny", time.Now()); err != nil {
		t.Fatal(err)
	}
	b.waitJob(first.ID, store.JobCanceled)
	if !b.stored("tidied:a") || !b.stored("began:b") {
		t.Error("not told to stop, or the next one waits")
	}
	if got := b.ask(probeID, "call", `jobs.cancel {"id":"`+second.ID+`"}`); !strings.HasPrefix(got, "ok") {
		t.Error(got)
	}
	b.waitJob(second.ID, store.JobCanceled)
	if list := b.ask(probeID, "call", "jobs.list {}"); strings.Count(list, `"id"`) != 4 || strings.Contains(list, "keny") {
		t.Errorf("list: %s", list)
	}

	// Its program dies in the middle.
	j = b.waitJob(b.startJob(probeID, "fragile", "", "1").ID, store.JobDone, store.JobFailed)
	if j.State != store.JobDone || j.Steps[0].Note != "attempt 2" {
		t.Errorf("resumable: %+v", j)
	}
	b.waitState(probeID, StateRunning)
	b.waitJob(b.startJob(probeID, "brittle", "", "1").ID, store.JobFailed) // not run again by itself
}

func TestJobRefusals(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("", withJobs)
	other := &store.Job{ID: "other", Kind: JobKind, Subject: "org.other.x/copy/", Extension: "org.other.x", State: store.JobQueued, By: "extension:org.other.x", CreatedAt: time.Now(), QueuedAt: time.Now().Add(time.Hour)}
	if err := b.st.AddJob(t.Context(), *other); err != nil {
		t.Fatal(err)
	}
	for call, want := range map[string]int{
		`jobs.start {"name":"unknown"}`:                                           protocol.CodeInvalidParams,
		`jobs.start {"name":"copy","key":"` + strings.Repeat("k", 101) + `"}`:     protocol.CodeInvalidParams,
		`jobs.start {"name":"copy","args":"` + strings.Repeat("a", 17<<10) + `"}`: protocol.CodeQuota,
		`jobs.cancel {"id":"other"}`:                                              protocol.CodeNotFound,
		`jobs.cancel {"id":"none"}`:                                               protocol.CodeNotFound,
		`jobs.progress {"id":"other","done":1,"total":2}`:                         protocol.CodeNotFound,
	} {
		if got := b.ask(probeID, "call", call); !strings.Contains(got, fmt.Sprint(want)) {
			t.Errorf("%.60s: %s", call, got)
		}
	}
	if list := b.ask(probeID, "call", "jobs.list {}"); strings.Contains(list, "other") {
		t.Errorf("sees the work of another extension: %s", list)
	}
	wait := b.startJob(probeID, "wait", "0", "1")
	for i := 1; i < jobsOpen; i++ {
		b.startJob(probeID, "wait", fmt.Sprint(i), "1")
	}
	if got := b.ask(probeID, "call", `jobs.start {"name":"wait","key":"more"}`); !strings.Contains(got, fmt.Sprint(protocol.CodeQuota)) {
		t.Errorf("no limit: %s", got)
	}
	// Turned off, what waits does not stay in the queue for ever.
	if err := b.a.Disable(t.Context(), "keny", probeID); err != nil {
		t.Fatal(err)
	}
	b.waitJob(wait.ID, store.JobFailed)
	b.until("an empty queue", func() bool {
		open, _ := b.st.OpenJobs(t.Context())
		return !slices.ContainsFunc(open, func(j store.Job) bool { return j.Extension == probeID })
	})
}

func TestJobNeedsPermission(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("")
	if got := b.ask(probeID, "call", `jobs.start {"name":"copy"}`); !strings.Contains(got, fmt.Sprint(protocol.CodeForbidden)) {
		t.Error(got)
	}
	m := probeManifest(withJobs)
	m.Permissions = nil
	if err := m.Validate(); err == nil {
		t.Error("jobs without the permission")
	}
}

// After a restart of Cairn a resumable work goes on, another one waits for
// a person.
func TestJobsAfterCairnRestarts(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.running("", func(m *Manifest) { withJobs(m); m.Jobs[1].Resume = true })
	j := b.startJob(probeID, "wait", "a", "1")
	if !b.stored("began:a") {
		t.Fatal("never began")
	}
	b.stop()
	if x, _ := b.st.JobByID(t.Context(), j.ID); x.State != store.JobQueued {
		t.Fatalf("after the stop: %+v", x)
	}
	b.boot(fast)
	b.waitState(probeID, StateRunning)
	b.waitJob(j.ID, store.JobRunning)
	if err := b.st.CancelJob(t.Context(), j.ID, "keny", time.Now()); err != nil {
		t.Fatal(err)
	}
	b.waitJob(j.ID, store.JobCanceled)
}
