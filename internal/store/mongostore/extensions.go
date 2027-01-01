package mongostore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
)

// extensions (what the administrators decided), extension_status (what
// `cairn web` sees) and extension_data (the isolated storage, one document
// per key, always queried with the extension's id).
func (s *Store) ensureExtensionIndexes(ctx context.Context) error {
	_, err := s.db.Collection("extension_data").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "ext", Value: 1}, {Key: "key", Value: 1}}, Options: options.Index().SetUnique(true).SetName("ext_key_unique"),
	})
	if err != nil {
		return fmt.Errorf("mongo index extension_data: %w", err)
	}
	_, err = s.db.Collection("extension_proposals").Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "extension", Value: 1}, {Key: "created_at", Value: -1}}, Options: options.Index().SetName("extension_created")},
		// What was decided stays in the audit log.
		{Keys: bson.D{{Key: "created_at", Value: 1}}, Options: options.Index().SetName("created_ttl").SetExpireAfterSeconds(int32((90 * 24 * time.Hour).Seconds()))},
	})
	if err != nil {
		return fmt.Errorf("mongo index extension_proposals: %w", err)
	}
	_, err = s.events().Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "extension", Value: 1}, {Key: "state", Value: 1}, {Key: "seq", Value: 1}}, Options: options.Index().SetName("extension_state_seq")},
		{Keys: bson.D{{Key: "expire_at", Value: 1}}, Options: options.Index().SetName("expire_ttl").SetExpireAfterSeconds(0)},
	})
	if err != nil {
		return fmt.Errorf("mongo index extension_events: %w", err)
	}
	return nil
}

func byID(id string) bson.D { return bson.D{{Key: "_id", Value: id}} }

func (s *Store) Extensions(ctx context.Context) ([]store.Extension, error) {
	cur, err := s.db.Collection("extensions").Find(ctx, bson.D{}, options.Find().SetSort(byID1))
	if err != nil {
		return nil, err
	}
	var out []store.Extension
	err = cur.All(ctx, &out)
	return out, err
}

var byID1 = bson.D{{Key: "_id", Value: 1}}

func (s *Store) ExtensionByID(ctx context.Context, id string) (store.Extension, error) {
	var e store.Extension
	err := s.db.Collection("extensions").FindOne(ctx, byID(id)).Decode(&e)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return e, store.ErrNotFound
	}
	return e, err
}

func (s *Store) SaveExtension(ctx context.Context, e store.Extension) (store.Extension, error) {
	old := e.Rev
	e.Rev++
	if old == 0 {
		_, err := s.db.Collection("extensions").InsertOne(ctx, e)
		if mongo.IsDuplicateKeyError(err) {
			err = store.ErrConflict
		}
		return e, err
	}
	res, err := s.db.Collection("extensions").ReplaceOne(ctx, append(byID(e.ID), bson.E{Key: "rev", Value: old}), e)
	if err == nil && res.MatchedCount == 0 {
		err = store.ErrConflict
	}
	return e, err
}

// DeleteExtension removes the record last: if it stops in the middle, the
// extension is still listed and the call can be made again.
func (s *Store) DeleteExtension(ctx context.Context, id string) error {
	if _, err := s.db.Collection("extension_data").DeleteMany(ctx, bson.D{{Key: "ext", Value: id}}); err != nil {
		return err
	}
	if _, err := s.events().DeleteMany(ctx, bson.D{{Key: "extension", Value: id}}); err != nil {
		return err
	}
	if _, err := s.proposals().DeleteMany(ctx, bson.D{{Key: "extension", Value: id}}); err != nil {
		return err
	}
	if _, err := s.db.Collection("extension_objects").DeleteOne(ctx, byID(id)); err != nil {
		return err
	}
	if _, err := s.db.Collection("extension_status").DeleteOne(ctx, byID(id)); err != nil {
		return err
	}
	_, err := s.db.Collection("extensions").DeleteOne(ctx, byID(id))
	return err
}

func (s *Store) ExtensionStatuses(ctx context.Context) (map[string]store.ExtensionStatus, error) {
	cur, err := s.db.Collection("extension_status").Find(ctx, bson.D{})
	if err != nil {
		return nil, err
	}
	var list []store.ExtensionStatus
	if err := cur.All(ctx, &list); err != nil {
		return nil, err
	}
	out := map[string]store.ExtensionStatus{}
	for _, st := range list {
		out[st.ID] = st
	}
	return out, nil
}

func (s *Store) SetExtensionStatus(ctx context.Context, st store.ExtensionStatus) error {
	_, err := s.db.Collection("extension_status").ReplaceOne(ctx, byID(st.ID), st, options.Replace().SetUpsert(true))
	return err
}

type extData struct {
	Ext   string `bson:"ext"`
	Key   string `bson:"key"`
	Value string `bson:"value"` // JSON
	Size  int    `bson:"size"`
}

func (s *Store) ExtensionObjects(ctx context.Context, id string) (o store.ExtensionObjects, err error) {
	err = s.db.Collection("extension_objects").FindOne(ctx, byID(id)).Decode(&o)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return o, store.ErrNotFound
	}
	return o, err
}

func (s *Store) SetExtensionObjects(ctx context.Context, o store.ExtensionObjects) error {
	_, err := s.db.Collection("extension_objects").ReplaceOne(ctx, byID(o.ID), o, options.Replace().SetUpsert(true))
	return err
}

func extKey(id, key string) bson.D { return bson.D{{Key: "ext", Value: id}, {Key: "key", Value: key}} }

func (s *Store) ExtensionData(ctx context.Context, id, key string) (json.RawMessage, error) {
	var d extData
	err := s.db.Collection("extension_data").FindOne(ctx, extKey(id, key)).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, store.ErrNotFound
	}
	return json.RawMessage(d.Value), err
}

// SetExtensionData counts what is stored, then writes. The caller makes
// one write at a time per extension.
func (s *Store) SetExtensionData(ctx context.Context, id, key string, v json.RawMessage, max int) error {
	coll := s.db.Collection("extension_data")
	cur, err := coll.Aggregate(ctx, bson.A{
		bson.D{{Key: "$match", Value: bson.D{{Key: "ext", Value: id}, {Key: "key", Value: bson.D{{Key: "$ne", Value: key}}}}}},
		bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: nil}, {Key: "total", Value: bson.D{{Key: "$sum", Value: "$size"}}}}}},
	})
	if err != nil {
		return err
	}
	var sums []struct {
		Total int `bson:"total"`
	}
	if err := cur.All(ctx, &sums); err != nil {
		return err
	}
	size := len(key) + len(v)
	if size > max || len(sums) > 0 && sums[0].Total+size > max {
		return store.ErrQuota
	}
	_, err = coll.ReplaceOne(ctx, extKey(id, key), extData{id, key, string(v), size}, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) DeleteExtensionData(ctx context.Context, id, key string) error {
	_, err := s.db.Collection("extension_data").DeleteOne(ctx, extKey(id, key))
	return err
}

func (s *Store) ExtensionKeys(ctx context.Context, id, prefix string, limit int) ([]string, error) {
	q := bson.D{{Key: "ext", Value: id}}
	if prefix != "" {
		q = append(q, bson.E{Key: "key", Value: bson.Regex{Pattern: "^" + regexp.QuoteMeta(prefix)}})
	}
	cur, err := s.db.Collection("extension_data").Find(ctx, q,
		options.Find().SetSort(bson.D{{Key: "key", Value: 1}}).SetLimit(int64(limit)).SetProjection(bson.D{{Key: "key", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var list []extData
	if err := cur.All(ctx, &list); err != nil {
		return nil, err
	}
	var out []string
	for _, d := range list {
		out = append(out, d.Key)
	}
	return out, nil
}

func (s *Store) proposals() *mongo.Collection { return s.db.Collection("extension_proposals") }

func (s *Store) AddProposal(ctx context.Context, p store.Proposal) error {
	_, err := s.proposals().InsertOne(ctx, p)
	return err
}

func (s *Store) Proposals(ctx context.Context, ext string, limit int) ([]store.Proposal, error) {
	q := bson.D{}
	if ext != "" {
		q = bson.D{{Key: "extension", Value: ext}}
	}
	cur, err := s.proposals().Find(ctx, q, options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []store.Proposal
	err = cur.All(ctx, &out)
	return out, err
}

func (s *Store) ProposalByID(ctx context.Context, id string) (store.Proposal, error) {
	var p store.Proposal
	err := s.proposals().FindOne(ctx, byID(id)).Decode(&p)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return p, store.ErrNotFound
	}
	return p, err
}

func (s *Store) ProposedBackups(ctx context.Context, ext, target, customer string) ([]string, error) {
	q := bson.D{{Key: "extension", Value: ext}, {Key: "action", Value: store.ProposeBackup}, {Key: "target", Value: target}, {Key: "backup", Value: bson.D{{Key: "$gt", Value: ""}}},
		{Key: "customer", Value: customer}}
	if customer == "" {
		q[len(q)-1].Value = nil // it is left out then
	}
	cur, err := s.proposals().Find(ctx, q)
	if err != nil {
		return nil, err
	}
	var list []store.Proposal
	if err := cur.All(ctx, &list); err != nil {
		return nil, err
	}
	var out []string
	for _, p := range list {
		out = append(out, p.Backup)
	}
	return out, nil
}

func (s *Store) NoteProposal(ctx context.Context, id, backup, problem string) error {
	return s.noteProposal(ctx, id, bson.D{{Key: "backup", Value: backup}, {Key: "problem", Value: problem}})
}

func (s *Store) NoteProposalWork(ctx context.Context, id, job string) error {
	return s.noteProposal(ctx, id, bson.D{{Key: "work", Value: job}})
}

func (s *Store) noteProposal(ctx context.Context, id string, set bson.D) error {
	res, err := s.proposals().UpdateOne(ctx, byID(id), bson.D{{Key: "$set", Value: set}})
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) DecideProposal(ctx context.Context, id, state, by string, at time.Time) error {
	from := bson.A{store.ProposalOpen}
	if state != store.ProposalRunning && state != store.ProposalRefused { // these two answer the question, once
		from = append(from, store.ProposalRunning)
	}
	res, err := s.proposals().UpdateOne(ctx, append(byID(id), bson.E{Key: "state", Value: bson.D{{Key: "$in", Value: from}}}),
		bson.D{{Key: "$set", Value: bson.D{{Key: "state", Value: state}, {Key: "decided_by", Value: by}, {Key: "decided_at", Value: at}}}})
	if err == nil && res.MatchedCount == 0 {
		return store.ErrConflict
	}
	return err
}

func (s *Store) InventoryTime(ctx context.Context) (time.Time, error) {
	var d inventoryDoc
	err := s.db.Collection("inventories").FindOne(ctx, bson.D{}, options.FindOne().
		SetSort(bson.D{{Key: "collected_at", Value: -1}}).SetProjection(bson.D{{Key: "collected_at", Value: 1}})).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return time.Time{}, store.ErrNotFound
	}
	return d.CollectedAt, err
}
