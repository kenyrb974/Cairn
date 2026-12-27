package mongostore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/sla"
	"github.com/kenyrb974/cairn/internal/status"
)

// incident_files holds the internal side of the incidents (their public
// side is in status_notices); sla_commitments and sla_exclusions what was
// promised and what is left out of the count. Nothing is deleted.
func (s *Store) ensureSLAIndexes(ctx context.Context) error {
	for _, coll := range []string{"incident_files", "sla_commitments", "sla_exclusions"} {
		if _, err := s.db.Collection(coll).Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{Key: "id", Value: 1}}, Options: options.Index().SetUnique(true).SetName("id_unique"),
		}); err != nil {
			return fmt.Errorf("mongo index %s: %w", coll, err)
		}
	}
	return nil
}

// saveVersion writes doc, whose version field is read+1, if the stored one
// is still at read (0: it must not exist yet). It returns changed otherwise.
func (s *Store) saveVersion(ctx context.Context, coll, id string, read int, doc any, changed error) error {
	if read == 0 {
		_, err := s.db.Collection(coll).InsertOne(ctx, doc)
		if mongo.IsDuplicateKeyError(err) {
			return changed
		}
		return err
	}
	res, err := s.db.Collection(coll).ReplaceOne(ctx, bson.D{{Key: "id", Value: id}, {Key: "version", Value: read}}, doc)
	if err == nil && res.MatchedCount == 0 {
		return changed
	}
	return err
}

func (s *Store) IncidentFiles(ctx context.Context) ([]status.IncidentFile, error) {
	cur, err := s.db.Collection("incident_files").Find(ctx, bson.D{})
	if err != nil {
		return nil, err
	}
	var out []status.IncidentFile
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) IncidentFile(ctx context.Context, id string) (status.IncidentFile, error) {
	f := status.IncidentFile{ID: id}
	err := s.db.Collection("incident_files").FindOne(ctx, bson.D{{Key: "id", Value: id}}).Decode(&f)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return status.IncidentFile{ID: id}, nil
	}
	return f, err
}

func (s *Store) SaveIncidentFile(ctx context.Context, f status.IncidentFile) error {
	read := f.Version
	f.Version++
	return s.saveVersion(ctx, "incident_files", f.ID, read, f, status.ErrFileChanged)
}

func (s *Store) SetNoticeMachine(ctx context.Context, id, ref string, hit bool) error {
	op := "$pull"
	if hit {
		op = "$addToSet"
	}
	res, err := s.db.Collection("status_notices").UpdateOne(ctx, bson.D{{Key: "id", Value: id}}, bson.D{{Key: op, Value: bson.D{{Key: "machines", Value: ref}}}})
	if err == nil && res.MatchedCount == 0 {
		return status.ErrNoNotice
	}
	return err
}

func (s *Store) SLACommitments(ctx context.Context) ([]sla.Commitment, error) {
	cur, err := s.db.Collection("sla_commitments").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []sla.Commitment
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) SaveSLACommitment(ctx context.Context, c sla.Commitment) error {
	read := c.Version
	c.Version++
	return s.saveVersion(ctx, "sla_commitments", c.ID, read, c, sla.ErrChanged)
}

func (s *Store) SLAExclusions(ctx context.Context) ([]sla.Exclusion, error) {
	cur, err := s.db.Collection("sla_exclusions").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "from", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []sla.Exclusion
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) InsertSLAExclusion(ctx context.Context, e sla.Exclusion) error {
	_, err := s.db.Collection("sla_exclusions").InsertOne(ctx, e)
	return err
}

func (s *Store) RemoveSLAExclusion(ctx context.Context, id, by string, at time.Time) error {
	res, err := s.db.Collection("sla_exclusions").UpdateOne(ctx,
		bson.D{{Key: "id", Value: id}, {Key: "removed_at", Value: bson.D{{Key: "$exists", Value: false}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "removed_at", Value: at}, {Key: "removed_by", Value: by}}}})
	if err == nil && res.MatchedCount == 0 {
		return sla.ErrNoExclusion
	}
	return err
}
