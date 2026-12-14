package mongostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

// api_tokens holds SHA-256 hashes of API token secrets, never the secrets.
// Tokens are revoked (revoked_at set), never deleted.
func (s *Store) ensureTokenIndexes(ctx context.Context) error {
	_, err := s.db.Collection("api_tokens").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "id", Value: 1}}, Options: options.Index().SetUnique(true).SetName("id_unique"),
	})
	if err != nil {
		return fmt.Errorf("mongo index api_tokens: %w", err)
	}
	return nil
}

func (s *Store) CreateToken(ctx context.Context, t store.APIToken) error {
	_, err := s.db.Collection("api_tokens").InsertOne(ctx, t)
	if mongo.IsDuplicateKeyError(err) {
		return errors.New("token id already used")
	}
	return err
}

func (s *Store) TokenByID(ctx context.Context, id string) (store.APIToken, error) {
	var t store.APIToken
	err := s.db.Collection("api_tokens").FindOne(ctx, bson.D{{Key: "id", Value: id}}).Decode(&t)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return t, store.ErrNotFound
	}
	return t, err
}

func (s *Store) ListTokens(ctx context.Context) ([]store.APIToken, error) {
	cur, err := s.db.Collection("api_tokens").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []store.APIToken
	return out, cur.All(ctx, &out)
}

func (s *Store) RevokeToken(ctx context.Context, id string, at time.Time) error {
	res, err := s.db.Collection("api_tokens").UpdateOne(ctx,
		bson.D{{Key: "id", Value: id}, {Key: "revoked_at", Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "revoked_at", Value: at.UTC()}}}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		if _, err := s.TokenByID(ctx, id); err != nil {
			return err // not found
		}
	}
	return nil
}
