package mongostore

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// migrations bring a database from one schema version to the next: the
// first one leads to version 1. A database without a version comes from
// before versions existed and gets them all. Each must be safe to run
// twice (a stop in the middle, two Cairn starting together) and must never
// lose data. Only append to this list.
var migrations = []func(ctx context.Context, db *mongo.Database) error{
	dropReplacedIndexes,
}

// ErrNewerSchema protects the data from an older Cairn. Versions from
// before the schema had a number do not check it.
var ErrNewerSchema = errors.New("this database was written by a newer version of Cairn: update Cairn")

type schemaDoc struct {
	ID      string `bson:"_id"`
	Version int    `bson:"version"`
}

func (s *Store) schemaVersion(ctx context.Context) (int, error) {
	var d schemaDoc
	err := s.db.Collection("meta").FindOne(ctx, bson.D{{Key: "_id", Value: "schema"}}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return 0, nil
	}
	return d.Version, err
}

func (s *Store) migrate(ctx context.Context) error {
	v, err := s.schemaVersion(ctx)
	if err != nil {
		return fmt.Errorf("mongo schema version: %w", err)
	}
	if v > len(migrations) {
		return fmt.Errorf("%w (schema %d, this version knows %d)", ErrNewerSchema, v, len(migrations))
	}
	for ; v < len(migrations); v++ {
		if err := migrations[v](ctx, s.db); err != nil {
			return fmt.Errorf("mongo migration to schema %d: %w", v+1, err)
		}
		// $max: another Cairn may already be further.
		if _, err := s.db.Collection("meta").UpdateOne(ctx, bson.D{{Key: "_id", Value: "schema"}},
			bson.D{{Key: "$max", Value: bson.D{{Key: "version", Value: v + 1}}}}, options.UpdateOne().SetUpsert(true)); err != nil {
			return fmt.Errorf("mongo schema version: %w", err)
		}
	}
	return nil
}

// dropReplacedIndexes: earlier versions indexed the ledger on "date",
// which no query uses, and the audit log on the time alone. Open creates
// their replacements.
func dropReplacedIndexes(ctx context.Context, db *mongo.Database) error {
	for _, i := range [][2]string{{"ledger", "date_1"}, {"audit", "time_-1"}, {"audit", "target_1_time_-1"}} {
		err := db.Collection(i[0]).Indexes().DropOne(ctx, i[1])
		if err != nil && !hasCode(err, codeIndexNotFound) && !hasCode(err, codeNamespaceNotFound) {
			return err
		}
	}
	return nil
}
