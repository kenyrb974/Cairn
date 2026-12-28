package mongostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/netguard"
	"github.com/kenyrb974/cairn/internal/store"
)

// netguard_nodes is made like "agents": "active" is the node until its guard
// is revoked. netguard_links holds one document per link, "key" being what it
// opens.
func (s *Store) ensureNetguardIndexes(ctx context.Context) error {
	for name, keys := range map[string][2]string{"netguard_nodes": {"id", "active"}, "netguard_links": {"id", "key"}} {
		var list []mongo.IndexModel
		for _, k := range keys {
			list = append(list, mongo.IndexModel{Keys: bson.D{{Key: k, Value: 1}}, Options: options.Index().SetUnique(true).SetSparse(true).SetName(k + "_unique")})
		}
		if _, err := s.db.Collection(name).Indexes().CreateMany(ctx, list); err != nil {
			return fmt.Errorf("mongo index %s: %w", name, err)
		}
	}
	return nil
}

func (s *Store) CreateNetNode(ctx context.Context, n store.NetNode) error {
	_, err := s.db.Collection("netguard_nodes").InsertOne(ctx, struct {
		store.NetNode `bson:",inline"`
		Active        string `bson:"active"`
	}{n, n.Node.String()})
	if mongo.IsDuplicateKeyError(err) {
		return store.ErrNetNodeExists
	}
	return err
}

func (s *Store) NetNodeByID(ctx context.Context, id string) (n store.NetNode, err error) {
	err = s.db.Collection("netguard_nodes").FindOne(ctx, bson.D{{Key: "id", Value: id}}).Decode(&n)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return n, store.ErrNotFound
	}
	return n, err
}

func (s *Store) NetNodes(ctx context.Context) (out []store.NetNode, err error) {
	cur, err := s.db.Collection("netguard_nodes").Find(ctx, bson.D{{Key: "active", Value: bson.D{{Key: "$exists", Value: true}}}},
		options.Find().SetSort(bson.D{{Key: "name", Value: 1}, {Key: "id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	return out, cur.All(ctx, &out)
}

func (s *Store) RevokeNetNode(ctx context.Context, id string, at time.Time) error {
	return s.changeNetNode(ctx, id, bson.D{{Key: "$set", Value: bson.D{{Key: "revoked_at", Value: at.UTC()}}},
		{Key: "$unset", Value: bson.D{{Key: "active", Value: ""}}}})
}

func (s *Store) SaveNetReport(ctx context.Context, id string, r netguard.Report, at time.Time) error {
	return s.changeNetNode(ctx, id, bson.D{{Key: "$set", Value: bson.D{{Key: "seen_at", Value: at.UTC()}, {Key: "report", Value: r}}}})
}

func (s *Store) changeNetNode(ctx context.Context, id string, update bson.D) error {
	res, err := s.db.Collection("netguard_nodes").UpdateOne(ctx,
		bson.D{{Key: "id", Value: id}, {Key: "active", Value: bson.D{{Key: "$exists", Value: true}}}}, update)
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) CreateNetLink(ctx context.Context, l store.NetLink) error {
	_, err := s.db.Collection("netguard_links").InsertOne(ctx, struct {
		store.NetLink `bson:",inline"`
		Key           string `bson:"key"`
	}{l, l.Key()})
	if mongo.IsDuplicateKeyError(err) {
		return store.ErrNetLinkExists
	}
	return err
}

func (s *Store) NetLinks(ctx context.Context) (out []store.NetLink, err error) {
	cur, err := s.db.Collection("netguard_links").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}, {Key: "id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	return out, cur.All(ctx, &out)
}

func (s *Store) DeleteNetLink(ctx context.Context, id string) error {
	res, err := s.db.Collection("netguard_links").DeleteOne(ctx, bson.D{{Key: "id", Value: id}})
	if err == nil && res.DeletedCount == 0 {
		return store.ErrNotFound
	}
	return err
}
