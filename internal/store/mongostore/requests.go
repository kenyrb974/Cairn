package mongostore

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/tenant"
)

func (s *Store) requests() *mongo.Collection { return s.db.Collection("portal_requests") }

func (s *Store) CreateClientRequest(ctx context.Context, r tenant.Request) error {
	_, err := s.requests().InsertOne(ctx, r)
	return err
}

func (s *Store) ClientRequest(ctx context.Context, id string) (tenant.Request, error) {
	return one[tenant.Request](ctx, s.requests(), by("id", id))
}

func (s *Store) RequestsOfCustomer(ctx context.Context, customer string) ([]tenant.Request, error) {
	return many[tenant.Request](ctx, s.requests(), by("customer", customer))
}

func (s *Store) ClientRequests(ctx context.Context, limit int) ([]tenant.Request, error) {
	cur, err := s.requests().Find(ctx, bson.D{}, options.Find().SetSort(by("created_at", -1)).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []tenant.Request
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) CloseClientRequest(ctx context.Context, r tenant.Request, from string) (bool, error) {
	res, err := s.requests().ReplaceOne(ctx, bson.D{{Key: "id", Value: r.ID}, {Key: "state", Value: from}}, r)
	return err == nil && res.MatchedCount == 1, err
}

// expireRequests erases the access of those nobody answered.
func (s *Store) expireRequests(ctx context.Context, now time.Time) error {
	_, err := s.requests().UpdateMany(ctx,
		bson.D{{Key: "state", Value: tenant.RequestWaiting}, {Key: "created_at", Value: by("$lte", now.Add(-tenant.RequestTTL))}},
		bson.D{{Key: "$set", Value: by("state", tenant.RequestExpired)}, {Key: "$unset", Value: by("access", "")}})
	if err != nil {
		return fmt.Errorf("requests of customers: %w", err)
	}
	return nil
}
