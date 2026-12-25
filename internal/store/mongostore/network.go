package mongostore

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

// cloudflare_accounts holds sealed tokens (see package secret), host_links
// the hostnames attached to a service by hand. Every change is audited by
// the console.
func (s *Store) ensureNetworkIndexes(ctx context.Context) error {
	for coll, key := range map[string]string{"cloudflare_accounts": "name", "host_links": "host"} {
		_, err := s.db.Collection(coll).Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{Key: key, Value: 1}}, Options: options.Index().SetUnique(true).SetName(key + "_unique"),
		})
		if err != nil {
			return fmt.Errorf("mongo index %s: %w", coll, err)
		}
	}
	return nil
}

func (s *Store) CloudflareAccounts(ctx context.Context) ([]store.CloudflareAccount, error) {
	cur, err := s.db.Collection("cloudflare_accounts").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "name", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []store.CloudflareAccount
	return out, cur.All(ctx, &out)
}

func (s *Store) AddCloudflareAccount(ctx context.Context, a store.CloudflareAccount) error {
	_, err := s.db.Collection("cloudflare_accounts").InsertOne(ctx, a)
	if mongo.IsDuplicateKeyError(err) {
		return store.ErrAccountExists
	}
	return err
}

func (s *Store) DeleteCloudflareAccount(ctx context.Context, name string) error {
	res, err := s.db.Collection("cloudflare_accounts").DeleteOne(ctx, bson.D{{Key: "name", Value: name}})
	if err == nil && res.DeletedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) HostLinks(ctx context.Context) ([]store.HostLink, error) {
	cur, err := s.db.Collection("host_links").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "host", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []store.HostLink
	return out, cur.All(ctx, &out)
}

func (s *Store) SetHostLink(ctx context.Context, l store.HostLink) error {
	_, err := s.db.Collection("host_links").ReplaceOne(ctx, bson.D{{Key: "host", Value: l.Host}}, l, options.Replace().SetUpsert(true))
	if err != nil {
		return err
	}
	return s.PublishPortal(ctx)
}

func (s *Store) DeleteHostLink(ctx context.Context, host string) error {
	_, err := s.db.Collection("host_links").DeleteOne(ctx, bson.D{{Key: "host", Value: host}})
	if err != nil {
		return err
	}
	return s.PublishPortal(ctx)
}
