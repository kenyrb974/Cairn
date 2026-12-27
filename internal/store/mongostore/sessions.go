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

func (s *Store) consoleSessions() *mongo.Collection { return s.db.Collection("console_sessions") }

func (s *Store) ensureSessionIndexes(ctx context.Context) error {
	if _, err := s.consoleSessions().Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: by("user", 1)}, {Keys: by("issuer", 1)},
		{Keys: by("expires_at", 1), Options: options.Index().SetExpireAfterSeconds(0)},
	}); err != nil {
		return fmt.Errorf("mongo index console_sessions: %w", err)
	}
	return nil
}

func (s *Store) CreateConsoleSession(ctx context.Context, x store.ConsoleSession) error {
	_, err := s.consoleSessions().InsertOne(ctx, x)
	return err
}

func (s *Store) ConsoleSession(ctx context.Context, hash string) (store.ConsoleSession, error) {
	return one[store.ConsoleSession](ctx, s.consoleSessions(), by("_id", hash))
}

func (s *Store) ConsoleSessionSeen(ctx context.Context, hash string, seen, expires time.Time) error {
	res, err := s.consoleSessions().UpdateOne(ctx, by("_id", hash), by("$set", bson.D{{Key: "seen_at", Value: seen}, {Key: "expires_at", Value: expires}}))
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) ConsoleSessionsFrom(ctx context.Context, issuer string) ([]store.ConsoleSession, error) {
	return many[store.ConsoleSession](ctx, s.consoleSessions(), by("issuer", issuer))
}

func (s *Store) EndConsoleSession(ctx context.Context, hash string) error {
	_, err := s.consoleSessions().DeleteOne(ctx, by("_id", hash))
	return err
}

func (s *Store) EndConsoleSessionsOf(ctx context.Context, user string) error {
	_, err := s.consoleSessions().DeleteMany(ctx, by("user", user))
	return err
}
