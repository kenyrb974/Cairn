package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

// Like TestMongoStore: skipped unless CAIRN_TEST_MONGO_URI is set.
func TestJobs(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_jobs_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.Drop(context.WithoutCancel(ctx))
		_ = s.Close(ctx)
	}()
	now := time.Now().UTC().Truncate(time.Millisecond)
	for i := range 2 {
		at := now.Add(time.Duration(i) * time.Second)
		if err := s.AddJob(ctx, store.Job{ID: fmt.Sprint("j", i), Kind: "k", By: "keny", State: store.JobQueued, CreatedAt: at, QueuedAt: at,
			Extension: "org.x", Title: "T", Needs: []string{"infra"}, Args: `{"a":1}`}); err != nil {
			t.Fatal(err)
		}
	}
	if j, err := s.JobByID(ctx, "j0"); err != nil || j.Extension != "org.x" || j.Title != "T" || len(j.Needs) != 1 || j.Args != `{"a":1}` {
		t.Fatalf("%+v %v", j, err)
	}

	open, err := s.OpenJobs(ctx)
	if err != nil || len(open) != 2 || open[0].ID != "j0" {
		t.Fatalf("queue: %+v %v", open, err)
	}
	if l, err := s.Jobs(ctx, 1); err != nil || len(l) != 1 || l[0].ID != "j1" {
		t.Errorf("history: %+v %v", l, err)
	}
	j, err := s.StartJob(ctx, "j0", now)
	if err != nil || j.State != store.JobRunning || j.StartedAt == nil {
		t.Fatalf("start: %+v %v", j, err)
	}
	if _, err := s.StartJob(ctx, "j0", now); !errors.Is(err, store.ErrConflict) {
		t.Errorf("started twice: %v", err)
	}
	j.Steps = []store.JobStep{{Key: "a", Label: "A", State: store.JobDone, Note: "n", Done: 1, Total: 2}}
	if by, err := s.SaveJob(ctx, j); err != nil || by != "" {
		t.Errorf("save: %q %v", by, err)
	}
	other, earlier := j, j.StartedAt.Add(-time.Minute)
	other.StartedAt, other.State = &earlier, store.JobQueued
	if _, err := s.SaveJob(ctx, other); !errors.Is(err, store.ErrConflict) {
		t.Errorf("written by a Cairn that lost it: %v", err)
	}
	if err := s.CancelJob(ctx, "j0", "bob", now); err != nil {
		t.Errorf("cancel running: %v", err)
	}
	if err := s.CancelJob(ctx, "j0", "eve", now); !errors.Is(err, store.ErrConflict) {
		t.Errorf("canceled twice: %v", err)
	}
	if by, err := s.SaveJob(ctx, j); err != nil || by != "bob" {
		t.Errorf("the runner does not learn it: %q %v", by, err)
	}
	if err := s.ResumeJob(ctx, "j0", "keny", now); !errors.Is(err, store.ErrConflict) {
		t.Errorf("a running job was resumed: %v", err)
	}
	j.State, j.EndedAt, j.Cuts = store.JobCanceled, &now, 2
	if _, err := s.SaveJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveJob(ctx, j); !errors.Is(err, store.ErrConflict) {
		t.Errorf("an ended job was written: %v", err)
	}
	if err := s.ResumeJob(ctx, "j0", "eve", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if j, err := s.JobByID(ctx, "j0"); err != nil || j.State != store.JobQueued || j.By != "eve" || j.CancelBy != "" || j.EndedAt != nil || j.Cuts != 0 || len(j.Steps) != 1 || j.Steps[0].Total != 2 {
		t.Errorf("resumed: %+v %v", j, err)
	}
	if open, _ := s.OpenJobs(ctx); len(open) != 2 || open[1].ID != "j0" {
		t.Error("a resumed job goes to the end of the queue")
	}
	if err := s.CancelJob(ctx, "j1", "bob", now); err != nil {
		t.Fatal(err)
	}
	if j, _ := s.JobByID(ctx, "j1"); j.State != store.JobCanceled || j.EndedAt == nil || j.CancelBy != "bob" {
		t.Errorf("waiting job: %+v", j)
	}
	if _, err := s.JobByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}
