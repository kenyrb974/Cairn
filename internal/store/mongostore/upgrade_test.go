package mongostore

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func testDB(t *testing.T) (context.Context, Options) {
	t.Helper()
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	o := Options{URI: uri, Database: fmt.Sprintf("cairn_test_%d", time.Now().UnixNano())}
	t.Cleanup(func() {
		defer cancel()
		s, err := Open(ctx, o)
		if err != nil {
			return
		}
		names, _ := s.db.ListCollectionNames(ctx, bson.D{})
		for _, n := range names {
			_ = s.db.Collection(n).Drop(ctx)
		}
		_ = s.Close(ctx)
	})
	return ctx, o
}

// Changing inventory_ttl in cairn.json must not stop Cairn from starting.
func TestRetentionCanChange(t *testing.T) {
	ctx, o := testDB(t)
	for _, ttl := range []time.Duration{0, 24 * time.Hour, 48 * time.Hour, 0} {
		o.InventoryTTL = ttl
		s, err := Open(ctx, o)
		if err != nil {
			t.Fatalf("ttl %s: %v", ttl, err)
		}
		cur, err := s.db.Collection("inventories").Indexes().List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var idx []struct {
			Name string `bson:"name"`
			TTL  *int64 `bson:"expireAfterSeconds"`
		}
		if err := cur.All(ctx, &idx); err != nil {
			t.Fatal(err)
		}
		var got time.Duration
		for _, i := range idx {
			if i.TTL != nil {
				got = time.Duration(*i.TTL) * time.Second
			}
		}
		if got != ttl {
			t.Errorf("ttl %s: index expires after %s", ttl, got)
		}
		s.Close(ctx)
	}
}

// A large hoster: MongoDB refuses documents above 16 MB.
func TestLargeInventory(t *testing.T) {
	ctx, o := testDB(t)
	s, err := Open(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	inv := &core.Inventory{CollectedAt: time.Now().UTC().Truncate(time.Millisecond)}
	for i := range 90000 {
		inv.Backups = append(inv.Backups, core.Backup{Ref: core.SourceRef{System: "s3", Instance: "b", ID: fmt.Sprintf("%d/%x/%x", i, rand.Uint64(), rand.Uint64())},
			Name: fmt.Sprintf("backup-%x-%x.tar.gz", rand.Uint64(), rand.Uint64()), Location: "bucket/servers/world", Status: core.BackupOK, CreatedAt: inv.CollectedAt})
	}
	if err := s.SaveInventory(ctx, inv); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := s.LatestInventory(ctx)
	if err != nil || len(got.Backups) != len(inv.Backups) || got.Backups[89999].Name != inv.Backups[89999].Name {
		t.Fatalf("read back: %v", err)
	}
	// The page of changes reads past inventories, compressed ones too.
	old, err := s.InventoryAt(ctx, time.Now())
	if err != nil || len(old.Backups) != len(inv.Backups) {
		t.Fatalf("read back by date: %v", err)
	}
}

// Inventories written by earlier versions stay readable.
func TestReadsOldInventoryFormat(t *testing.T) {
	ctx, o := testDB(t)
	s, err := Open(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	if _, err := s.db.Collection("inventories").InsertOne(ctx, bson.D{{Key: "collected_at", Value: time.Now()}, {Key: "json", Value: `{"servers":[{"name":"old"}]}`}}); err != nil {
		t.Fatal(err)
	}
	inv, err := s.LatestInventory(ctx)
	if err != nil || len(inv.Servers) != 1 || inv.Servers[0].Name != "old" {
		t.Fatalf("%+v %v", inv, err)
	}
}

// The date filter of the ledger must use its index.
func TestLedgerDateIndex(t *testing.T) {
	ctx, o := testDB(t)
	s, err := Open(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	var res bson.M
	err = s.db.RunCommand(ctx, bson.D{{Key: "explain", Value: bson.D{{Key: "find", Value: "ledger"},
		{Key: "filter", Value: bson.D{{Key: "date.time", Value: bson.D{{Key: "$gte", Value: time.Now()}}}}}}}, {Key: "verbosity", Value: "queryPlanner"}}).Decode(&res)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := bson.MarshalExtJSON(res["queryPlanner"], false, false)
	if !containsStage(string(raw), "IXSCAN") {
		t.Errorf("no index used: %s", raw)
	}
}

func containsStage(plan, stage string) bool { return strings.Contains(plan, `"`+stage+`"`) }

// A database of an earlier version is brought up to date once, keeps its
// data, and an older Cairn refuses a newer one.
func TestSchemaVersion(t *testing.T) {
	ctx, o := testDB(t)
	s, err := Open(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	// Back to what earlier versions left.
	s.db.Collection("meta").Drop(ctx)
	s.db.Collection("ledger").Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "date", Value: 1}}})
	s.db.Collection("ledger").InsertOne(ctx, bson.D{{Key: "seq", Value: int64(1)}, {Key: "party", Value: "kept"}})
	for range 2 {
		again, err := Open(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		again.Close(ctx)
	}
	if v, err := s.schemaVersion(ctx); err != nil || v != len(migrations) {
		t.Fatalf("version %d %v", v, err)
	}
	specs, _ := s.db.Collection("ledger").Indexes().ListSpecifications(ctx)
	for _, i := range specs {
		if i.Name == "date_1" {
			t.Error("old index still there")
		}
	}
	if e, err := s.LastEntry(ctx); err != nil || e == nil || e.Party != "kept" {
		t.Fatalf("data lost: %+v %v", e, err)
	}
	s.db.Collection("meta").UpdateOne(ctx, bson.D{}, bson.D{{Key: "$set", Value: bson.D{{Key: "version", Value: 99}}}})
	if _, err := Open(ctx, o); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("newer schema: %v", err)
	}
	s.db.Collection("meta").Drop(ctx) // let the cleanup open it
}

// An intent and its result may fall in the same millisecond.
func TestAuditOrderWithinTheSameInstant(t *testing.T) {
	ctx, o := testDB(t)
	s, err := Open(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(ctx)
	for name, st := range map[string]store.Store{"mongo": s, "memory": memory.New()} {
		now := time.Now()
		for i := range 20 {
			if err := st.AppendAudit(ctx, store.AuditEvent{Time: now, Target: "t", OpID: fmt.Sprint(i)}); err != nil {
				t.Fatal(err)
			}
		}
		ev, err := st.ListAudit(ctx, store.AuditFilter{Target: "t", Limit: 5})
		if err != nil || len(ev) != 5 {
			t.Fatalf("%s: %d events, %v", name, len(ev), err)
		}
		for i, e := range ev {
			if e.OpID != fmt.Sprint(19-i) {
				t.Errorf("%s: position %d holds event %s", name, i, e.OpID)
			}
		}
	}
}
