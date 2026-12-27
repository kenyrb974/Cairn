package mongostore

import (
	"context"
	"errors"
	"slices"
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
	list, err := many[tenant.Entry](ctx, s.entries(), which)
	if err != nil || len(list) == 0 {
		return err
	}
	ids := bson.A{}
	for _, e := range list {
		ids = append(ids, e.ID)
	}
	over := by("$set", bson.D{{Key: "state", Value: tenant.EntryFailed}, {Key: "ended_at", Value: now}})
	if _, err := s.entries().UpdateMany(ctx, append(slices.Clone(which), bson.E{Key: "id", Value: by("$in", ids)}), append(slices.Clone(over), bson.E{Key: "$unset", Value: by("values", "")})); err != nil {
		return err
	}
	_, err = s.clientEvents().UpdateMany(ctx, by("id", by("$in", ids)), over)
	return err
}

// The history of the customers: see tenant.Event. MongoDB deletes it at
// expires_at.
func (s *Store) clientEvents() *mongo.Collection { return s.db.Collection("portal_events") }

func (s *Store) AddClientEvent(ctx context.Context, e tenant.Event) error {
	_, err := s.clientEvents().InsertOne(ctx, e)
	return err
}

func (s *Store) ClientEvents(ctx context.Context, customer string) ([]tenant.Event, error) {
	cur, err := s.clientEvents().Find(ctx, by("customer", customer), options.Find().SetSort(by("at", -1)).SetLimit(tenant.MaxEvents))
	if err != nil {
		return nil, err
	}
	var out []tenant.Event
	return out, cur.All(ctx, &out)
}

func (s *Store) ForgetClientEvents(ctx context.Context) error {
	_, err := s.clientEvents().DeleteMany(ctx, bson.D{})
	return err
}

// The tickets listed to the customers: see tenant.Tickets.
func (s *Store) clientTickets() *mongo.Collection { return s.db.Collection("portal_tickets") }

func (s *Store) SaveClientTickets(ctx context.Context, t tenant.Tickets) error {
	_, err := s.clientTickets().ReplaceOne(ctx, bson.D{{Key: "customer", Value: t.Customer}, {Key: "source", Value: t.Source}}, t, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) ClientTickets(ctx context.Context, customer string) ([]tenant.Tickets, error) {
	cur, err := s.clientTickets().Find(ctx, by("customer", customer), options.Find().SetSort(by("source", 1)))
	if err != nil {
		return nil, err
	}
	var out []tenant.Tickets
	return out, cur.All(ctx, &out)
}

func (s *Store) ForgetClientTickets(ctx context.Context, keep []string) error {
	if keep == nil {
		keep = []string{} // null is refused
	}
	_, err := s.clientTickets().DeleteMany(ctx, by("source", by("$nin", keep)))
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
	if _, err := s.entries().ReplaceOne(ctx, by("id", e.ID), e); err != nil {
		return err
	}
	_, err := s.clientEvents().UpdateOne(ctx, by("id", e.ID), by("$set", bson.D{{Key: "state", Value: e.State}, {Key: "message", Value: e.Message}, {Key: "ended_at", Value: e.EndedAt}}))
	return err
}

func (s *Store) InterruptEntries(ctx context.Context, actions bool, now time.Time) error {
	return s.closeEntries(ctx, bson.D{{Key: "state", Value: tenant.EntryRunning}, kindOf(actions)}, now)
}
