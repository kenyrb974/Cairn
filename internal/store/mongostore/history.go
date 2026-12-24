package mongostore

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

func (s *Store) InventoryAt(ctx context.Context, t time.Time) (*core.Inventory, error) {
	find := func(filter bson.D, order int) (*core.Inventory, error) {
		var d inventoryDoc
		err := s.db.Collection("inventories").
			FindOne(ctx, filter, options.FindOne().SetSort(bson.D{{Key: "collected_at", Value: order}})).
			Decode(&d)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, store.ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		var inv core.Inventory
		if err := json.Unmarshal([]byte(d.JSON), &inv); err != nil {
			return nil, err
		}
		return &inv, nil
	}
	inv, err := find(bson.D{{Key: "collected_at", Value: bson.D{{Key: "$lte", Value: t}}}}, -1)
	if errors.Is(err, store.ErrNotFound) {
		return find(bson.D{}, 1)
	}
	return inv, err
}
