package memory

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

func (s *extensions) QueueEvents(_ context.Context, list []store.ExtensionEvent) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	if s.events == nil {
		s.events = map[string]store.ExtensionEvent{}
	}
	for _, e := range list {
		if _, ok := s.events[e.Key]; !ok {
			e.Needs = slices.Clone(e.Needs)
			s.events[e.Key] = e
		}
	}
	return nil
}

// eventsOf lists by order of delivery. extMu is held.
func (s *extensions) eventsOf(ext, state string) (out []store.ExtensionEvent) {
	for _, e := range s.events {
		if e.Extension == ext && e.State == state {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b store.ExtensionEvent) int { return cmp.Compare(a.Seq, b.Seq) })
	return out
}

func (s *extensions) TrimEvents(_ context.Context, ext, state string, keep int) (int, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	list := s.eventsOf(ext, state)
	n := max(len(list)-keep, 0)
	for _, e := range list[:n] {
		delete(s.events, e.Key)
	}
	return n, nil
}

func (s *extensions) NextEvent(_ context.Context, ext string) (store.ExtensionEvent, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	if list := s.eventsOf(ext, store.EventWaiting); len(list) > 0 {
		return list[0], nil
	}
	return store.ExtensionEvent{}, store.ErrNotFound
}

func (s *extensions) TryEvent(_ context.Context, key string) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	if e, ok := s.events[key]; ok {
		e.Tries++
		s.events[key] = e
	}
	return nil
}

func (s *extensions) EndEvent(_ context.Context, key, state, reason string, at time.Time) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	e, ok := s.events[key]
	if !ok || e.State != store.EventWaiting {
		return nil
	}
	e.State, e.Error, e.EndedAt, e.ExpireAt = state, reason, at, store.EventExpiry(state, at)
	if state == store.EventDone {
		e.Body = ""
	}
	s.events[key] = e
	return nil
}

func (s *extensions) ExtensionEvents(_ context.Context, ext, state string, limit int) ([]store.ExtensionEvent, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	list := s.eventsOf(ext, state)
	slices.Reverse(list)
	return list[:min(len(list), limit)], nil
}

func (s *extensions) CountEvents(_ context.Context, ext, state string) (int, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	return len(s.eventsOf(ext, state)), nil
}

func (s *extensions) RetryEvent(_ context.Context, key string, seq int64, at time.Time) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	e, ok := s.events[key]
	if !ok || e.State != store.EventFailed {
		return store.ErrNotFound
	}
	e.State, e.Seq, e.Tries, e.Error, e.EndedAt, e.ExpireAt = store.EventWaiting, seq, 0, "", time.Time{}, store.EventExpiry(store.EventWaiting, at)
	s.events[key] = e
	return nil
}

func (s *extensions) DropEvent(_ context.Context, key string) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	if s.events[key].State != store.EventFailed {
		return store.ErrNotFound
	}
	delete(s.events, key)
	return nil
}

func (s *extensions) EventCursor(context.Context) (time.Time, error) {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	if s.cursor.IsZero() {
		return s.cursor, store.ErrNotFound
	}
	return s.cursor, nil
}

func (s *extensions) SetEventCursor(_ context.Context, at time.Time) error {
	s.extMu.Lock()
	defer s.extMu.Unlock()
	s.cursor = at
	return nil
}
