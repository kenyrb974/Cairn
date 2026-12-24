package memory

import (
	"context"
	"slices"

	"github.com/kenyrb974/cairn/internal/store"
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
