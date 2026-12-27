package store

import (
	"context"
	"time"
)

// RestoreTest is one try at restoring a backup of Cairn, next to the real
// data. They are kept: they prove that the backups can be used.
type RestoreTest struct {
	At        time.Time     `json:"at" bson:"at"`
	Backup    string        `json:"backup" bson:"backup"` // file name
	OK        bool          `json:"ok" bson:"ok"`
	Detail    string        `json:"detail,omitempty" bson:"detail,omitempty"`
	Documents int           `json:"documents" bson:"documents"`
	Took      time.Duration `json:"took_ns" bson:"took_ns"` // to load, index and check: not to make the backup
}

type RestoreTestStore interface {
	SaveRestoreTest(ctx context.Context, r RestoreTest) error
	RestoreTests(ctx context.Context, limit int) ([]RestoreTest, error) // newest first
}
