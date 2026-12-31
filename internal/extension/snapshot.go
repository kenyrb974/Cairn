package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kenyrb974/cairn/internal/store"
)

// Before an updated extension starts for the first time, its data is
// copied to a file. Going back to the former version may then also bring
// back the data as that version knew it.

const allKeys = 1 << 30 // the quota bounds them

type snapshot struct {
	From string                     `json:"from"` // version that wrote the data
	To   string                     `json:"to"`   // version about to start
	Data map[string]json.RawMessage `json:"data"`
}

func snapshotPath(dir, id string) string { return filepath.Join(dir, "data-copies", id+".json") }

func readSnapshot(dir, id string) (*snapshot, error) {
	raw, err := os.ReadFile(snapshotPath(dir, id))
	if err != nil {
		return nil, err
	}
	var s snapshot
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("copie des données illisible : %w", err)
	}
	return &s, nil
}

// hasSnapshot: going back from e.Version can bring its data back.
func hasSnapshot(dir string, e store.Extension) bool {
	s, err := readSnapshot(dir, e.ID)
	return err == nil && s.To == e.Version && s.From == e.Previous
}

// HasDataCopy reports whether a rollback can restore the data too.
func (a *Admin) HasDataCopy(e store.Extension) bool { return hasSnapshot(a.Dir, e) }

// prepareData runs while the extension is stopped, just before a start.
func (s *Supervisor) prepareData(ctx context.Context, e store.Extension) error {
	if e.RestoreData {
		restored, err := s.restoreData(ctx, e)
		if err != nil {
			return err
		}
		// Another version may have been installed since: it keeps its own copy.
		return s.prepareData(ctx, restored)
	}
	if e.Previous == "" {
		// Nothing to go back to: a copy left by an earlier update is stale.
		if err := os.Remove(snapshotPath(s.Dir, e.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if hasSnapshot(s.Dir, e) {
		return nil // made before the first start of this version
	}
	snap := snapshot{From: e.Previous, To: e.Version, Data: map[string]json.RawMessage{}}
	keys, err := s.Store.ExtensionKeys(ctx, e.ID, "", allKeys)
	if err != nil {
		return err
	}
	for _, k := range keys {
		v, err := s.Store.ExtensionData(ctx, e.ID, k)
		if err != nil {
			return err
		}
		snap.Data[k] = v
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	path := snapshotPath(s.Dir, e.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", raw, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// restoreData can be interrupted and done again: the copy only goes away
// once the decision is marked as carried out.
func (s *Supervisor) restoreData(ctx context.Context, e store.Extension) (store.Extension, error) {
	snap, err := readSnapshot(s.Dir, e.ID)
	if err != nil {
		return e, err
	}
	if snap.From != e.Version && snap.From != e.Previous {
		return e, fmt.Errorf("la copie vient de la version %s", snap.From)
	}
	keys, err := s.Store.ExtensionKeys(ctx, e.ID, "", allKeys)
	if err != nil {
		return e, err
	}
	for _, k := range keys { // first, to stay within the quota
		if _, keep := snap.Data[k]; !keep {
			if err := s.Store.DeleteExtensionData(ctx, e.ID, k); err != nil {
				return e, err
			}
		}
	}
	for k, v := range snap.Data {
		if err := s.Store.SetExtensionData(ctx, e.ID, k, v, 2*portalQuota); err != nil {
			return e, err
		}
	}
	done, err := change(ctx, s.Store, e.ID, func(e *store.Extension) error { e.RestoreData = false; return nil })
	if err != nil {
		return e, err
	}
	_ = os.Remove(snapshotPath(s.Dir, e.ID))
	e.RestoreData = done.RestoreData // the rest stays as this start knows it
	return e, nil
}
