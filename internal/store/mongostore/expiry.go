package mongostore

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

// expiries holds the domain names and certificates that are watched.
func (s *Store) ensureExpiryIndexes(ctx context.Context) error {
	_, err := s.db.Collection("expiries").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "key", Value: 1}}, Options: options.Index().SetUnique(true).SetName("key_unique"),
	})
	if err != nil {
		return fmt.Errorf("mongo index expiries: %w", err)
	}
	return nil
}

func (s *Store) Expiries(ctx context.Context) ([]store.Expiry, error) {
	cur, err := s.db.Collection("expiries").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "key", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []store.Expiry
	return out, cur.All(ctx, &out)
}

// SaveExpiries writes each one, then drops the others: cut in the middle,
// it leaves too many of them, never too few.
func (s *Store) SaveExpiries(ctx context.Context, list []store.Expiry) error {
	coll := s.db.Collection("expiries")
	keys := make([]string, len(list))
	var writes []mongo.WriteModel
	for i, e := range list {
		keys[i] = e.Key
		writes = append(writes, mongo.NewReplaceOneModel().SetFilter(bson.D{{Key: "key", Value: e.Key}}).SetReplacement(e).SetUpsert(true))
	}
	if len(writes) > 0 {
		if _, err := coll.BulkWrite(ctx, writes); err != nil {
			return err
		}
	}
	_, err := coll.DeleteMany(ctx, bson.D{{Key: "key", Value: bson.D{{Key: "$nin", Value: keys}}}})
	return err
}
