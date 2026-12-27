package capacity

import (
	"cmp"
	"context"
	"slices"
	"sync"
)

// MemoryMarks keeps the marks in memory, for the tests and the demo.
type MemoryMarks struct {
	mu    sync.Mutex
	marks []Mark
}

func (s *MemoryMarks) RoomMarks(_ context.Context, since string) ([]Mark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.DeleteFunc(slices.Clone(s.marks), func(m Mark) bool { return m.Week < since })
	slices.SortFunc(out, func(a, b Mark) int { return cmp.Or(cmp.Compare(a.Week, b.Week), cmp.Compare(a.Node, b.Node)) })
	return out, nil
}

func (s *MemoryMarks) SaveRoomMark(_ context.Context, m Mark) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marks = slices.DeleteFunc(s.marks, func(x Mark) bool { return x.Week == m.Week && x.Node == m.Node })
	s.marks = append(s.marks, m)
	return nil
}
