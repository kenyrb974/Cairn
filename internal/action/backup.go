package action

import (
	"context"
	"errors"
	"fmt"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

const (
	MakeBackup     Op = "backup.create"
	RestoreBackup  Op = "backup.restore"
	DownloadBackup Op = "backup.download"
	LockBackup     Op = "backup.lock"
	UnlockBackup   Op = "backup.unlock"
)

var (
	// ErrBusyServer: suspended, being installed, moved or restored.
	ErrBusyServer = errors.New("the server is suspended, or its panel is working on it")
	ErrFull       = errors.New("the server has all the backups its panel allows")
	ErrNoBackup   = errors.New("this backup is not one of this server, or is gone")
)

// BackupRunner works on the backups a panel keeps of one server. Whoever
// calls it has asked for the consent it needs: there is no Confirm here.
type BackupRunner struct {
	Runner
	Server string // SourceRef string
	Place  core.Vault
}

// Make waits for the end of a new backup and gives its number in the panel.
func (r *BackupRunner) Make(ctx context.Context, name string) (id string, err error) {
	err = r.run(ctx, MakeBackup, name, func(st core.PlaceState) error {
		if st.Snapshots <= 0 {
			return ErrFull
		}
		return nil
	}, func(ctx context.Context) error {
		id, err = r.Place.Snapshot(ctx, name)
		return err
	})
	return id, err
}

// Restore puts the server back as it was in this backup, and waits. up says
// whether it was running just before.
func (r *BackupRunner) Restore(ctx context.Context, id string) (up bool, err error) {
	err = r.run(ctx, RestoreBackup, id, func(st core.PlaceState) error {
		up = st.Power == "running" || st.Power == "starting"
		return r.has(ctx, id)
	}, func(ctx context.Context) error { return r.Place.RestoreSnapshot(ctx, id) })
	return up, err
}

// Lock has the panel refuse to delete a backup, or accept it again.
func (r *BackupRunner) Lock(ctx context.Context, id string, locked bool) error {
	l, ok := r.Place.(core.Locker)
	if !ok {
		return ErrNotCapable
	}
	op := UnlockBackup
	if locked {
		op = LockBackup
	}
	return r.run(ctx, op, id, func(core.PlaceState) error { return r.has(ctx, id) },
		func(ctx context.Context) error { return l.SetSnapshotLock(ctx, id, locked) })
}

// Link gives an address to download a backup from. It is a secret for as
// long as it works: it goes in no log.
func (r *BackupRunner) Link(ctx context.Context, id string) (string, error) {
	l, ok := r.Place.(core.Linker)
	if !ok {
		return "", ErrNotCapable
	}
	if err := r.has(ctx, id); err != nil {
		return "", err
	}
	op := newOpID()
	if err := r.audit(ctx, op, r.Server, DownloadBackup, store.StepIntent, id); err != nil {
		return "", fmt.Errorf("audit log unavailable, nothing was done: %w", err)
	}
	link, err := l.SnapshotURL(ctx, id)
	if err != nil {
		r.audit(ctx, op, r.Server, DownloadBackup, store.StepFailed, err.Error())
		return "", err
	}
	return link, r.audit(ctx, op, r.Server, DownloadBackup, store.StepDone, id)
}

func (r *BackupRunner) has(ctx context.Context, id string) error {
	ok, err := r.Place.HasSnapshot(ctx, id)
	if err == nil && !ok {
		err = ErrNoBackup
	}
	return err
}

func (r *BackupRunner) run(ctx context.Context, op Op, detail string, check func(core.PlaceState) error, do func(context.Context) error) error {
	if r.Actor == "" {
		return errors.New("actor is required for the audit log")
	}
	release, err := r.reserve(ctx, r.Server)
	if err != nil {
		return err
	}
	defer release()
	st, err := r.Place.State(ctx)
	if err != nil {
		return err
	}
	if st.Busy {
		return ErrBusyServer
	}
	if err := check(st); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stopped, nothing was done: %w", err)
	}
	opID := newOpID()
	if err := r.audit(ctx, opID, r.Server, op, store.StepIntent, detail); err != nil {
		return fmt.Errorf("audit log unavailable, nothing was done: %w", err)
	}
	err = do(ctx)
	switch {
	case err == nil:
		return r.audit(ctx, opID, r.Server, op, store.StepDone, detail)
	case errors.Is(err, core.ErrFailedThere), refused(err) && !errors.Is(err, core.ErrAccepted) && !errors.Is(err, core.ErrUnconfirmed):
		r.audit(ctx, opID, r.Server, op, store.StepFailed, err.Error())
		return err
	}
	r.audit(ctx, opID, r.Server, op, store.StepUnknown, err.Error())
	return fmt.Errorf("%w: %w", ErrUnknownOutcome, err)
}
