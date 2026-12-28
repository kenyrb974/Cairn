package core

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	// ErrAccepted: the system took the order, then its end was not seen.
	ErrAccepted = errors.New("accepted, but its end was not seen")
	// ErrUnconfirmed: it ended, and the system does not say how.
	ErrUnconfirmed = errors.New("ended, but the system does not say whether it worked")
	// ErrFailedThere: the system tried, and says that it failed.
	ErrFailedThere = errors.New("the system says that it failed")
)

// Refusal is what a system said when it refused an order and did nothing.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return "refused, nothing was done: " + r.Reason }

// Mover is implemented by the panels whose servers can be copied to
// another server, on the same panel or not.
type Mover interface {
	Place(ctx context.Context, srv Server) (Place, error)
}

// Source is the files of one server, to read. A snapshot is a whole copy
// its system keeps, read as a tar.gz.
type Source interface {
	State(ctx context.Context) (PlaceState, error)
	// Snapshot makes a copy and waits for its end. Nothing in the server
	// changes.
	Snapshot(ctx context.Context, name string) (id string, err error)
	// HasSnapshot: this one still exists, whole.
	HasSnapshot(ctx context.Context, id string) (bool, error)
	OpenSnapshot(ctx context.Context, id string) (io.ReadCloser, error)
	DeleteSnapshot(ctx context.Context, id string) error
}

// Linker is a Source whose snapshots can be downloaded by someone else, from
// an address that works for a few minutes and opens nothing else.
type Linker interface {
	SnapshotURL(ctx context.Context, id string) (string, error)
}

// Locker is a Vault whose system refuses to delete the snapshots that are
// locked.
type Locker interface {
	// SetSnapshotLock changes nothing when it is already so.
	SetSnapshotLock(ctx context.Context, id string, locked bool) error
}

// Pruner is a Vault that lists its snapshots as they are now, and deletes one.
type Pruner interface {
	Snapshots(ctx context.Context) ([]Snapshot, error)
	DeleteSnapshot(ctx context.Context, id string) error
}

type Snapshot struct {
	ID     string
	At     time.Time
	Good   bool // ended, and its system says that it worked
	Locked bool // see Locker
}

// Vault is the snapshots a system keeps of one server.
type Vault interface {
	State(ctx context.Context) (PlaceState, error)
	Snapshot(ctx context.Context, name string) (id string, err error)
	HasSnapshot(ctx context.Context, id string) (bool, error)
	RestoreSnapshot(ctx context.Context, id string) error
}

// Place is the files of one server that can also receive some.
type Place interface {
	Source
	// RestoreSnapshot puts the server back as it was, whatever was added
	// since, and waits for the end. The server is left stopped.
	RestoreSnapshot(ctx context.Context, id string) error
	// Unpack writes the files of a tar.gz over those of the server.
	Unpack(ctx context.Context, size int64, r io.Reader) error
}

// FolderRemover is a Place where a folder Cairn wrote can be taken away again.
type FolderRemover interface {
	// RemoveFolder is not an error when it is already gone.
	RemoveFolder(ctx context.Context, name string) error
}

// PathRemover is a Place where files and folders can be deleted, by their
// path from the root. One that is already gone is not an error.
type PathRemover interface {
	RemovePaths(ctx context.Context, paths []string) error
}

// Lister tells what is at the root of a Place, by name.
type Lister interface {
	TopNames(ctx context.Context) ([]string, error)
}

// PlaceState is what the system says now.
type PlaceState struct {
	Power     string // running, starting, stopping, offline
	Busy      bool   // suspended, being installed, moved or restored
	DiskUsed  int64  // as last measured, which may be before what is there now
	DiskTotal int64  // 0: no limit
	Snapshots int    // how many more it accepts
	Databases int    // that a copy of the files leaves behind, as far as known
	// DatabaseRoom is how many more it accepts, -1 without a limit.
	DatabaseRoom int
	MaxPiece     int64 // the biggest tar.gz Unpack takes, 0 when any
}
