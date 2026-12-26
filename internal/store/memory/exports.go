package memory

import (
	"context"
	"slices"
	"sync"

	"github.com/kenyrb974/cairn/internal/store"
)

type exports struct {
	exMu    sync.Mutex
	exports []store.Export
}

func (s *exports) AddExport(_ context.Context, e store.Export) error {
	s.exMu.Lock()
	defer s.exMu.Unlock()
	if slices.ContainsFunc(s.exports, func(x store.Export) bool { return x.Open() && x.Server == e.Server }) {
		return store.ErrConflict
	}
	s.exports = append(s.exports, e)
	return nil
}

func (s *exports) Export(_ context.Context, id string) (store.Export, error) {
	s.exMu.Lock()
	defer s.exMu.Unlock()
	for _, x := range s.exports {
		if x.ID == id {
			return x, nil
		}
	}
	return store.Export{}, store.ErrNotFound
}

func (s *exports) Exports(_ context.Context, limit int) ([]store.Export, error) {
	s.exMu.Lock()
	defer s.exMu.Unlock()
	out := slices.Clone(s.exports)
	slices.Reverse(out)
	return out[:min(limit, len(out))], nil
}

func (s *exports) SaveExport(_ context.Context, e store.Export) (store.Export, error) {
	s.exMu.Lock()
	defer s.exMu.Unlock()
	for i, x := range s.exports {
		if x.ID == e.ID && x.Rev == e.Rev {
			e.Rev++
			s.exports[i] = e
			return e, nil
		}
	}
	return e, store.ErrConflict
}
