package store

import (
	"context"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

type BackupCheckState string

const (
	BackupSound   BackupCheckState = "ok"
	BackupDamaged BackupCheckState = "damaged"
	BackupUnread  BackupCheckState = "unread" // could not be read to its end: nothing is known
)

// BackupCheck is the last backup of a server that Cairn tried to read whole.
type BackupCheck struct {
	Target string           `json:"target" bson:"_id"` // reference of the server
	Backup string           `json:"backup" bson:"backup"`
	Made   time.Time        `json:"made" bson:"made"` // with Size, tells a file that was replaced
	Size   int64            `json:"size" bson:"size"`
	At     time.Time        `json:"at" bson:"at"`
	State  BackupCheckState `json:"state" bson:"state"`
	Detail string           `json:"detail,omitempty" bson:"detail,omitempty"`
	Files  int              `json:"files" bson:"files"`
	Bytes  int64            `json:"bytes" bson:"bytes"` // unpacked
	Took   time.Duration    `json:"took_ns" bson:"took_ns"`
}

// Of tells whether this check is about b as it is now.
func (c BackupCheck) Of(b core.Backup) bool {
	return c.Backup == b.Ref.String() && c.Size == b.Size && c.Made.Equal(b.CreatedAt.Truncate(time.Millisecond))
}

type BackupCheckStore interface {
	BackupChecks(ctx context.Context) ([]BackupCheck, error)
	SaveBackupCheck(ctx context.Context, c BackupCheck) error
	DeleteBackupCheck(ctx context.Context, target string) error
}
