package mongostore

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

func (s *Store) ensureRunbookIndexes(ctx context.Context) error {
	if _, err := s.db.Collection("runbook_uses").Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "started_at", Value: -1}}},
		{Keys: bson.D{{Key: "rule", Value: 1}}, Options: options.Index().SetSparse(true)},
	}); err != nil {
		return fmt.Errorf("mongo index runbook_uses: %w", err)
	}
	return nil
}

func (s *Store) Runbooks(ctx context.Context) ([]store.Runbook, error) {
	cur, err := s.db.Collection("runbooks").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "title", Value: 1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []store.Runbook
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) RunbookByID(ctx context.Context, id string) (store.Runbook, error) {
	return one[store.Runbook](ctx, s.db.Collection("runbooks"), byID(id))
}

// saveRev adds a document of revision 0, or replaces the one that still has
// this revision.
func saveRev(ctx context.Context, c *mongo.Collection, id string, rev int, doc any) error {
	if rev == 0 {
		_, err := c.InsertOne(ctx, doc)
		if mongo.IsDuplicateKeyError(err) {
			err = store.ErrConflict
		}
		return err
	}
	res, err := c.ReplaceOne(ctx, append(byID(id), bson.E{Key: "rev", Value: rev}), doc)
	if err == nil && res.MatchedCount == 0 {
		err = store.ErrConflict
	}
	return err
}

func (s *Store) SaveRunbook(ctx context.Context, r store.Runbook) error {
	was := r.Rev
	r.Rev++
	return saveRev(ctx, s.db.Collection("runbooks"), r.ID, was, r)
}

func (s *Store) DeleteRunbook(ctx context.Context, id string) error {
	res, err := s.db.Collection("runbooks").DeleteOne(ctx, byID(id))
	if err == nil && res.DeletedCount == 0 {
		err = store.ErrNotFound
	}
	return err
}

func (s *Store) RunbookUses(ctx context.Context, limit int) ([]store.RunbookUse, error) {
	cur, err := s.db.Collection("runbook_uses").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "started_at", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []store.RunbookUse
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) RunbookUse(ctx context.Context, id string) (store.RunbookUse, error) {
	return one[store.RunbookUse](ctx, s.db.Collection("runbook_uses"), byID(id))
}

func (s *Store) OpenRunbookUse(ctx context.Context, rule, runbook string) (store.RunbookUse, error) {
	return one[store.RunbookUse](ctx, s.db.Collection("runbook_uses"), bson.D{{Key: "rule", Value: rule}, {Key: "runbook", Value: runbook}, {Key: "ended_at", Value: nil}})
}

func (s *Store) SaveRunbookUse(ctx context.Context, u store.RunbookUse) error {
	was := u.Rev
	u.Rev++
	return saveRev(ctx, s.db.Collection("runbook_uses"), u.ID, was, u)
}
