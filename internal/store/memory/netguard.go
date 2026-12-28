package memory

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/netguard"
	"github.com/kenyrb974/cairn/internal/store"
)

type netguards struct {
	mu    sync.Mutex
	nodes []store.NetNode
	links []store.NetLink
}

func (s *netguards) CreateNetNode(_ context.Context, n store.NetNode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.nodes, func(x store.NetNode) bool { return x.Node == n.Node && x.RevokedAt == nil }) {
		return store.ErrNetNodeExists
	}
	s.nodes = append(s.nodes, n)
	return nil
}

func (s *netguards) NetNodeByID(_ context.Context, id string) (store.NetNode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.nodes, func(x store.NetNode) bool { return x.ID == id }); i >= 0 {
		return s.nodes[i], nil
	}
	return store.NetNode{}, store.ErrNotFound
}

func (s *netguards) NetNodes(context.Context) ([]store.NetNode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.DeleteFunc(slices.Clone(s.nodes), func(x store.NetNode) bool { return x.RevokedAt != nil })
	slices.SortFunc(out, func(a, b store.NetNode) int { return strings.Compare(a.Name+"\x00"+a.ID, b.Name+"\x00"+b.ID) })
	return out, nil
}

func (s *netguards) RevokeNetNode(_ context.Context, id string, at time.Time) error {
	return s.change(id, func(n *store.NetNode) { n.RevokedAt = &at })
}

func (s *netguards) SaveNetReport(_ context.Context, id string, r netguard.Report, at time.Time) error {
	return s.change(id, func(n *store.NetNode) { n.Report, n.SeenAt = r, at })
}

func (s *netguards) change(id string, do func(*store.NetNode)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.nodes, func(x store.NetNode) bool { return x.ID == id && x.RevokedAt == nil })
	if i < 0 {
		return store.ErrNotFound
	}
	do(&s.nodes[i])
	return nil
}

func (s *netguards) CreateNetLink(_ context.Context, l store.NetLink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.links, func(x store.NetLink) bool { return x.Key() == l.Key() }) {
		return store.ErrNetLinkExists
	}
	s.links = append(s.links, l)
	return nil
}

func (s *netguards) NetLinks(context.Context) ([]store.NetLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.links), nil
}

func (s *netguards) DeleteNetLink(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.links)
	if s.links = slices.DeleteFunc(s.links, func(x store.NetLink) bool { return x.ID == id }); len(s.links) == n {
		return store.ErrNotFound
	}
	return nil
}
