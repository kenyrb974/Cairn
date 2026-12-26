package memory

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func (s *Store) CloudflareAccounts(context.Context) ([]store.CloudflareAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.cloudflare), nil
}

func (s *Store) AddCloudflareAccount(_ context.Context, a store.CloudflareAccount) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.cloudflare, func(x store.CloudflareAccount) bool { return x.Name == a.Name }) {
		return store.ErrAccountExists
	}
	s.cloudflare = append(s.cloudflare, a)
	return nil
}

func (s *Store) DeleteCloudflareAccount(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.cloudflare)
	s.cloudflare = slices.DeleteFunc(s.cloudflare, func(x store.CloudflareAccount) bool { return x.Name == name })
	if len(s.cloudflare) == n {
		return store.ErrNotFound
	}
	return nil
}

func (s *Store) HostLinks(context.Context) ([]store.HostLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.hostLinks), nil
}

// PortalIndex goes through JSON, as in a database.
func (s *Store) PortalIndex(ctx context.Context) (*tenant.Index, error) {
	inv, err := s.LatestInventory(ctx)
	if err != nil {
		return nil, err
	}
	links, err := s.HostLinks(ctx)
	if err != nil {
		return nil, err
	}
	set, err := s.PortalSettings(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(tenant.NewIndex(inv, store.ManualHosts(links), set.Panels))
	if err != nil {
		return nil, err
	}
	var ix tenant.Index
	return &ix, json.Unmarshal(raw, &ix)
}

func (s *Store) SetHostLink(ctx context.Context, l store.HostLink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hostLinks = slices.DeleteFunc(s.hostLinks, func(x store.HostLink) bool { return x.Host == l.Host })
	s.hostLinks = append(s.hostLinks, l)
	return nil
}

func (s *Store) DeleteHostLink(_ context.Context, host string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hostLinks = slices.DeleteFunc(s.hostLinks, func(x store.HostLink) bool { return x.Host == host })
	return nil
}
