package growth

import (
	"context"
	"slices"
	"strings"
	"sync"
)

// Memory is an in-memory Store for tests.
type Memory struct {
	mu    sync.Mutex
	marks []Mark
}

func (s *Memory) GrowthMarks(context.Context) ([]Mark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.marks)
	slices.SortStableFunc(out, func(a, b Mark) int { return strings.Compare(a.Month+a.Source, b.Month+b.Source) })
	return out, nil
}

func (s *Memory) SaveGrowthMark(_ context.Context, m Mark) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.marks, func(x Mark) bool { return x.Month == m.Month && x.Source == m.Source })
	if i < 0 {
		s.marks = append(s.marks, m)
	} else {
		s.marks[i] = m
	}
	return nil
}
