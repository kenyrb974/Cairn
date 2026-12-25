package mongostore

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/store"
)

// The brand is a second document of portal_settings: the console writes it,
// and the reduced account of the portal may already read that collection.

func (s *Store) Brand(ctx context.Context) (brand.Brand, error) {
	v, err := one[brand.Brand](ctx, s.db.Collection("portal_settings"), by("_id", "brand"))
	if errors.Is(err, store.ErrNotFound) {
		return brand.Brand{}, nil
	}
	return v, err
}

func (s *Store) SaveBrand(ctx context.Context, b brand.Brand) error {
	_, err := s.db.Collection("portal_settings").ReplaceOne(ctx, by("_id", "brand"), b, options.Replace().SetUpsert(true))
	return err
}
