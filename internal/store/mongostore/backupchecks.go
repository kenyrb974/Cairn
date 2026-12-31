package mongostore

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

func (s *Store) BackupChecks(ctx context.Context) ([]store.BackupCheck, error) {
	cur, err := s.db.Collection("backup_checks").Find(ctx, bson.D{})
	if err != nil {
		return nil, err
	}
	var out []store.BackupCheck
	return out, cur.All(ctx, &out)
}

func (s *Store) SaveBackupCheck(ctx context.Context, c store.BackupCheck) error {
	_, err := s.db.Collection("backup_checks").ReplaceOne(ctx, bson.D{{Key: "_id", Value: c.Target}}, c, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) DeleteBackupCheck(ctx context.Context, target string) error {
	_, err := s.db.Collection("backup_checks").DeleteOne(ctx, bson.D{{Key: "_id", Value: target}})
	return err
}
