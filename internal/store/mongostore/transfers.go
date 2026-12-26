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

// transfers has one document per transfer. "busy" holds its two servers
// while it is open: a unique index keeps two transfers apart, whatever the
// number of consoles.
type transferDoc struct {
	store.Transfer `bson:",inline"`
	Busy           []string `bson:"busy,omitempty"`
}

func docOf(t store.Transfer) transferDoc {
	d := transferDoc{Transfer: t}
	if t.Open() {
		d.Busy = []string{t.From, t.To}
	}
	return d
}

func (s *Store) transfers() *mongo.Collection { return s.db.Collection("transfers") }

func (s *Store) ensureTransferIndexes(ctx context.Context) error {
	if _, err := s.transfers().Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "created_at", Value: -1}}},
		{Keys: bson.D{{Key: "busy", Value: 1}}, Options: options.Index().SetName("busy_unique").SetUnique(true).
			SetPartialFilterExpression(bson.D{{Key: "busy", Value: bson.D{{Key: "$exists", Value: true}}}})},
	}); err != nil {
		return fmt.Errorf("mongo index transfers: %w", err)
	}
	return nil
}

func (s *Store) AddTransfer(ctx context.Context, t store.Transfer) error {
	_, err := s.transfers().InsertOne(ctx, docOf(t))
	if mongo.IsDuplicateKeyError(err) {
		return store.ErrConflict
	}
	return err
}

func (s *Store) Transfer(ctx context.Context, id string) (store.Transfer, error) {
	var d transferDoc
	err := s.transfers().FindOne(ctx, byID(id)).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		err = store.ErrNotFound
	}
	return d.Transfer, err
}

func (s *Store) Transfers(ctx context.Context, limit int) ([]store.Transfer, error) {
	cur, err := s.transfers().Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var docs []transferDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, err
	}
	out := make([]store.Transfer, len(docs))
	for i, d := range docs {
		out[i] = d.Transfer
	}
	return out, nil
}

func (s *Store) SaveTransfer(ctx context.Context, t store.Transfer) (store.Transfer, error) {
	was := t.Rev
	t.Rev++
	res, err := s.transfers().ReplaceOne(ctx, bson.D{{Key: "_id", Value: t.ID}, {Key: "rev", Value: was}}, docOf(t))
	if err == nil && res.MatchedCount == 0 {
		err = store.ErrConflict
	}
	return t, err
}
