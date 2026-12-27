package memory

import (
	"context"
	"slices"
	"sync"

	"github.com/kenyrb974/cairn/internal/store"
)

type restoreTests struct {
	restoreMu   sync.Mutex
	restoreList []store.RestoreTest
}

func (s *restoreTests) SaveRestoreTest(_ context.Context, r store.RestoreTest) error {
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	s.restoreList = append(s.restoreList, r)
	return nil
}

func (s *restoreTests) RestoreTests(_ context.Context, limit int) ([]store.RestoreTest, error) {
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	out := slices.Clone(s.restoreList)
	slices.SortStableFunc(out, func(a, b store.RestoreTest) int { return b.At.Compare(a.At) })
	return out[:min(limit, len(out))], nil
}
