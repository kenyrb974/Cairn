package mongostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/status"
)

// periodTTL is how long availability periods are kept.
const periodTTL = 400 * 24 * time.Hour

// status_page holds one document; status_components and status_notices are
// never deleted from; status_periods and status_times expire after periodTTL.
func (s *Store) ensureStatusIndexes(ctx context.Context) error {
	unique := func(name string) *options.IndexOptionsBuilder { return options.Index().SetUnique(true).SetName(name) }
	for _, x := range []struct {
		coll string
		idx  []mongo.IndexModel
	}{
		{"status_components", []mongo.IndexModel{{Keys: bson.D{{Key: "id", Value: 1}}, Options: unique("id_unique")}}},
		{"status_notices", []mongo.IndexModel{{Keys: bson.D{{Key: "id", Value: 1}}, Options: unique("id_unique")}}},
		{"status_periods", []mongo.IndexModel{
			{Keys: bson.D{{Key: "component", Value: 1}, {Key: "from", Value: -1}}, Options: unique("period_unique")},
			{Keys: bson.D{{Key: "to", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(int32(periodTTL.Seconds()))},
		}},
		{"status_times", []mongo.IndexModel{
			{Keys: bson.D{{Key: "component", Value: 1}, {Key: "day", Value: 1}}, Options: unique("day_unique")},
			{Keys: bson.D{{Key: "day", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(int32(periodTTL.Seconds()))},
		}},
	} {
		if _, err := s.db.Collection(x.coll).Indexes().CreateMany(ctx, x.idx); err != nil {
			return fmt.Errorf("mongo index %s: %w", x.coll, err)
		}
	}
	return nil
}

func (s *Store) StatusPage(ctx context.Context) (status.Page, error) {
	var p status.Page
	err := s.db.Collection("status_page").FindOne(ctx, bson.D{{Key: "_id", Value: "page"}}).Decode(&p)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return status.Page{Title: status.DefaultTitle}, nil
	}
	return p, err
}

func (s *Store) SaveStatusPage(ctx context.Context, p status.Page) error {
	_, err := s.db.Collection("status_page").ReplaceOne(ctx, bson.D{{Key: "_id", Value: "page"}}, p, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) StatusComponents(ctx context.Context) ([]status.Component, error) {
	cur, err := s.db.Collection("status_components").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []status.Component
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) SaveStatusComponent(ctx context.Context, c status.Component) error {
	_, err := s.db.Collection("status_components").ReplaceOne(ctx, bson.D{{Key: "id", Value: c.ID}}, c, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) InsertNotice(ctx context.Context, n status.Notice) error {
	_, err := s.db.Collection("status_notices").InsertOne(ctx, n)
	return err
}

func (s *Store) Notices(ctx context.Context) ([]status.Notice, error) {
	cur, err := s.db.Collection("status_notices").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "starts_at", Value: -1}}))
	if err != nil {
		return nil, err
	}
	var out []status.Notice
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) ChangeNotice(ctx context.Context, id string, c status.NoticeChange) error {
	set := bson.D{}
	if c.Update.Stage != "" {
		set = append(set, bson.E{Key: "stage", Value: c.Update.Stage})
	}
	if c.EndsAt != nil {
		set = append(set, bson.E{Key: "ends_at", Value: *c.EndsAt})
	}
	if c.ClosedAt != nil {
		set = append(set, bson.E{Key: "closed_at", Value: *c.ClosedAt})
	}
	upd := bson.D{{Key: "$push", Value: bson.D{{Key: "updates", Value: c.Update}}}}
	if len(set) > 0 {
		upd = append(upd, bson.E{Key: "$set", Value: set})
	}
	res, err := s.db.Collection("status_notices").UpdateOne(ctx,
		bson.D{{Key: "id", Value: id}, {Key: "closed_at", Value: bson.D{{Key: "$exists", Value: false}}}}, upd)
	if err == nil && res.MatchedCount == 0 {
		return status.ErrClosed
	}
	return err
}

func (s *Store) LastPeriod(ctx context.Context, component string) (*status.Period, error) {
	var p status.Period
	err := s.db.Collection("status_periods").FindOne(ctx, bson.D{{Key: "component", Value: component}},
		options.FindOne().SetSort(bson.D{{Key: "from", Value: -1}})).Decode(&p)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) InsertPeriod(ctx context.Context, p status.Period) error {
	_, err := s.db.Collection("status_periods").InsertOne(ctx, p)
	if mongo.IsDuplicateKeyError(err) {
		return nil // another console recorded the same instant
	}
	return err
}

func (s *Store) ExtendPeriod(ctx context.Context, p status.Period, to time.Time) error {
	_, err := s.db.Collection("status_periods").UpdateOne(ctx,
		bson.D{{Key: "component", Value: p.Component}, {Key: "from", Value: p.From}},
		bson.D{{Key: "$max", Value: bson.D{{Key: "to", Value: to}}}})
	return err
}

func (s *Store) Periods(ctx context.Context, since time.Time) ([]status.Period, error) {
	cur, err := s.db.Collection("status_periods").Find(ctx, bson.D{{Key: "to", Value: bson.D{{Key: "$gt", Value: since}}}})
	if err != nil {
		return nil, err
	}
	var out []status.Period
	err = cur.All(ctx, &out)
	return out, err
}

// AddTimes keeps one document per component and day.
func (s *Store) AddTimes(ctx context.Context, took map[string]time.Duration, at time.Time) error {
	if len(took) == 0 {
		return nil
	}
	day, hour := status.HourOf(at)
	var writes []mongo.WriteModel
	for id, d := range took {
		writes = append(writes, mongo.NewUpdateOneModel().SetUpsert(true).
			SetFilter(bson.D{{Key: "component", Value: id}, {Key: "day", Value: day}}).
			SetUpdate(bson.D{{Key: "$inc", Value: bson.D{{Key: "h." + hour + ".n", Value: int64(1)}, {Key: "h." + hour + ".us", Value: d.Microseconds()}}}}))
	}
	_, err := s.db.Collection("status_times").BulkWrite(ctx, writes, options.BulkWrite().SetOrdered(false))
	return err
}

func (s *Store) Times(ctx context.Context, since time.Time) ([]status.Times, error) {
	cur, err := s.db.Collection("status_times").Find(ctx, bson.D{{Key: "day", Value: bson.D{{Key: "$gt", Value: since.Add(-24 * time.Hour)}}}})
	if err != nil {
		return nil, err
	}
	var out []status.Times
	err = cur.All(ctx, &out)
	return out, err
}
