package memory

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/agent"
	"github.com/kenyrb974/cairn/internal/store"
)

type agents struct {
	mu   sync.Mutex
	list []store.Agent
}

func (s *agents) CreateAgent(_ context.Context, a store.Agent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.list, func(x store.Agent) bool { return x.Machine == a.Machine && x.RevokedAt == nil }) {
		return store.ErrAgentExists
	}
	s.list = append(s.list, a)
	return nil
}

func (s *agents) AgentByID(_ context.Context, id string) (store.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.list, func(x store.Agent) bool { return x.ID == id }); i >= 0 {
		return s.list[i], nil
	}
	return store.Agent{}, store.ErrNotFound
}

func (s *agents) Agents(context.Context) ([]store.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.DeleteFunc(slices.Clone(s.list), func(x store.Agent) bool { return x.RevokedAt != nil })
	slices.SortFunc(out, func(a, b store.Agent) int { return strings.Compare(a.Name+"\x00"+a.ID, b.Name+"\x00"+b.ID) })
	return out, nil
}

func (s *agents) RevokeAgent(_ context.Context, id string, at time.Time) error {
	return s.change(id, func(a *store.Agent) { a.RevokedAt = &at })
}

func (s *agents) SaveReport(_ context.Context, id string, r agent.Report, at time.Time) error {
	return s.change(id, func(a *store.Agent) { a.Report, a.SeenAt = r, at })
}

func (s *agents) change(id string, do func(*store.Agent)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.list, func(x store.Agent) bool { return x.ID == id && x.RevokedAt == nil })
	if i < 0 {
		return store.ErrNotFound
	}
	do(&s.list[i])
	return nil
}
