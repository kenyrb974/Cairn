package mongostore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

// trialPrefix names the collections of a restore that is only tried. They
// are in the same database, because the account of Cairn may have no right
// on another one. Nothing else reads them: not the backups, which list
// their collections, nor a real restore, which has a prefix of its own.
const trialPrefix = "essai_restauration_"

// ErrTrialHeld: two trials would load the same collections.
var ErrTrialHeld = errors.New("un essai de restauration est déjà en cours")

// Trial is a second Cairn made from a backup, next to the real one.
type Trial struct {
	// Store reads what was loaded, once Prepare is done.
	Store *Store
	main  *Store
	who   string
	stop  func()
}

// NewTrial starts from nothing: what a cut trial left is erased. Call End.
// who tells this trial from those of other processes.
func (s *Store) NewTrial(ctx context.Context, who, host string) (*Trial, error) {
	const place = "restore_test"
	ok, _, err := s.HoldPlace(ctx, place, who, host)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrTrialHeld
	}
	beat, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() { // loading may take longer than the place lasts
		defer close(done)
		t := time.NewTicker(BeatEvery)
		defer t.Stop()
		for {
			select {
			case <-beat.Done():
				return
			case <-t.C:
				_, _, _ = s.HoldPlace(beat, place, who, host)
			}
		}
	}()
	t := &Trial{main: s, who: who, Store: &Store{client: s.client, db: database{Database: s.db.Database, prefix: trialPrefix}}}
	t.stop = func() {
		cancel()
		<-done
		c, end := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer end()
		_ = s.ReleasePlace(c, place, who)
	}
	if err := t.erase(ctx); err != nil {
		t.stop()
		return nil, err
	}
	return t, nil
}

func (t *Trial) erase(ctx context.Context) error {
	names, err := t.main.db.ListCollectionNames(ctx, bson.D{{Key: "name", Value: bson.D{{Key: "$regex", Value: "^" + trialPrefix}}}})
	if err != nil {
		return err
	}
	for _, n := range names {
		if !strings.HasPrefix(n, trialPrefix) {
			continue // the filter already said so: never drop anything else
		}
		if err := t.main.db.Database.Collection(n).Drop(ctx); err != nil {
			return err
		}
	}
	return nil
}

// Load writes documents of a backup.
func (t *Trial) Load(ctx context.Context, coll string, docs [][]byte) error {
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
	_, err := t.Store.db.Collection(coll).InsertMany(ctx, list)
	return err
}

func (t *Trial) Count(ctx context.Context, coll string) (int64, error) {
	return t.Store.Count(ctx, coll)
}

// Prepare does what opening a restored database does: a unique index that
// two documents break, or a migration that fails, shows here.
func (t *Trial) Prepare(ctx context.Context, schema int) error {
	if _, err := t.Store.db.Collection("meta").ReplaceOne(ctx, bson.D{{Key: "_id", Value: "schema"}},
		schemaDoc{ID: "schema", Version: schema}, options.Replace().SetUpsert(true)); err != nil {
		return err
	}
	// Without a lifetime for the inventories: none may leave during the trial.
	return t.Store.prepare(ctx, 0)
}

// Check reads what Cairn needs to start and to be trusted again.
func (t *Trial) Check(ctx context.Context) error {
	if _, err := t.Store.ListUsers(ctx); err != nil {
		return fmt.Errorf("comptes : %w", err)
	}
	if _, err := t.Store.LatestInventory(ctx); err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("dernier inventaire : %w", err)
	}
	book, err := t.Store.StoredEntries(ctx)
	if err != nil {
		return fmt.Errorf("livre des recettes : %w", err)
	}
	if err := finance.Verify(book); err != nil {
		// A line changed in the real ledger is another matter, told elsewhere.
		live, lerr := t.main.StoredEntries(ctx)
		if lerr != nil || finance.Verify(live) == nil {
			return fmt.Errorf("livre des recettes : %w", err)
		}
	}
	return nil
}

// End erases everything that was loaded.
func (t *Trial) End(ctx context.Context) error {
	defer t.stop()
	return t.erase(ctx)
}

// --- results -------------------------------------------------------------------

func (s *Store) ensureRestoreTestIndexes(ctx context.Context) error {
	if _, err := s.db.Collection("restore_tests").Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "at", Value: -1}}}); err != nil {
		return fmt.Errorf("mongo index restore_tests: %w", err)
	}
	return nil
}

func (s *Store) SaveRestoreTest(ctx context.Context, r store.RestoreTest) error {
	_, err := s.db.Collection("restore_tests").InsertOne(ctx, r)
	return err
}

func (s *Store) RestoreTests(ctx context.Context, limit int) ([]store.RestoreTest, error) {
	cur, err := s.db.Collection("restore_tests").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "at", Value: -1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []store.RestoreTest
	return out, cur.All(ctx, &out)
}
