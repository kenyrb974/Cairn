package mongostore

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/growth"
)

// growth_marks holds one document per month and billing source, kept
// forever: that is what outlives the inventories.
func (s *Store) ensureGrowthIndexes(ctx context.Context) error {
	_, err := s.db.Collection("growth_marks").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "month", Value: 1}, {Key: "source", Value: 1}}, Options: options.Index().SetUnique(true),
	})
	if err != nil {
		return fmt.Errorf("mongo index growth_marks: %w", err)
	}
	return nil
}

func (s *Store) GrowthMarks(ctx context.Context) ([]growth.Mark, error) {
	cur, err := s.db.Collection("growth_marks").Find(ctx, bson.D{},
		options.Find().SetSort(bson.D{{Key: "month", Value: 1}, {Key: "source", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []growth.Mark
	return out, cur.All(ctx, &out)
}

func (s *Store) SaveGrowthMark(ctx context.Context, m growth.Mark) error {
	_, err := s.db.Collection("growth_marks").ReplaceOne(ctx,
		bson.D{{Key: "month", Value: m.Month}, {Key: "source", Value: m.Source}}, m, options.Replace().SetUpsert(true))
	return err
}
