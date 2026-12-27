package mongostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/store"
)

// automation_rules holds the rules, automation_memory what each one has
// already noticed, automation_runs their history and automation_flows their
// steps, which both expire.
func (s *Store) ensureAutomationIndexes(ctx context.Context) error {
	_, err := s.db.Collection("automation_runs").Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "at", Value: -1}}, Options: options.Index().SetExpireAfterSeconds(int32(automate.HistoryAge.Seconds()))},
		{Keys: bson.D{{Key: "rule", Value: 1}, {Key: "at", Value: -1}}},
		{Keys: bson.D{{Key: "status", Value: 1}, {Key: "at", Value: -1}}},
	})
	if err != nil {
		return fmt.Errorf("mongo index automation_runs: %w", err)
	}
	_, err = s.db.Collection("automation_flows").Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "at", Value: -1}}, Options: options.Index().SetExpireAfterSeconds(int32(automate.HistoryAge.Seconds()))},
		{Keys: bson.D{{Key: "state", Value: 1}, {Key: "at", Value: -1}}},
		{Keys: bson.D{{Key: "rule", Value: 1}, {Key: "at", Value: -1}}},
	})
	if err != nil {
		return fmt.Errorf("mongo index automation_flows: %w", err)
	}
	return nil
}

func (s *Store) AutomationRules(ctx context.Context) ([]automate.Rule, error) {
	cur, err := s.db.Collection("automation_rules").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "name", Value: 1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []automate.Rule
	return out, cur.All(ctx, &out)
}

func (s *Store) SaveAutomationRule(ctx context.Context, r automate.Rule) error {
	coll := s.db.Collection("automation_rules")
	read := r.Version
	r.Version++
	if read == 0 {
		_, err := coll.InsertOne(ctx, r)
		if mongo.IsDuplicateKeyError(err) {
			return store.ErrSettingChanged
		}
		return err
	}
	res, err := coll.ReplaceOne(ctx, bson.D{{Key: "_id", Value: r.ID}, {Key: "version", Value: read}}, r)
	if err == nil && res.MatchedCount == 0 {
		return store.ErrSettingChanged
	}
	return err
}

func (s *Store) DeleteAutomationRule(ctx context.Context, id string) error {
	res, err := s.db.Collection("automation_rules").DeleteOne(ctx, bson.D{{Key: "_id", Value: id}})
	if err != nil {
		return err
	}
	if res.DeletedCount == 0 {
		return store.ErrNotFound
	}
	_, err = s.db.Collection("automation_memory").DeleteOne(ctx, bson.D{{Key: "_id", Value: id}})
	return err
}

func (s *Store) AutomationMemory(ctx context.Context) ([]automate.Memory, error) {
	cur, err := s.db.Collection("automation_memory").Find(ctx, bson.D{})
	if err != nil {
		return nil, err
	}
	var out []automate.Memory
	return out, cur.All(ctx, &out)
}

func (s *Store) SaveAutomationMemory(ctx context.Context, m automate.Memory) error {
	_, err := s.db.Collection("automation_memory").ReplaceOne(ctx, bson.D{{Key: "_id", Value: m.Rule}}, m, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) SaveAutomationRun(ctx context.Context, r automate.Run) error {
	_, err := s.db.Collection("automation_runs").ReplaceOne(ctx, bson.D{{Key: "_id", Value: r.ID}}, r, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) AutomationRuns(ctx context.Context, rule string, status automate.Status, limit int) ([]automate.Run, error) {
	f := bson.D{}
	if rule != "" {
		f = append(f, bson.E{Key: "rule", Value: rule})
	}
	if status != "" {
		f = append(f, bson.E{Key: "status", Value: status})
	}
	cur, err := s.db.Collection("automation_runs").Find(ctx, f, options.Find().SetSort(bson.D{{Key: "at", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []automate.Run
	return out, cur.All(ctx, &out)
}

func (s *Store) flows() *mongo.Collection { return s.db.Collection("automation_flows") }

func (s *Store) SaveAutomationFlow(ctx context.Context, f automate.Flow) error {
	read := f.Version
	f.Version++
	if read == 0 {
		_, err := s.flows().InsertOne(ctx, f)
		if mongo.IsDuplicateKeyError(err) {
			return store.ErrConflict
		}
		return err
	}
	res, err := s.flows().ReplaceOne(ctx, bson.D{{Key: "_id", Value: f.ID}, {Key: "version", Value: read}}, f)
	if err == nil && res.MatchedCount == 0 {
		return store.ErrConflict
	}
	return err
}

func (s *Store) AutomationFlows(ctx context.Context, rule, state string, since time.Time, limit int) ([]automate.Flow, error) {
	f := bson.D{}
	if rule != "" {
		f = append(f, bson.E{Key: "rule", Value: rule})
	}
	if state != "" {
		f = append(f, bson.E{Key: "state", Value: state})
	}
	if !since.IsZero() {
		f = append(f, bson.E{Key: "at", Value: bson.D{{Key: "$gte", Value: since}}})
	}
	cur, err := s.flows().Find(ctx, f, options.Find().SetSort(bson.D{{Key: "at", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []automate.Flow
	return out, cur.All(ctx, &out)
}

func (s *Store) AutomationFlow(ctx context.Context, id string) (automate.Flow, error) {
	var f automate.Flow
	err := s.flows().FindOne(ctx, byID(id)).Decode(&f)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return f, store.ErrNotFound
	}
	return f, err
}
