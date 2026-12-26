package mongostore

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// Forms of extensions sent by the customers: see tenant.Entry. MongoDB
// deletes them at expires_at.
func (s *Store) entries() *mongo.Collection { return s.db.Collection("portal_entries") }

func (s *Store) SendEntry(ctx context.Context, e tenant.Entry) error {
	_, err := s.entries().InsertOne(ctx, e)
	return err
}

func (s *Store) EntryByID(ctx context.Context, id string) (tenant.Entry, error) {
	return one[tenant.Entry](ctx, s.entries(), by("id", id))
}

func (s *Store) OpenEntries(ctx context.Context, customer string, now time.Time) (int, error) {
	list, err := many[tenant.Entry](ctx, s.entries(), bson.D{{Key: "customer", Value: customer}, {Key: "state", Value: by("$in", bson.A{tenant.EntryWaiting, tenant.EntryRunning})}})
	n := 0
	for _, e := range list {
		if !e.Over(now) {
			n++
		}
	}
	return n, err
}

// closeEntries fails those of a state, and erases what was typed.
func (s *Store) closeEntries(ctx context.Context, which bson.D, now time.Time) error {
	_, err := s.entries().UpdateMany(ctx, which, bson.D{
		{Key: "$set", Value: bson.D{{Key: "state", Value: tenant.EntryFailed}, {Key: "ended_at", Value: now}}},
		{Key: "$unset", Value: by("values", "")}})
	return err
}

// kindOf separates the actions of Cairn from the forms of extensions.
func kindOf(actions bool) bson.E {
	if actions {
		return bson.E{Key: "extension", Value: ""}
	}
	return bson.E{Key: "extension", Value: by("$ne", "")}
}

func (s *Store) ActionsOf(ctx context.Context, customer string) ([]tenant.Entry, error) {
	cur, err := s.entries().Find(ctx, bson.D{{Key: "customer", Value: customer}, kindOf(true)}, options.Find().SetSort(by("created_at", -1)).SetLimit(200))
	if err != nil {
		return nil, err
	}
	var out []tenant.Entry
	return out, cur.All(ctx, &out)
}

func (s *Store) TakeEntry(ctx context.Context, actions bool, now time.Time) (tenant.Entry, error) {
	limit := now.Add(-tenant.EntryPatience)
	var e tenant.Entry
	err := s.entries().FindOneAndUpdate(ctx, bson.D{{Key: "state", Value: tenant.EntryWaiting}, kindOf(actions), {Key: "created_at", Value: by("$gte", limit)}},
		by("$set", by("state", tenant.EntryRunning)), options.FindOneAndUpdate().SetSort(by("created_at", 1)).SetReturnDocument(options.After)).Decode(&e)
	if errors.Is(err, mongo.ErrNoDocuments) {
		if err := s.closeEntries(ctx, bson.D{{Key: "state", Value: tenant.EntryWaiting}, kindOf(actions), {Key: "created_at", Value: by("$lt", limit)}}, now); err != nil {
			return e, err
		}
		return e, store.ErrNotFound
	}
	return e, err
}

func (s *Store) EndEntry(ctx context.Context, e tenant.Entry) error {
	e.Values = nil
	_, err := s.entries().ReplaceOne(ctx, by("id", e.ID), e)
	return err
}

func (s *Store) InterruptEntries(ctx context.Context, actions bool, now time.Time) error {
	return s.closeEntries(ctx, bson.D{{Key: "state", Value: tenant.EntryRunning}, kindOf(actions)}, now)
}
