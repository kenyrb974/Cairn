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

// exportDoc holds its server in "busy" while it is open, as transferDoc
// does: one at a time, whatever the number of consoles.
type exportDoc struct {
	store.Export `bson:",inline"`
	Busy         string `bson:"busy,omitempty"`
}

func exportOf(e store.Export) exportDoc {
	d := exportDoc{Export: e}
	if e.Open() {
		d.Busy = e.Server
	}
	return d
}

func (s *Store) exports() *mongo.Collection { return s.db.Collection("exports") }

func (s *Store) ensureExportIndexes(ctx context.Context) error {
	if _, err := s.exports().Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "busy", Value: 1}}, Options: options.Index().SetName("busy_unique").SetUnique(true).
			SetPartialFilterExpression(bson.D{{Key: "busy", Value: bson.D{{Key: "$exists", Value: true}}}})},
	}); err != nil {
		return fmt.Errorf("mongo index exports: %w", err)
	}
	return nil
}

func (s *Store) AddExport(ctx context.Context, e store.Export) error {
	_, err := s.exports().InsertOne(ctx, exportOf(e))
	if mongo.IsDuplicateKeyError(err) {
		return store.ErrConflict
	}
	return err
}

func (s *Store) Export(ctx context.Context, id string) (store.Export, error) {
	var d exportDoc
	err := s.exports().FindOne(ctx, byID(id)).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = store.ErrNotFound
	}
	return d.Export, err
}

func (s *Store) Exports(ctx context.Context, limit int) ([]store.Export, error) {
	cur, err := s.exports().Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var docs []exportDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, err
	}
	out := make([]store.Export, len(docs))
	for i, d := range docs {
		out[i] = d.Export
	}
	return out, nil
}

func (s *Store) SaveExport(ctx context.Context, e store.Export) (store.Export, error) {
	was := e.Rev
	e.Rev++
	res, err := s.exports().ReplaceOne(ctx, bson.D{{Key: "_id", Value: e.ID}, {Key: "rev", Value: was}}, exportOf(e))
	if err == nil && res.MatchedCount == 0 {
		err = store.ErrConflict
	}
	return e, err
}
