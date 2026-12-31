package mongostore

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/metrics"
)

// The measures of machines: metrics_now holds the last one of each,
// metrics_recent one document per machine and day with every measure, and
// metrics_hours one per machine and month with the sums and peaks of each
// hour. MongoDB deletes them by itself at the date in "expire". Ordinary
// collections rather than time series ones, which cannot be renamed: a
// restore puts collections in place that way.
func (s *Store) ensureMetricsIndexes(ctx context.Context) error {
	expire := mongo.IndexModel{Keys: bson.D{{Key: "expire", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)}
	unique := func(keys ...string) mongo.IndexModel {
		m := index(keys...)
		m.Options = options.Index().SetUnique(true)
		return m
	}
	for coll, key := range map[string]mongo.IndexModel{
		"metrics_now": unique("key"), "metrics_recent": unique("key", "day"), "metrics_hours": unique("key", "month"),
	} {
		if _, err := s.db.Collection(coll).Indexes().CreateMany(ctx, []mongo.IndexModel{key, expire}); err != nil {
			return fmt.Errorf("mongo index %s: %w", coll, err)
		}
	}
	if _, err := s.db.Collection("machine_stops").Indexes().CreateMany(ctx, []mongo.IndexModel{unique("key", "stop.from"), index("stop.seen"), expire}); err != nil {
		return fmt.Errorf("mongo index machine_stops: %w", err)
	}
	return nil
}

// metricFields are in the order of metrics.Sample.Values.
var metricFields = [metrics.Fields]string{"c", "m", "d", "i", "o", "k", "e", "j", "w"}

type metricSum struct {
	Sum float64 `bson:"s"`
	N   int64   `bson:"n"`
	Max float64 `bson:"x"`
}

func (s *Store) SaveUsage(ctx context.Context, list []metrics.Sample) error {
	var now, recent, hours []mongo.WriteModel
	upsert := func(filter, update bson.D) mongo.WriteModel {
		return mongo.NewUpdateOneModel().SetFilter(filter).SetUpdate(update).SetUpsert(true)
	}
	for _, x := range list {
		key, at := x.Ref.String(), x.At.UTC()
		now = append(now, upsert(bson.D{{Key: "key", Value: key}},
			bson.D{{Key: "$set", Value: bson.D{{Key: "sample", Value: x}, {Key: "expire", Value: at.Add(metrics.KeepRecent)}}}}))

		day := at.Truncate(24 * time.Hour)
		point, inc, peak := bson.D{{Key: "t", Value: at}}, bson.D{}, bson.D{}
		hour := "h." + strconv.Itoa(at.Day()*100+at.Hour())
		for i, v := range x.Values() {
			if v == nil {
				continue
			}
			f := metricFields[i]
			point = append(point, bson.E{Key: f, Value: *v})
			inc = append(inc, bson.E{Key: hour + "." + f + ".s", Value: *v}, bson.E{Key: hour + "." + f + ".n", Value: int64(1)})
			peak = append(peak, bson.E{Key: hour + "." + f + ".x", Value: *v})
		}
		if len(inc) == 0 {
			continue
		}
		recent = append(recent, upsert(bson.D{{Key: "key", Value: key}, {Key: "day", Value: day}},
			bson.D{{Key: "$push", Value: bson.D{{Key: "p", Value: point}}},
				{Key: "$setOnInsert", Value: bson.D{{Key: "expire", Value: day.Add(24*time.Hour + metrics.KeepRecent)}}}}))
		month := time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC)
		hours = append(hours, upsert(bson.D{{Key: "key", Value: key}, {Key: "month", Value: month}},
			bson.D{{Key: "$inc", Value: inc}, {Key: "$max", Value: peak},
				{Key: "$setOnInsert", Value: bson.D{{Key: "expire", Value: month.AddDate(0, 1, 0).Add(metrics.KeepHours)}}}}))
	}
	for _, w := range []struct {
		coll   string
		models []mongo.WriteModel
	}{{"metrics_recent", recent}, {"metrics_hours", hours}, {"metrics_now", now}} {
		if len(w.models) == 0 {
			continue
		}
		if _, err := s.db.Collection(w.coll).BulkWrite(ctx, w.models, options.BulkWrite().SetOrdered(false)); err != nil {
			return fmt.Errorf("%s: %w", w.coll, err)
		}
	}
	return nil
}

func (s *Store) UsageNow(ctx context.Context, since time.Time) ([]metrics.Sample, error) {
	cur, err := s.db.Collection("metrics_now").Find(ctx, bson.D{{Key: "sample.at", Value: bson.D{{Key: "$gte", Value: since}}}},
		options.Find().SetSort(bson.D{{Key: "key", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var docs []struct {
		Sample metrics.Sample `bson:"sample"`
	}
	if err := cur.All(ctx, &docs); err != nil {
		return nil, err
	}
	out := make([]metrics.Sample, len(docs))
	for i, d := range docs {
		out[i] = d.Sample
	}
	return out, nil
}

func (s *Store) UsageHistory(ctx context.Context, ref string, since time.Time, hourly bool) ([]metrics.Point, error) {
	since = since.UTC()
	if hourly {
		return s.usageHours(ctx, ref, since.Truncate(time.Hour))
	}
	cur, err := s.db.Collection("metrics_recent").Find(ctx,
		bson.D{{Key: "key", Value: ref}, {Key: "day", Value: bson.D{{Key: "$gte", Value: since.Truncate(24 * time.Hour)}}}},
		options.Find().SetSort(bson.D{{Key: "day", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var docs []struct {
		P []struct {
			T time.Time `bson:"t"`
			C *float64  `bson:"c"`
			M *float64  `bson:"m"`
			D *float64  `bson:"d"`
			I *float64  `bson:"i"`
			O *float64  `bson:"o"`
			K *float64  `bson:"k"`
			E *float64  `bson:"e"`
			J *float64  `bson:"j"`
			W *float64  `bson:"w"`
		} `bson:"p"`
	}
	if err := cur.All(ctx, &docs); err != nil {
		return nil, err
	}
	var out []metrics.Point
	for _, d := range docs {
		for _, p := range d.P {
			if !p.T.Before(since) {
				out = append(out, metrics.Sample{At: p.T.UTC(), CPU: p.C, Memory: p.M, Disk: p.D, NetIn: p.I, NetOut: p.O, CPUTemp: p.K, DiskTemp: p.E, Players: p.J, Power: p.W}.Point())
			}
		}
	}
	return out, nil
}

func (s *Store) usageHours(ctx context.Context, ref string, since time.Time) ([]metrics.Point, error) {
	first := time.Date(since.Year(), since.Month(), 1, 0, 0, 0, 0, time.UTC)
	cur, err := s.db.Collection("metrics_hours").Find(ctx,
		bson.D{{Key: "key", Value: ref}, {Key: "month", Value: bson.D{{Key: "$gte", Value: first}}}})
	if err != nil {
		return nil, err
	}
	var docs []struct {
		Month time.Time                       `bson:"month"`
		H     map[string]map[string]metricSum `bson:"h"`
	}
	if err := cur.All(ctx, &docs); err != nil {
		return nil, err
	}
	var out []metrics.Point
	for _, d := range docs {
		for k, sums := range d.H {
			n, err := strconv.Atoi(k)
			if err != nil {
				continue
			}
			p := metrics.Point{At: d.Month.UTC().Add(time.Duration((n/100-1)*24+n%100) * time.Hour)}
			if p.At.Before(since) {
				continue
			}
			for i, dst := range p.Values() {
				if v, ok := sums[metricFields[i]]; ok && v.N > 0 {
					*dst = &metrics.Value{Avg: v.Sum / float64(v.N), Max: v.Max}
				}
			}
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b metrics.Point) int { return a.At.Compare(b.At) })
	return out, nil
}

// machine_stops holds one document per stop of a machine.
func (s *Store) SaveStops(ctx context.Context, list []metrics.Stop) error {
	var models []mongo.WriteModel
	for _, x := range list {
		x.From, x.Seen = x.From.UTC(), x.Seen.UTC()
		models = append(models, mongo.NewReplaceOneModel().SetUpsert(true).
			SetFilter(bson.D{{Key: "key", Value: x.Ref.String()}, {Key: "stop.from", Value: x.From}}).
			SetReplacement(bson.D{{Key: "key", Value: x.Ref.String()}, {Key: "stop", Value: x}, {Key: "expire", Value: x.Seen.Add(metrics.KeepStops)}}))
	}
	if len(models) == 0 {
		return nil
	}
	if _, err := s.db.Collection("machine_stops").BulkWrite(ctx, models, options.BulkWrite().SetOrdered(false)); err != nil {
		return fmt.Errorf("machine_stops: %w", err)
	}
	return nil
}

func (s *Store) Stops(ctx context.Context, since time.Time) ([]metrics.Stop, error) {
	cur, err := s.db.Collection("machine_stops").Find(ctx, bson.D{{Key: "stop.seen", Value: bson.D{{Key: "$gte", Value: since}}}},
		options.Find().SetSort(bson.D{{Key: "stop.seen", Value: -1}, {Key: "key", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var docs []struct {
		Stop metrics.Stop `bson:"stop"`
	}
	if err := cur.All(ctx, &docs); err != nil {
		return nil, err
	}
	out := make([]metrics.Stop, len(docs))
	for i, d := range docs {
		out[i] = d.Stop
	}
	return out, nil
}
