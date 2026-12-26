package mongostore

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/alert"
)

// alerts_open holds one document: the problems already reported and not over.
type openAlerts struct {
	ID       string              `bson:"_id"`
	Problems []alert.OpenProblem `bson:"problems"`
}

const openAlertsID = "open"

func (s *Store) OpenProblems(ctx context.Context) ([]alert.OpenProblem, error) {
	var d openAlerts
	err := s.db.Collection("alerts_open").FindOne(ctx, bson.D{{Key: "_id", Value: openAlertsID}}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	return d.Problems, err
}

func (s *Store) SaveOpenProblems(ctx context.Context, list []alert.OpenProblem) error {
	_, err := s.db.Collection("alerts_open").ReplaceOne(ctx, bson.D{{Key: "_id", Value: openAlertsID}},
		openAlerts{ID: openAlertsID, Problems: list}, options.Replace().SetUpsert(true))
	return err
}

var _ alert.Memory = (*Store)(nil)
