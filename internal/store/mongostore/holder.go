package mongostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// The background work (tasks, extensions, automations, measures) belongs to
// one Cairn per database: the holder, a document of meta. Another one, for
// the time of an action, belongs to whoever touches the connected systems.
const (
	dutyPlace   = "holder"
	actionPlace = "action"
	thingPlace  = "use:"
)

// HoldFor is how long a holder that gives no sign keeps its place.
const HoldFor = 4 * BeatEvery

type holderDoc struct {
	Who  string `bson:"who"`
	Host string `bson:"host"`
}

// Hold takes the place, or keeps it, for HoldFor. When another Cairn has it,
// ok is false and host names its machine. Dates are those of the server:
// the clocks of two machines may differ.
func (s *Store) Hold(ctx context.Context, who, host string) (ok bool, holder string, err error) {
	return s.hold(ctx, dutyPlace, who, host)
}

// HoldAction is Hold for the time of an action: see package turn.
func (s *Store) HoldAction(ctx context.Context, who, host string) (ok bool, holder string, err error) {
	return s.hold(ctx, actionPlace, who, host)
}

// HoldPlace is Hold for one thing, such as a server: see turn.Keys.
func (s *Store) HoldPlace(ctx context.Context, name, who, host string) (ok bool, holder string, err error) {
	return s.hold(ctx, thingPlace+name, who, host)
}

func (s *Store) ReleasePlace(ctx context.Context, name, who string) error {
	return s.release(ctx, thingPlace+name, who)
}

func (s *Store) hold(ctx context.Context, place, who, host string) (ok bool, holder string, err error) {
	meta := s.db.Collection("meta")
	id := bson.E{Key: "_id", Value: place}
	// An upsert cannot compare with the date of the server: the document
	// first exists, free, then is taken in one atomic write.
	_, err = meta.UpdateOne(ctx, bson.D{id}, bson.D{{Key: "$setOnInsert", Value: bson.D{{Key: "at", Value: time.Unix(0, 0)}}}},
		options.UpdateOne().SetUpsert(true))
	if err != nil && !mongo.IsDuplicateKeyError(err) { // created by another one meanwhile
		return false, "", fmt.Errorf("mongo meta: %w", err)
	}
	limit := bson.D{{Key: "$subtract", Value: bson.A{"$$NOW", HoldFor.Milliseconds()}}}
	res, err := meta.UpdateOne(ctx, bson.D{id, {Key: "$or", Value: bson.A{
		bson.D{{Key: "who", Value: who}},
		bson.D{{Key: "$expr", Value: bson.D{{Key: "$lt", Value: bson.A{"$at", limit}}}}},
	}}}, mongo.Pipeline{{{Key: "$set", Value: bson.D{{Key: "at", Value: "$$NOW"},
		{Key: "who", Value: bson.D{{Key: "$literal", Value: who}}}, {Key: "host", Value: bson.D{{Key: "$literal", Value: host}}}}}}})
	if err != nil {
		return false, "", fmt.Errorf("mongo meta: %w", err)
	}
	if res.MatchedCount == 1 {
		return true, host, nil
	}
	var d holderDoc
	err = meta.FindOne(ctx, bson.D{id}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) { // freed in between
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("mongo meta: %w", err)
	}
	return false, d.Host, nil
}

// Release frees the place at once, if who still has it.
func (s *Store) Release(ctx context.Context, who string) error {
	return s.release(ctx, dutyPlace, who)
}

func (s *Store) ReleaseAction(ctx context.Context, who string) error {
	return s.release(ctx, actionPlace, who)
}

func (s *Store) release(ctx context.Context, place, who string) error {
	_, err := s.db.Collection("meta").DeleteOne(ctx, bson.D{{Key: "_id", Value: place}, {Key: "who", Value: who}})
	return err
}
