package action

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
)

const (
	MakeBackup     Op = "backup.create"
	RestoreBackup  Op = "backup.restore"
	DownloadBackup Op = "backup.download"
	LockBackup     Op = "backup.lock"
	UnlockBackup   Op = "backup.unlock"
	DeleteBackup   Op = "backup.delete"
)

var (
	// ErrBusyServer: suspended, being installed, moved or restored.
	ErrBusyServer = errors.New("the server is suspended, or its panel is working on it")
	ErrFull       = errors.New("the server has all the backups its panel allows")
	// ErrTooSoon: the panel limits how many requests follow each other.
	ErrTooSoon  = errors.New("the panel refuses so many in a row, for now")
	ErrNoBackup = errors.New("this backup is not one of this server, or is gone")
)

// Pterodactyl and Pelican make two backups of a server every ten minutes,
// unless their administrator chose something else.
const (
	soonCount = 2
	soonSpan  = 10 * time.Minute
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

// Rotate makes a new backup, then deletes the oldest of mine beyond keep, the
// new one included. mine are the ones whoever asks made before: no other is
// ever deleted, nor one that is protected, nor the last good one. When the
// panel has no room left, the oldest goes first, if keep are already there.
// left says why some that should be gone are not.
func (r *BackupRunner) Rotate(ctx context.Context, name string, mine []string, keep int) (id string, gone int, left, err error) {
	pr, ok := r.Place.(core.Pruner)
	if !ok || keep < 1 {
		id, err = r.Make(ctx, name)
		if !ok && err == nil {
			left = ErrNotCapable
		}
		return id, 0, left, err
	}
	first := ""
	err = r.run(ctx, MakeBackup, name, func(st core.PlaceState) error {
		if st.Snapshots > 0 {
			return nil
		}
		list, err := pr.Snapshots(ctx)
		if err != nil {
			return err
		}
		// The panel only refuses once the oldest is gone: look before.
		since, recent := r.Now().Add(-soonSpan), 0
		for _, s := range list {
			if s.At.After(since) {
				recent++
			}
		}
		if old := surplus(list, mine, keep-1); len(old) > 0 {
			if recent >= soonCount {
				return ErrTooSoon
			}
			first = old[0]
			return nil
		}
		return ErrFull
	}, func(ctx context.Context) error {
		if first != "" {
			if err := r.remove(ctx, pr, first); err != nil {
				return err
			}
			gone++
		}
		if id, err = r.Place.Snapshot(ctx, name); err != nil {
			return err
		}
		// The new one is made whatever happens next.
		list, err := pr.Snapshots(ctx)
		if err != nil {
			left = err
			return nil
		}
		if !slices.ContainsFunc(list, func(s core.Snapshot) bool { return s.ID == id && s.Good }) {
			left = errors.New("the new backup is not in the list of the panel")
			return nil
		}
		for _, old := range surplus(list, append([]string{id}, mine...), keep) {
			if old == id {
				continue
			}
			if left = r.remove(ctx, pr, old); left != nil {
				return nil
			}
			gone++
		}
		return nil
	})
	return id, gone, left, err
}

// surplus gives the oldest of mine beyond keep, oldest first. The last good
// backup of the server is never one, whoever made it.
func surplus(list []core.Snapshot, mine []string, keep int) (out []string) {
	list = slices.DeleteFunc(slices.Clone(list), func(s core.Snapshot) bool { return !s.Good })
	slices.SortStableFunc(list, func(a, b core.Snapshot) int { return b.At.Compare(a.At) })
	for i, s := range list {
		if s.Locked || !slices.Contains(mine, s.ID) {
			continue
		}
		if keep--; keep < 0 && i > 0 {
			out = append(out, s.ID)
		}
	}
	slices.Reverse(out)
	return out
}

func (r *BackupRunner) remove(ctx context.Context, pr core.Pruner, id string) error {
	op := newOpID()
	if err := r.audit(ctx, op, r.Server, DeleteBackup, store.StepIntent, id); err != nil {
		return &core.Refusal{Reason: "audit log unavailable: " + err.Error()}
	}
	if err := pr.DeleteSnapshot(ctx, id); err != nil {
		step := store.StepUnknown
		if refused(err) {
			step = store.StepFailed
		}
		r.audit(ctx, op, r.Server, DeleteBackup, step, err.Error())
		return err
	}
	return r.audit(ctx, op, r.Server, DeleteBackup, store.StepDone, id)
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
		return tooSoon(err)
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
		return tooSoon(err)
	}
	r.audit(ctx, opID, r.Server, op, store.StepUnknown, err.Error())
	return fmt.Errorf("%w: %w", ErrUnknownOutcome, err)
}

// tooSoon names the refusal of a panel that was asked too often.
func tooSoon(err error) error {
	var se *httpx.StatusError
	if errors.As(err, &se) && se.Code == http.StatusTooManyRequests {
		return fmt.Errorf("%w: %w", ErrTooSoon, err)
	}
	return err
}
