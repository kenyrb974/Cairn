package memory

import (
	"context"
	"sync"

	"github.com/kenyrb974/cairn/internal/brand"
)

type brands struct {
	mu  sync.Mutex
	set brand.Brand
}

func (s *brands) Brand(context.Context) (brand.Brand, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.set, nil
}

func (s *brands) SaveBrand(_ context.Context, b brand.Brand) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.set = b
	return nil
}
