package mongostore

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/finance"
)

// bills: closing is the only update. bill_skips: one per deadline, removed
// when the deadline is reopened. receivables: one document per source.
func (s *Store) ensureBillIndexes(ctx context.Context) error {
	for coll, key := range map[string]string{"bills": "id", "bill_skips": "key", "receivables": "source"} {
		_, err := s.db.Collection(coll).Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{Key: key, Value: 1}}, Options: options.Index().SetUnique(true).SetName(key + "_unique")})
		if err != nil {
			return fmt.Errorf("mongo index %s: %w", coll, err)
		}
	}
	return nil
}

func findAll[T any](ctx context.Context, c *mongo.Collection, sort string) ([]T, error) {
	cur, err := c.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: sort, Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []T
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) InsertBill(ctx context.Context, b finance.Bill) error {
	_, err := s.db.Collection("bills").InsertOne(ctx, b)
	return err
}

func (s *Store) Bills(ctx context.Context) ([]finance.Bill, error) {
	return findAll[finance.Bill](ctx, s.db.Collection("bills"), "created_at")
}

func (s *Store) CloseBill(ctx context.Context, id string, on finance.Date) error {
	res, err := s.db.Collection("bills").UpdateOne(ctx,
		bson.D{{Key: "id", Value: id}, {Key: "closed_on", Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "closed_on", Value: on}}}})
	if err == nil && res.MatchedCount == 0 {
		return finance.ErrBillNotFound
	}
	return err
}

func (s *Store) SaveSkip(ctx context.Context, k finance.Skip) error {
	_, err := s.db.Collection("bill_skips").ReplaceOne(ctx, bson.D{{Key: "key", Value: k.Key}}, k, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) DeleteSkip(ctx context.Context, key string) error {
	_, err := s.db.Collection("bill_skips").DeleteOne(ctx, bson.D{{Key: "key", Value: key}})
	return err
}

func (s *Store) Skips(ctx context.Context) ([]finance.Skip, error) {
	return findAll[finance.Skip](ctx, s.db.Collection("bill_skips"), "at")
}

func (s *Store) SaveReceivables(ctx context.Context, r finance.Receivables) error {
	_, err := s.db.Collection("receivables").ReplaceOne(ctx, bson.D{{Key: "source", Value: r.Source}}, r, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) DeleteReceivables(ctx context.Context, source string) error {
	_, err := s.db.Collection("receivables").DeleteOne(ctx, bson.D{{Key: "source", Value: source}})
	return err
}

func (s *Store) Receivables(ctx context.Context) ([]finance.Receivables, error) {
	return findAll[finance.Receivables](ctx, s.db.Collection("receivables"), "source")
}
