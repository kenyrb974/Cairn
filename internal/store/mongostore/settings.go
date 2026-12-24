package mongostore

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

// settings holds what administrators set in the console, secrets sealed
// (see package secret); task_runs and task_reports the last run and the
// last report of each scheduled task.
func (s *Store) ensureSettingsIndexes(ctx context.Context) error {
	for coll, key := range map[string]string{"settings": "key", "task_runs": "task", "task_reports": "task"} {
		_, err := s.db.Collection(coll).Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{Key: key, Value: 1}}, Options: options.Index().SetUnique(true).SetName(key + "_unique"),
		})
		if err != nil {
			return fmt.Errorf("mongo index %s: %w", coll, err)
		}
	}
	return nil
}

func (s *Store) Settings(ctx context.Context) ([]store.Setting, error) {
	cur, err := s.db.Collection("settings").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "key", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []store.Setting
	return out, cur.All(ctx, &out)
}

func (s *Store) SaveSetting(ctx context.Context, v store.Setting) error {
	coll := s.db.Collection("settings")
	read := v.Version
	v.Version++
	if read == 0 {
		_, err := coll.InsertOne(ctx, v)
		if mongo.IsDuplicateKeyError(err) {
			return store.ErrSettingChanged
		}
		return err
	}
	res, err := coll.ReplaceOne(ctx, bson.D{{Key: "key", Value: v.Key}, {Key: "version", Value: read}}, v)
	if err == nil && res.MatchedCount == 0 {
		return store.ErrSettingChanged
	}
	return err
}

func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	res, err := s.db.Collection("settings").DeleteOne(ctx, bson.D{{Key: "key", Value: key}})
	if err == nil && res.DeletedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) TaskRuns(ctx context.Context) ([]store.TaskRun, error) {
	cur, err := s.db.Collection("task_runs").Find(ctx, bson.D{})
	if err != nil {
		return nil, err
	}
	var out []store.TaskRun
	return out, cur.All(ctx, &out)
}

func (s *Store) SaveTaskRun(ctx context.Context, r store.TaskRun) error {
	_, err := s.db.Collection("task_runs").ReplaceOne(ctx, bson.D{{Key: "task", Value: r.Task}}, r, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) TaskReport(ctx context.Context, task string) (store.TaskReport, error) {
	var r store.TaskReport
	err := s.db.Collection("task_reports").FindOne(ctx, bson.D{{Key: "task", Value: task}}).Decode(&r)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = store.ErrNotFound
	}
	return r, err
}

func (s *Store) SaveTaskReport(ctx context.Context, r store.TaskReport) error {
	_, err := s.db.Collection("task_reports").ReplaceOne(ctx, bson.D{{Key: "task", Value: r.Task}}, r, options.Replace().SetUpsert(true))
	return err
}
