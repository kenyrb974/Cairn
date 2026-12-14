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

// users holds console accounts with PBKDF2 password hashes. Accounts are
// disabled, never deleted.
func (s *Store) ensureUserIndexes(ctx context.Context) error {
	_, err := s.db.Collection("users").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "name", Value: 1}}, Options: options.Index().SetUnique(true).SetName("name_unique"),
	})
	if err != nil {
		return fmt.Errorf("mongo index users: %w", err)
	}
	return nil
}

func (s *Store) CreateUser(ctx context.Context, u store.User) error {
	_, err := s.db.Collection("users").InsertOne(ctx, u)
	if mongo.IsDuplicateKeyError(err) {
		return store.ErrUserExists
	}
	return err
}

func (s *Store) UserByName(ctx context.Context, name string) (store.User, error) {
	var u store.User
	err := s.db.Collection("users").FindOne(ctx, bson.D{{Key: "name", Value: name}}).Decode(&u)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return u, store.ErrNotFound
	}
	return u, err
}

func (s *Store) ListUsers(ctx context.Context) ([]store.User, error) {
	cur, err := s.db.Collection("users").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "name", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []store.User
	return out, cur.All(ctx, &out)
}

func (s *Store) SetPassword(ctx context.Context, name, hash string) error {
	res, err := s.db.Collection("users").UpdateOne(ctx, bson.D{{Key: "name", Value: name}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "password_hash", Value: hash}}}})
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) DisableUser(ctx context.Context, name string, at time.Time) error {
	res, err := s.db.Collection("users").UpdateOne(ctx,
		bson.D{{Key: "name", Value: name}, {Key: "disabled_at", Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "disabled_at", Value: at.UTC()}}}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		_, err := s.UserByName(ctx, name)
		return err
	}
	return nil
}
