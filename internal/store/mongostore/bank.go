package mongostore

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/finance"
)

func (s *Store) ensureBankIndexes(ctx context.Context) error {
	_, err := s.db.Collection("bank_txs").Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "key", Value: 1}}, Options: options.Index().SetUnique(true).SetName("key_unique")},
		{Keys: bson.D{{Key: "import", Value: 1}}, Options: options.Index().SetName("import")},
	})
	if err != nil {
		return fmt.Errorf("mongo index bank_txs: %w", err)
	}
	return nil
}

// SaveBankTxs adds the new lines only; an ignored line stays ignored.
func (s *Store) SaveBankTxs(ctx context.Context, txs []finance.BankTx) (int, error) {
	if len(txs) == 0 {
		return 0, nil
	}
	ops := make([]mongo.WriteModel, len(txs))
	for i, t := range txs {
		ops[i] = mongo.NewUpdateOneModel().SetFilter(bson.D{{Key: "key", Value: t.Key}}).SetUpdate(bson.D{{Key: "$setOnInsert", Value: t}}).SetUpsert(true)
	}
	res, err := s.db.Collection("bank_txs").BulkWrite(ctx, ops, options.BulkWrite().SetOrdered(false))
	if err != nil {
		return 0, err
	}
	return int(res.UpsertedCount), nil
}

func (s *Store) BankTxs(ctx context.Context) ([]finance.BankTx, error) {
	return findAll[finance.BankTx](ctx, s.db.Collection("bank_txs"), "date")
}

func (s *Store) IgnoreBankTx(ctx context.Context, key, reason string) error {
	up := bson.D{{Key: "$set", Value: bson.D{{Key: "ignored", Value: reason}}}}
	if reason == "" {
		up = bson.D{{Key: "$unset", Value: bson.D{{Key: "ignored", Value: ""}}}}
	}
	res, err := s.db.Collection("bank_txs").UpdateOne(ctx, bson.D{{Key: "key", Value: key}}, up)
	if err == nil && res.MatchedCount == 0 {
		return finance.ErrBankTxNotFound
	}
	return err
}

func (s *Store) DeleteBankImport(ctx context.Context, id string) (int, error) {
	res, err := s.db.Collection("bank_txs").DeleteMany(ctx, bson.D{{Key: "import", Value: id}})
	if err != nil {
		return 0, err
	}
	return int(res.DeletedCount), nil
}
