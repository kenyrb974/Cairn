package mongostore

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/finance"
)

// The ledger collection is insert-only from Cairn's side. Unique indexes
// enforce the sequence and the import idempotency.
func (s *Store) ensureLedgerIndexes(ctx context.Context) error {
	idx := s.db.Collection("ledger").Indexes()
	_, err := idx.CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "seq", Value: 1}}, Options: options.Index().SetUnique(true).SetName("seq_unique")},
		{
			Keys: bson.D{{Key: "kind", Value: 1}, {Key: "source", Value: 1}, {Key: "external_id", Value: 1}},
			Options: options.Index().SetUnique(true).SetName("import_unique").
				SetPartialFilterExpression(bson.D{{Key: "external_id", Value: bson.D{{Key: "$type", Value: "string"}}}}),
		},
		{Keys: bson.D{{Key: "date.time", Value: 1}}}, // a finance.Date is stored as {time: ...}
	})
	if err != nil {
		return fmt.Errorf("mongo index ledger: %w", err)
	}
	// Earlier versions indexed "date", which no query uses.
	if err := idx.DropOne(ctx, "date_1"); err != nil && !hasCode(err, codeIndexNotFound) {
		return fmt.Errorf("mongo index ledger: %w", err)
	}
	return nil
}

func (s *Store) LastEntry(ctx context.Context) (*finance.Entry, error) {
	var e finance.Entry
	err := s.db.Collection("ledger").FindOne(ctx, bson.D{}, options.FindOne().SetSort(bson.D{{Key: "seq", Value: -1}})).Decode(&e)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *Store) InsertEntry(ctx context.Context, e finance.Entry) error {
	_, err := s.db.Collection("ledger").InsertOne(ctx, e)
	if mongo.IsDuplicateKeyError(err) {
		if strings.Contains(err.Error(), "seq_unique") {
			return finance.ErrSeqTaken
		}
		return finance.ErrDuplicate
	}
	return err
}

func (s *Store) Entries(ctx context.Context, f finance.EntryFilter) ([]finance.Entry, error) {
	q := bson.D{}
	if f.Kind != "" {
		q = append(q, bson.E{Key: "kind", Value: f.Kind})
	}
	rng := bson.D{}
	if !f.From.IsZero() {
		rng = append(rng, bson.E{Key: "$gte", Value: f.From})
	}
	if !f.To.IsZero() {
		rng = append(rng, bson.E{Key: "$lte", Value: f.To})
	}
	if len(rng) > 0 {
		q = append(q, bson.E{Key: "date.time", Value: rng})
	}
	cur, err := s.db.Collection("ledger").Find(ctx, q, options.Find().SetSort(bson.D{{Key: "seq", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []finance.Entry
	return out, cur.All(ctx, &out)
}
