package mongostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/agent"
	"github.com/kenyrb974/cairn/internal/store"
)

// agents holds one document per machine that sends its figures, with a hash
// of its token and its last report. "active" is the reference of the machine
// until the agent is revoked: its index refuses a second one.
func (s *Store) ensureAgentIndexes(ctx context.Context) error {
	_, err := s.db.Collection("agents").Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "id", Value: 1}}, Options: options.Index().SetUnique(true).SetName("id_unique")},
		{Keys: bson.D{{Key: "active", Value: 1}}, Options: options.Index().SetUnique(true).SetSparse(true).SetName("active_unique")},
	})
	if err != nil {
		return fmt.Errorf("mongo index agents: %w", err)
	}
	return nil
}

func (s *Store) CreateAgent(ctx context.Context, a store.Agent) error {
	_, err := s.db.Collection("agents").InsertOne(ctx, struct {
		store.Agent `bson:",inline"`
		Active      string `bson:"active"`
	}{a, a.Machine.String()})
	if mongo.IsDuplicateKeyError(err) {
		return store.ErrAgentExists
	}
	return err
}

func (s *Store) AgentByID(ctx context.Context, id string) (store.Agent, error) {
	var a store.Agent
	err := s.db.Collection("agents").FindOne(ctx, bson.D{{Key: "id", Value: id}}).Decode(&a)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return a, store.ErrNotFound
	}
	return a, err
}

func (s *Store) Agents(ctx context.Context) ([]store.Agent, error) {
	cur, err := s.db.Collection("agents").Find(ctx, bson.D{{Key: "active", Value: bson.D{{Key: "$exists", Value: true}}}},
		options.Find().SetSort(bson.D{{Key: "name", Value: 1}, {Key: "id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []store.Agent
	return out, cur.All(ctx, &out)
}

func (s *Store) RevokeAgent(ctx context.Context, id string, at time.Time) error {
	return s.changeAgent(ctx, id, bson.D{{Key: "$set", Value: bson.D{{Key: "revoked_at", Value: at.UTC()}}},
		{Key: "$unset", Value: bson.D{{Key: "active", Value: ""}}}})
}

func (s *Store) SaveReport(ctx context.Context, id string, r agent.Report, at time.Time) error {
	return s.changeAgent(ctx, id, bson.D{{Key: "$set", Value: bson.D{{Key: "seen_at", Value: at.UTC()}, {Key: "report", Value: r}}}})
}

func (s *Store) changeAgent(ctx context.Context, id string, update bson.D) error {
	res, err := s.db.Collection("agents").UpdateOne(ctx,
		bson.D{{Key: "id", Value: id}, {Key: "active", Value: bson.D{{Key: "$exists", Value: true}}}}, update)
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}
