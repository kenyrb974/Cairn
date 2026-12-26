package memory

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/kenyrb974/cairn/internal/store"
)

type runbooks struct {
	rbMu sync.Mutex
	rbs  []store.Runbook
	uses []store.RunbookUse
}

func (s *runbooks) Runbooks(context.Context) ([]store.Runbook, error) {
	s.rbMu.Lock()
	defer s.rbMu.Unlock()
	out := slices.Clone(s.rbs)
	slices.SortFunc(out, func(a, b store.Runbook) int { return strings.Compare(a.Title, b.Title) })
	return out, nil
}

func (s *runbooks) RunbookByID(_ context.Context, id string) (store.Runbook, error) {
	s.rbMu.Lock()
	defer s.rbMu.Unlock()
	for _, r := range s.rbs {
		if r.ID == id {
			return r, nil
		}
	}
	return store.Runbook{}, store.ErrNotFound
}

func (s *runbooks) SaveRunbook(_ context.Context, r store.Runbook) error {
	s.rbMu.Lock()
	defer s.rbMu.Unlock()
	i := slices.IndexFunc(s.rbs, func(x store.Runbook) bool { return x.ID == r.ID })
	switch {
	case i < 0 && r.Rev == 0:
		r.Rev = 1
		s.rbs = append(s.rbs, r)
	case i >= 0 && s.rbs[i].Rev == r.Rev:
		r.Rev++
		s.rbs[i] = r
	default:
		return store.ErrConflict
	}
	return nil
}

func (s *runbooks) DeleteRunbook(_ context.Context, id string) error {
	s.rbMu.Lock()
	defer s.rbMu.Unlock()
	n := len(s.rbs)
	if s.rbs = slices.DeleteFunc(s.rbs, func(x store.Runbook) bool { return x.ID == id }); len(s.rbs) == n {
		return store.ErrNotFound
	}
	return nil
}

func copyUse(u store.RunbookUse) store.RunbookUse { u.Steps = slices.Clone(u.Steps); return u }

func (s *runbooks) RunbookUses(_ context.Context, limit int) ([]store.RunbookUse, error) {
	s.rbMu.Lock()
	defer s.rbMu.Unlock()
	var out []store.RunbookUse
	for i := len(s.uses) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, copyUse(s.uses[i]))
	}
	return out, nil
}

func (s *runbooks) RunbookUse(_ context.Context, id string) (store.RunbookUse, error) {
	s.rbMu.Lock()
	defer s.rbMu.Unlock()
	for _, u := range s.uses {
		if u.ID == id {
			return copyUse(u), nil
		}
	}
	return store.RunbookUse{}, store.ErrNotFound
}

func (s *runbooks) OpenRunbookUse(_ context.Context, rule, runbook string) (store.RunbookUse, error) {
	s.rbMu.Lock()
	defer s.rbMu.Unlock()
	for _, u := range s.uses {
		if u.Rule == rule && u.Runbook == runbook && u.EndedAt == nil {
			return copyUse(u), nil
		}
	}
	return store.RunbookUse{}, store.ErrNotFound
}

func (s *runbooks) SaveRunbookUse(_ context.Context, u store.RunbookUse) error {
	s.rbMu.Lock()
	defer s.rbMu.Unlock()
	u = copyUse(u)
	i := slices.IndexFunc(s.uses, func(x store.RunbookUse) bool { return x.ID == u.ID })
	switch {
	case i < 0 && u.Rev == 0:
		u.Rev = 1
		s.uses = append(s.uses, u)
	case i >= 0 && s.uses[i].Rev == u.Rev:
		u.Rev++
		s.uses[i] = u
	default:
		return store.ErrConflict
	}
	return nil
}
