package mongostore

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

// ai_usage holds one document per request sent to the AI provider. MongoDB
// deletes them by itself after store.AIUseAge.
func (s *Store) ensureAIUseIndexes(ctx context.Context) error {
	if _, err := s.aiUses().Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "at", Value: -1}}, Options: options.Index().SetExpireAfterSeconds(int32(store.AIUseAge.Seconds())),
	}); err != nil {
		return fmt.Errorf("mongo index ai_usage: %w", err)
	}
	return nil
}

func (s *Store) aiUses() *mongo.Collection { return s.db.Collection("ai_usage") }

func (s *Store) AddAIUse(ctx context.Context, u store.AIUse) error {
	_, err := s.aiUses().InsertOne(ctx, u)
	return err
}

func (s *Store) EndAIUse(ctx context.Context, id, state string, in, out int, guessed bool) error {
	res, err := s.aiUses().UpdateOne(ctx, byID(id), bson.D{{Key: "$set", Value: bson.D{
		{Key: "state", Value: state}, {Key: "in", Value: in}, {Key: "out", Value: out}, {Key: "guessed", Value: guessed}}}})
	if err == nil && res.MatchedCount == 0 {
		err = store.ErrNotFound
	}
	return err
}

func (s *Store) AIUses(ctx context.Context, limit int) ([]store.AIUse, error) {
	cur, err := s.aiUses().Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "at", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []store.AIUse
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) AITotals(ctx context.Context, from, to time.Time) ([]store.AITotal, error) {
	sum := func(field string) bson.D { return bson.D{{Key: "$sum", Value: "$" + field}} }
	keys := bson.D{{Key: "account", Value: "$account"}, {Key: "provider", Value: "$provider"}, {Key: "model", Value: "$model"}}
	cur, err := s.aiUses().Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{{Key: "at", Value: bson.D{{Key: "$gte", Value: from}, {Key: "$lt", Value: to}}}}}},
		{{Key: "$group", Value: bson.D{{Key: "_id", Value: keys},
			{Key: "requests", Value: bson.D{{Key: "$sum", Value: 1}}}, {Key: "in", Value: sum("in")}, {Key: "out", Value: sum("out")},
			{Key: "guessed", Value: bson.D{{Key: "$sum", Value: bson.D{{Key: "$cond", Value: bson.A{"$guessed", 1, 0}}}}}}}}},
		{{Key: "$sort", Value: bson.D{{Key: "_id", Value: 1}}}},
	})
	if err != nil {
		return nil, err
	}
	var docs []struct {
		ID            store.AITotal `bson:"_id"`
		store.AITotal `bson:",inline"`
	}
	if err := cur.All(ctx, &docs); err != nil {
		return nil, err
	}
	out := make([]store.AITotal, len(docs))
	for i, d := range docs {
		out[i] = d.AITotal
		out[i].Account, out[i].Provider, out[i].Model = d.ID.Account, d.ID.Provider, d.ID.Model
	}
	return out, nil
}
