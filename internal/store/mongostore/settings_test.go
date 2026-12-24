package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/store"
)

// Like TestMongoStore: skipped unless CAIRN_TEST_MONGO_URI is set.
func TestSettingsStore(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_settings_%d", time.Now().UnixNano())})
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
	v := store.Setting{Key: "source:b", Value: "{}", Sealed: "x", UpdatedAt: now, UpdatedBy: "t"}
	if err := s.SaveSetting(ctx, v); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSetting(ctx, v); !errors.Is(err, store.ErrSettingChanged) {
		t.Fatalf("created twice: %v", err)
	}
	if err := s.SaveSetting(ctx, store.Setting{Key: "alerts", Value: "1"}); err != nil {
		t.Fatal(err)
	}
	list, err := s.Settings(ctx)
	if err != nil || len(list) != 2 || list[0].Key != "alerts" || list[1].Version != 1 || list[1].Sealed != "x" || !list[1].UpdatedAt.Equal(now) {
		t.Fatalf("settings = %+v, %v", list, err)
	}
	next := list[1]
	next.Value = "2"
	if err := s.SaveSetting(ctx, next); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSetting(ctx, next); !errors.Is(err, store.ErrSettingChanged) {
		t.Fatalf("lost update: %v", err)
	}
	if err := s.DeleteSetting(ctx, "source:b"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSetting(ctx, "source:b"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted twice: %v", err)
	}

	for _, ok := range []bool{false, true} {
		if err := s.SaveTaskRun(ctx, store.TaskRun{Task: "a", Start: now, End: now, OK: ok, Summary: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	if runs, err := s.TaskRuns(ctx); err != nil || len(runs) != 1 || !runs[0].OK || !runs[0].Start.Equal(now) {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	if _, err := s.TaskReport(ctx, "a"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no report: %v", err)
	}
	if err := s.SaveTaskReport(ctx, store.TaskReport{Task: "a", At: now, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if r, err := s.TaskReport(ctx, "a"); err != nil || r.Text != "hello" {
		t.Fatalf("report = %+v, %v", r, err)
	}
}
