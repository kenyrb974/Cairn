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

// jobs holds the queue of the long works and their history. A job that
// ended has "ended_at": MongoDB deletes it by itself after store.JobAge,
// and never one that waits.
func (s *Store) ensureJobIndexes(ctx context.Context) error {
	if _, err := s.jobs().Indexes().CreateMany(ctx, []mongo.IndexModel{
		index("state", "queued_at"),
		{Keys: bson.D{{Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "ended_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(int32(store.JobAge.Seconds()))},
	}); err != nil {
		return fmt.Errorf("mongo index jobs: %w", err)
	}
	return nil
}

func (s *Store) jobs() *mongo.Collection { return s.db.Collection("jobs") }

func (s *Store) AddJob(ctx context.Context, j store.Job) error {
	_, err := s.jobs().InsertOne(ctx, j)
	return err
}

func (s *Store) JobByID(ctx context.Context, id string) (store.Job, error) {
	var j store.Job
	err := s.jobs().FindOne(ctx, byID(id)).Decode(&j)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = store.ErrNotFound
	}
	return j, err
}

func (s *Store) findJobs(ctx context.Context, filter bson.D, o *options.FindOptionsBuilder) ([]store.Job, error) {
	cur, err := s.jobs().Find(ctx, filter, o)
	if err != nil {
		return nil, err
	}
	var out []store.Job
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) Jobs(ctx context.Context, limit int) ([]store.Job, error) {
	return s.findJobs(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}).SetLimit(int64(limit)))
}

func (s *Store) OpenJobs(ctx context.Context) ([]store.Job, error) {
	return s.findJobs(ctx, bson.D{{Key: "state", Value: bson.D{{Key: "$in", Value: bson.A{store.JobQueued, store.JobRunning}}}}},
		options.Find().SetSort(bson.D{{Key: "queued_at", Value: 1}}))
}

// changeJob updates a job in one of these states, and returns it.
func (s *Store) changeJob(ctx context.Context, id string, states bson.A, update bson.D, also ...bson.E) (store.Job, error) {
	var j store.Job
	filter := append(byID(id), bson.E{Key: "state", Value: bson.D{{Key: "$in", Value: states}}})
	err := s.jobs().FindOneAndUpdate(ctx, append(filter, also...), update, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&j)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = store.ErrConflict
	}
	return j, err
}

func (s *Store) StartJob(ctx context.Context, id string, at time.Time) (store.Job, error) {
	return s.changeJob(ctx, id, bson.A{store.JobQueued}, bson.D{{Key: "$set", Value: bson.D{{Key: "state", Value: store.JobRunning}, {Key: "started_at", Value: at}}}})
}

func (s *Store) SaveJob(ctx context.Context, j store.Job) (string, error) {
	set := bson.D{{Key: "steps", Value: j.Steps}, {Key: "state", Value: j.State}, {Key: "cuts", Value: j.Cuts}, {Key: "error", Value: j.Error}}
	if j.EndedAt != nil {
		set = append(set, bson.E{Key: "ended_at", Value: *j.EndedAt})
	}
	var mine []bson.E
	if j.StartedAt != nil { // started again since: it is someone else's now
		mine = append(mine, bson.E{Key: "started_at", Value: *j.StartedAt})
	}
	got, err := s.changeJob(ctx, j.ID, bson.A{store.JobRunning}, bson.D{{Key: "$set", Value: set}}, mine...)
	return got.CancelBy, err
}

func (s *Store) CancelJob(ctx context.Context, id, by string, at time.Time) error {
	_, err := s.changeJob(ctx, id, bson.A{store.JobQueued}, bson.D{{Key: "$set", Value: bson.D{
		{Key: "state", Value: store.JobCanceled}, {Key: "cancel_by", Value: by}, {Key: "ended_at", Value: at}}}})
	if errors.Is(err, store.ErrConflict) { // not waiting any more
		_, err = s.changeJob(ctx, id, bson.A{store.JobRunning}, bson.D{{Key: "$set", Value: bson.D{{Key: "cancel_by", Value: by}}}},
			bson.E{Key: "cancel_by", Value: bson.D{{Key: "$exists", Value: false}}})
	}
	return err
}

func (s *Store) ResumeJob(ctx context.Context, id, by string, at time.Time) error {
	_, err := s.changeJob(ctx, id, bson.A{store.JobFailed, store.JobCanceled, store.JobInterrupted}, bson.D{
		{Key: "$set", Value: bson.D{{Key: "state", Value: store.JobQueued}, {Key: "by", Value: by}, {Key: "queued_at", Value: at}}},
		{Key: "$unset", Value: bson.D{{Key: "cancel_by", Value: ""}, {Key: "ended_at", Value: ""}, {Key: "error", Value: ""}, {Key: "cuts", Value: ""}}}})
	return err
}
