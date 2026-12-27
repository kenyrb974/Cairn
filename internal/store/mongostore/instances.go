package mongostore

import (
	"context"
	"slices"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

// instancePlace is a document of meta for each running Cairn. Dates are
// those of the server, as in hold.
const instancePlace = "instance:"

// SignInstance tells that x runs. Call it every BeatEvery.
func (s *Store) SignInstance(ctx context.Context, x store.Instance) error {
	meta := s.db.Collection("meta")
	lit := func(v any) bson.D { return by("$literal", v) } // a name that starts with $ is a name
	if _, err := meta.UpdateOne(ctx, by("_id", instancePlace+x.ID), mongo.Pipeline{by("$set", bson.D{
		{Key: "at", Value: "$$NOW"}, {Key: "id", Value: lit(x.ID)}, {Key: "host", Value: lit(x.Host)},
		{Key: "version", Value: lit(x.Version)}, {Key: "started_at", Value: lit(x.Started.UTC())},
	})}, options.UpdateOne().SetUpsert(true)); err != nil {
		return err
	}
	// Those that were killed.
	_, err := meta.DeleteMany(ctx, bson.D{instances, {Key: "$expr", Value: by("$lt", bson.A{"$at", ago(20 * HoldFor.Milliseconds())})}})
	return err
}

var instances = bson.E{Key: "_id", Value: by("$regex", "^"+instancePlace)}

func ago(ms int64) bson.D { return by("$subtract", bson.A{"$$NOW", ms}) }

func (s *Store) LeaveInstance(ctx context.Context, id string) error {
	_, err := s.db.Collection("meta").DeleteOne(ctx, by("_id", instancePlace+id))
	return err
}

func (s *Store) Instances(ctx context.Context) ([]store.Instance, error) {
	fresh := bson.E{Key: "$expr", Value: by("$gte", bson.A{"$at", ago(HoldFor.Milliseconds())})}
	list, err := many[store.Instance](ctx, s.db.Collection("meta"), bson.D{instances, fresh})
	if err != nil {
		return nil, err
	}
	holders, err := many[holderDoc](ctx, s.db.Collection("meta"), bson.D{{Key: "_id", Value: dutyPlace}, fresh})
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].Active = len(holders) == 1 && holders[0].Who == list[i].ID
	}
	slices.SortFunc(list, func(a, b store.Instance) int {
		if a.Active != b.Active {
			if a.Active {
				return -1
			}
			return 1
		}
		return a.Started.Compare(b.Started)
	})
	return list, nil
}
