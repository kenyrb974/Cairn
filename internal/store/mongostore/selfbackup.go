package mongostore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// What package selfbackup needs to save and restore the whole database.

// collections are all those of Cairn but meta, which only holds the schema
// version and marks. A new collection must be added here, or it would not
// be saved (or to notSaved): TestCollectionsAreListed checks it.
var collections = []string{
	"agents", "ai_usage", "alerts_open", "api_tokens", "audit", "automation_flows", "automation_memory", "automation_rules", "automation_runs", "backup_checks", "bank_txs", "bill_skips", "bills",
	"cloudflare_accounts", "expiries", "exports",
	"extension_data", "extension_objects", "extension_proposals", "extension_status", "extensions", "growth_marks", "host_links", "incident_files", "inventories", "jobs", "ledger",
	"machine_stops", "metrics_hours", "metrics_now", "metrics_recent", "netguard_links", "netguard_nodes",
	"portal_accesses", "portal_accounts", "portal_events", "portal_handovers", "portal_index", "portal_invites", "portal_notices", "portal_pages", "portal_requests", "portal_settings", "portal_tokens",
	"receivables", "restore_tests", "room_marks", "runbook_uses", "runbooks", "settings", "sla_commitments", "sla_exclusions", "status_components", "status_notices", "status_page", "status_periods", "status_times",
	"task_reports", "task_runs", "transfers", "users",
}

// notSaved are left out of the backups: a restore must neither sign anyone
// in again nor announce old news, nor handle a form twice.
// portal_usage is made again at the next measure, portal_tickets at the
// next reading.
var notSaved = []string{"console_sessions", "extension_events", "portal_entries", "portal_sessions", "portal_tickets", "portal_usage"}

const stagePrefix = "restauration_"

// ErrRestoring: the database is only partly restored.
var ErrRestoring = errors.New("a restore of this database was not finished: run the same `cairn selfbackup restore` command again")

func (s *Store) Collections() []string { return slices.Clone(collections) }

func (s *Store) KnownSchema() int { return len(migrations) }

func (s *Store) SchemaVersion(ctx context.Context) (int, error) { return s.schemaVersion(ctx) }

// inventoryDays: how far back a backup keeps one inventory per day, as far
// as the page of changes looks.
const inventoryDays = 31

// Dump reads a collection in the order of _id, so that what is written
// meanwhile neither hides nor repeats a document.
func (s *Store) Dump(ctx context.Context, coll string, full bool, fn func(doc []byte) error) error {
	c := s.db.Collection(coll)
	filter := bson.D{}
	if coll == "inventories" && !full {
		ids, err := s.keptInventories(ctx)
		if err != nil {
			return err
		}
		filter = bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}}
	}
	cur, err := c.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return err
	}
	defer cur.Close(context.WithoutCancel(ctx))
	for cur.Next(ctx) {
		if err := fn(cur.Current); err != nil {
			return err
		}
	}
	return cur.Err()
}

// keptInventories picks the newest one, and the last one of each day.
func (s *Store) keptInventories(ctx context.Context) (bson.A, error) {
	cur, err := s.db.Collection("inventories").Find(ctx, bson.D{}, options.Find().
		SetSort(bson.D{{Key: "collected_at", Value: -1}}).SetProjection(bson.D{{Key: "collected_at", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(context.WithoutCancel(ctx))
	ids := bson.A{}
	var newest time.Time
	days := map[string]bool{}
	for cur.Next(ctx) {
		var d struct {
			ID any       `bson:"_id"`
			At time.Time `bson:"collected_at"`
		}
		if err := cur.Decode(&d); err != nil {
			return nil, err
		}
		if newest.IsZero() {
			newest = d.At
		}
		if newest.Sub(d.At) > inventoryDays*24*time.Hour {
			break
		}
		if day := d.At.UTC().Format(time.DateOnly); !days[day] {
			days[day] = true
			ids = append(ids, d.ID)
		}
	}
	return ids, cur.Err()
}

func (s *Store) Count(ctx context.Context, coll string) (int64, error) {
	return s.db.Collection(coll).CountDocuments(ctx, bson.D{})
}

// --- marks in meta ------------------------------------------------------------

type markDoc struct {
	ID string    `bson:"_id"`
	At time.Time `bson:"at"`
}

func (s *Store) mark(ctx context.Context, id string) (time.Time, bool, error) {
	var d markDoc
	err := s.db.Collection("meta").FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return time.Time{}, false, nil
	}
	return d.At, err == nil, err
}

func (s *Store) setMark(ctx context.Context, id string, on bool) error {
	meta := s.db.Collection("meta")
	if !on {
		_, err := meta.DeleteOne(ctx, bson.D{{Key: "_id", Value: id}})
		return err
	}
	_, err := meta.ReplaceOne(ctx, bson.D{{Key: "_id", Value: id}}, markDoc{ID: id, At: time.Now().UTC()}, options.Replace().SetUpsert(true))
	return err
}

// BeatEvery is how often a running console says so.
const BeatEvery = 30 * time.Second

// Beat tells that a console uses this database; false when it stops.
func (s *Store) Beat(ctx context.Context, on bool) error { return s.setMark(ctx, "running", on) }

// Running: a console gave a sign lately. One that was killed counts for a
// little while.
func (s *Store) Running(ctx context.Context) (bool, time.Time, error) {
	at, ok, err := s.mark(ctx, "running")
	if err != nil || ok && time.Since(at) < 4*BeatEvery {
		return err == nil, at, err
	}
	list, err := s.Instances(ctx)
	if err != nil || len(list) == 0 {
		return false, at, err
	}
	return true, list[0].Seen, nil
}

func (s *Store) SetRestoring(ctx context.Context, on bool) error {
	return s.setMark(ctx, "restoring", on)
}

func (s *Store) Restoring(ctx context.Context) (bool, error) {
	_, on, err := s.mark(ctx, "restoring")
	return on, err
}

func (s *Store) checkRestored(ctx context.Context) error {
	on, err := s.Restoring(ctx)
	if err != nil {
		return fmt.Errorf("mongo meta: %w", err)
	}
	if on {
		return ErrRestoring
	}
	return nil
}

// --- restore --------------------------------------------------------------------

func (s *Store) Stage(ctx context.Context, coll string, docs [][]byte) error {
	if !slices.Contains(collections, coll) {
		return fmt.Errorf("unknown collection %q", coll)
	}
	list := make([]bson.Raw, len(docs))
	for i, d := range docs {
		list[i] = d
		if err := list[i].Validate(); err != nil {
			return fmt.Errorf("%s: %w", coll, err)
		}
	}
	_, err := s.db.Collection(stagePrefix+coll).InsertMany(ctx, list)
	return err
}

func (s *Store) StagedCount(ctx context.Context, coll string) (int64, error) {
	return s.Count(ctx, stagePrefix+coll)
}

func (s *Store) DropStaged(ctx context.Context) error {
	for _, c := range collections {
		if err := s.db.Collection(stagePrefix + c).Drop(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Commit renames the staged collections over the real ones. Each rename is
// atomic; the mark set before covers the moment between two of them. The
// indexes come back when the database is opened again. What the backup
// does not hold is emptied: accounts created since must not outlive it.
func (s *Store) Commit(ctx context.Context, saved []string, schema int) error {
	for _, c := range collections {
		n := int64(0)
		var err error
		if slices.Contains(saved, c) {
			if n, err = s.StagedCount(ctx, c); err != nil {
				return err
			}
		}
		if n == 0 {
			if err := s.db.Collection(c).Drop(ctx); err != nil {
				return fmt.Errorf("%s: %w", c, err)
			}
			continue
		}
		name := s.db.Name() + "."
		// The driver has no helper for it. The command runs on "admin" but
		// asks for no right there: readWrite on the database is enough.
		err = s.client.Database("admin").RunCommand(ctx, bson.D{{Key: "renameCollection", Value: name + stagePrefix + c},
			{Key: "to", Value: name + c}, {Key: "dropTarget", Value: true}}).Err()
		if err != nil {
			return fmt.Errorf("%s: %w", c, err)
		}
	}
	_, err := s.db.Collection("meta").ReplaceOne(ctx, bson.D{{Key: "_id", Value: "schema"}},
		schemaDoc{ID: "schema", Version: schema}, options.Replace().SetUpsert(true))
	return err
}
