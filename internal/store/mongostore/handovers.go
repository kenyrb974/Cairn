package mongostore

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/tenant"
)

func (s *Store) handovers() *mongo.Collection { return s.db.Collection("portal_handovers") }

func (s *Store) CreateHandover(ctx context.Context, h tenant.Handover) error {
	_, err := s.handovers().InsertOne(ctx, h)
	return err
}

func (s *Store) Handover(ctx context.Context, id string) (tenant.Handover, error) {
	return one[tenant.Handover](ctx, s.handovers(), by("id", id))
}

func (s *Store) HandoverByHash(ctx context.Context, hash string) (tenant.Handover, error) {
	return one[tenant.Handover](ctx, s.handovers(), by("hash", hash))
}

func (s *Store) HandoversOfCustomer(ctx context.Context, customer string) ([]tenant.Handover, error) {
	return many[tenant.Handover](ctx, s.handovers(), by("$or", bson.A{by("from", customer), by("to", customer)}))
}

func (s *Store) Handovers(ctx context.Context, limit int) ([]tenant.Handover, error) {
	cur, err := s.handovers().Find(ctx, bson.D{}, options.Find().SetSort(by("created_at", -1)).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []tenant.Handover
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) MoveHandover(ctx context.Context, h tenant.Handover, from string) (bool, error) {
	res, err := s.handovers().ReplaceOne(ctx, bson.D{{Key: "id", Value: h.ID}, {Key: "state", Value: from}}, h)
	return err == nil && res.MatchedCount == 1, err
}
