package memory

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

type consoleSessions struct {
	sessionMu sync.Mutex
	sessions  map[string]store.ConsoleSession
}

func (s *consoleSessions) CreateConsoleSession(_ context.Context, x store.ConsoleSession) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.sessions == nil {
		s.sessions = map[string]store.ConsoleSession{}
	}
	s.sessions[x.Hash] = x
	return nil
}

func (s *consoleSessions) ConsoleSession(_ context.Context, hash string) (store.ConsoleSession, error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	x, ok := s.sessions[hash]
	if !ok {
		return x, store.ErrNotFound
	}
	return x, nil
}

func (s *consoleSessions) ConsoleSessionSeen(_ context.Context, hash string, seen, expires time.Time) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	x, ok := s.sessions[hash]
	if !ok {
		return store.ErrNotFound
	}
	x.Seen, x.Expires = seen, expires
	s.sessions[hash] = x
	return nil
}

func (s *consoleSessions) ConsoleSessionsFrom(_ context.Context, issuer string) ([]store.ConsoleSession, error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	var out []store.ConsoleSession
	for _, x := range s.sessions {
		if x.Issuer == issuer {
			out = append(out, x)
		}
	}
	return out, nil
}

func (s *consoleSessions) EndConsoleSession(_ context.Context, hash string) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	delete(s.sessions, hash)
	return nil
}

func (s *consoleSessions) EndConsoleSessionsOf(_ context.Context, user string) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	maps.DeleteFunc(s.sessions, func(_ string, x store.ConsoleSession) bool { return x.User == user })
	return nil
}
