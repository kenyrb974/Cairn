package mongostore

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/capacity"
)

// room_marks holds one small document per week and panel node, kept forever.
func (s *Store) ensureRoomIndexes(ctx context.Context) error {
	_, err := s.db.Collection("room_marks").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "week", Value: 1}, {Key: "node", Value: 1}}, Options: options.Index().SetUnique(true),
	})
	if err != nil {
		return fmt.Errorf("mongo index room_marks: %w", err)
	}
	return nil
}

func (s *Store) RoomMarks(ctx context.Context, since string) ([]capacity.Mark, error) {
	cur, err := s.db.Collection("room_marks").Find(ctx, bson.D{{Key: "week", Value: bson.D{{Key: "$gte", Value: since}}}},
		options.Find().SetSort(bson.D{{Key: "week", Value: 1}, {Key: "node", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []capacity.Mark
	return out, cur.All(ctx, &out)
}

func (s *Store) SaveRoomMark(ctx context.Context, m capacity.Mark) error {
	_, err := s.db.Collection("room_marks").ReplaceOne(ctx,
		bson.D{{Key: "week", Value: m.Week}, {Key: "node", Value: m.Node}}, m, options.Replace().SetUpsert(true))
	return err
}
