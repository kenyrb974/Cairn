package mongostore

import (
	"context"
	"errors"
	"slices"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

func (s *Store) events() *mongo.Collection { return s.db.Collection("extension_events") }

func eventsIn(ext, state string) bson.D {
	return bson.D{{Key: "extension", Value: ext}, {Key: "state", Value: state}}
}

func inState(key, state string) bson.D { return append(byID(key), bson.E{Key: "state", Value: state}) }

func (s *Store) QueueEvents(ctx context.Context, list []store.ExtensionEvent) error {
	if len(list) == 0 {
		return nil
	}
	_, err := s.events().InsertMany(ctx, list, options.InsertMany().SetOrdered(false))
	if onlyDuplicates(err) { // some that were already known
		return nil
	}
	return err
}

// onlyDuplicates: everything was written but what is already in place.
func onlyDuplicates(err error) bool {
	var bulk mongo.BulkWriteException
	if !errors.As(err, &bulk) || bulk.WriteConcernError != nil {
		return false
	}
	return !slices.ContainsFunc(bulk.WriteErrors, func(e mongo.BulkWriteError) bool { return !mongo.IsDuplicateKeyError(e) })
}

func (s *Store) TrimEvents(ctx context.Context, ext, state string, keep int) (int, error) {
	// The newest one too many: it goes with all those before it.
	var last store.ExtensionEvent
	err := s.events().FindOne(ctx, eventsIn(ext, state), options.FindOne().
		SetSort(bson.D{{Key: "seq", Value: -1}}).SetSkip(int64(keep)).SetProjection(bson.D{{Key: "seq", Value: 1}})).Decode(&last)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	res, err := s.events().DeleteMany(ctx, append(eventsIn(ext, state), bson.E{Key: "seq", Value: bson.D{{Key: "$lte", Value: last.Seq}}}))
	if err != nil {
		return 0, err
	}
	return int(res.DeletedCount), nil
}

func (s *Store) NextEvent(ctx context.Context, ext string) (e store.ExtensionEvent, err error) {
	err = s.events().FindOne(ctx, eventsIn(ext, store.EventWaiting), options.FindOne().SetSort(bson.D{{Key: "seq", Value: 1}})).Decode(&e)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = store.ErrNotFound
	}
	return e, err
}

func (s *Store) TryEvent(ctx context.Context, key string) error {
	_, err := s.events().UpdateOne(ctx, byID(key), bson.D{{Key: "$inc", Value: bson.D{{Key: "tries", Value: 1}}}})
	return err
}

func (s *Store) EndEvent(ctx context.Context, key, state, reason string, at time.Time) error {
	up := bson.D{{Key: "$set", Value: bson.D{{Key: "state", Value: state}, {Key: "error", Value: reason}, {Key: "ended_at", Value: at},
		{Key: "expire_at", Value: store.EventExpiry(state, at)}}}}
	if state == store.EventDone {
		up = append(up, bson.E{Key: "$unset", Value: bson.D{{Key: "body", Value: ""}}})
	}
	_, err := s.events().UpdateOne(ctx, inState(key, store.EventWaiting), up)
	return err
}

func (s *Store) ExtensionEvents(ctx context.Context, ext, state string, limit int) ([]store.ExtensionEvent, error) {
	cur, err := s.events().Find(ctx, eventsIn(ext, state), options.Find().SetSort(bson.D{{Key: "seq", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []store.ExtensionEvent
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) CountEvents(ctx context.Context, ext, state string) (int, error) {
	n, err := s.events().CountDocuments(ctx, eventsIn(ext, state))
	return int(n), err
}

func (s *Store) RetryEvent(ctx context.Context, key string, seq int64, at time.Time) error {
	res, err := s.events().UpdateOne(ctx, inState(key, store.EventFailed), bson.D{
		{Key: "$set", Value: bson.D{{Key: "state", Value: store.EventWaiting}, {Key: "seq", Value: seq}, {Key: "tries", Value: 0},
			{Key: "expire_at", Value: store.EventExpiry(store.EventWaiting, at)}}},
		{Key: "$unset", Value: bson.D{{Key: "error", Value: ""}, {Key: "ended_at", Value: ""}}}})
	if err == nil && res.MatchedCount == 0 {
		err = store.ErrNotFound
	}
	return err
}

func (s *Store) DropEvent(ctx context.Context, key string) error {
	res, err := s.events().DeleteOne(ctx, inState(key, store.EventFailed))
	if err == nil && res.DeletedCount == 0 {
		err = store.ErrNotFound
	}
	return err
}

const cursorMark = "event_cursor"

func (s *Store) EventCursor(ctx context.Context) (time.Time, error) {
	at, ok, err := s.mark(ctx, cursorMark)
	if err == nil && !ok {
		err = store.ErrNotFound
	}
	return at, err
}

func (s *Store) SetEventCursor(ctx context.Context, at time.Time) error {
	_, err := s.db.Collection("meta").ReplaceOne(ctx, byID(cursorMark), markDoc{ID: cursorMark, At: at.UTC()}, options.Replace().SetUpsert(true))
	return err
}
