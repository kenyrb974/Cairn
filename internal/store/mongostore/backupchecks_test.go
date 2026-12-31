package mongostore

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestBackupChecks(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or limited to one database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_checks_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.db.Drop(ctx); _ = s.Close(ctx) }()
	b := core.Backup{Ref: core.SourceRef{System: "s3", Instance: "x", ID: "a.tar.gz"}, Size: 7, CreatedAt: time.Now()}
	c := store.BackupCheck{Target: "pterodactyl:p:1", Backup: b.Ref.String(), Size: 7, Made: b.CreatedAt.UTC().Truncate(time.Millisecond), State: store.BackupUnread}
	for _, st := range []store.BackupCheckState{store.BackupUnread, store.BackupSound} { // the second replaces the first
		c.State, c.Files = st, 3
		if err := s.SaveBackupCheck(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.BackupChecks(ctx)
	if err != nil || len(list) != 1 || !list[0].Of(b) || list[0].State != store.BackupSound || list[0].Files != 3 {
		t.Errorf("checks: %+v, %v", list, err)
	}
	if err := s.DeleteBackupCheck(ctx, c.Target); err != nil {
		t.Fatal(err)
	}
	if list, _ = s.BackupChecks(ctx); len(list) != 0 {
		t.Errorf("deleted: %+v", list)
	}
}
