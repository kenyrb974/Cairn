package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/sla"
	"github.com/kenyrb974/cairn/internal/status"
)

// Like TestMongoStatus: skipped unless CAIRN_TEST_MONGO_URI is set.
func TestMongoIncidentsAndSLA(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_sla_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		names, _ := s.db.ListCollectionNames(ctx, bson.D{})
		for _, n := range names {
			_ = s.db.Collection(n).Drop(ctx)
		}
		_ = s.Close(ctx)
	}()
	now := time.Now().UTC().Truncate(time.Millisecond)

	if f, err := s.IncidentFile(ctx, "i"); err != nil || f.ID != "i" || len(f.Notes) != 0 {
		t.Fatalf("no file yet: %+v %v", f, err)
	}
	// Notes written at the same time are all kept, or refused.
	var wg sync.WaitGroup
	var kept atomic.Int32
	for i := range 8 {
		wg.Go(func() {
			err := status.EditFile(ctx, s, "i", func(f *status.IncidentFile) error {
				return f.AddNote(status.Note{At: now, By: "t", Body: fmt.Sprint(i)})
			})
			if err == nil {
				kept.Add(1)
			} else if !errors.Is(err, status.ErrFileChanged) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if err := s.InsertNotice(ctx, status.Notice{ID: "m", StartsAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, hit := range []bool{true, true, false, true} { // twice is once
		if err := s.SetNoticeMachine(ctx, "m", "proxmox:pve:100", hit); err != nil {
			t.Fatal(err)
		}
	}
	if l, err := s.Notices(ctx); err != nil || len(l) != 1 || len(l[0].Machines) != 1 {
		t.Errorf("machines of a notice: %+v, %v", l, err)
	}
	if err := s.SetNoticeMachine(ctx, "nope", "proxmox:pve:100", true); !errors.Is(err, status.ErrNoNotice) {
		t.Errorf("no such notice: %v", err)
	}
	f, err := s.IncidentFile(ctx, "i")
	if err != nil || len(f.Notes) != int(kept.Load()) || len(f.Notes) == 0 {
		t.Fatalf("%d notes kept, %d stored, %v", kept.Load(), len(f.Notes), err)
	}
	if l, err := s.IncidentFiles(ctx); err != nil || len(l) != 1 {
		t.Fatalf("files: %+v %v", l, err)
	}

	c := sla.Commitment{ID: "c", Name: "x", Target: 99_950, Components: []string{"a"}, Products: []string{"VPS"}, Maintenance: true, NoticeHours: 24, Since: now, CreatedAt: now}
	if err := s.SaveSLACommitment(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSLACommitment(ctx, c); !errors.Is(err, sla.ErrChanged) {
		t.Fatalf("created twice: %v", err)
	}
	c.Version, c.Target = 1, 99_000
	if err := s.SaveSLACommitment(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSLACommitment(ctx, c); !errors.Is(err, sla.ErrChanged) {
		t.Fatalf("old version: %v", err)
	}
	if l, err := s.SLACommitments(ctx); err != nil || len(l) != 1 || l[0].Version != 2 || l[0].Target != 99_000 || !l[0].Since.Equal(now) || l[0].NoticeHours != 24 {
		t.Fatalf("commitments: %+v %v", l, err)
	}
	if err := s.InsertSLAExclusion(ctx, sla.Exclusion{ID: "e", Commitment: "c", From: now, To: now.Add(time.Hour), Reason: "r", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveSLAExclusion(ctx, "e", "t", now); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveSLAExclusion(ctx, "e", "t", now); !errors.Is(err, sla.ErrNoExclusion) {
		t.Fatalf("removed twice: %v", err)
	}
	if l, err := s.SLAExclusions(ctx); err != nil || len(l) != 1 || l[0].RemovedAt == nil || l[0].RemovedBy != "t" {
		t.Fatalf("exclusions: %+v %v", l, err)
	}
}
