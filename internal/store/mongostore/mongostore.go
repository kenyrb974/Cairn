// Package mongostore is the MongoDB Store. It is the only package that
// imports the MongoDB driver.
//
// Collections: inventories (optional TTL), audit (append-only from Cairn's
// side: the code has no update or delete call on it), ledger, api_tokens
// (hashes only; revocation is the only update), users (PBKDF2 hashes;
// password change and disabling are the only updates), the status page
// (see status.go), the bills and unpaid invoices (see bills.go) and the
// network space (see network.go).
package mongostore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

type Store struct {
	client *mongo.Client
	db     *mongo.Database
}

// Options for Open.
type Options struct {
	URI            string
	Database       string
	InventoryTTL   time.Duration // 0 keeps inventories forever
	ConnectTimeout time.Duration
}

// Open connects, checks the server answers and ensures indexes.
func Open(ctx context.Context, o Options) (*Store, error) {
	if o.Database == "" {
		o.Database = "cairn"
	}
	if o.ConnectTimeout == 0 {
		o.ConnectTimeout = 10 * time.Second
	}
	client, err := mongo.Connect(options.Client().ApplyURI(o.URI).SetServerSelectionTimeout(o.ConnectTimeout))
	if err != nil {
		return nil, fmt.Errorf("mongo connect: %w", err)
	}
	s := &Store{client: client, db: client.Database(o.Database)}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(ctx)
		return nil, fmt.Errorf("mongo ping: %w", err)
	}
	err = s.ensureIndexes(ctx, o.InventoryTTL)
	if err == nil {
		err = s.ensureLedgerIndexes(ctx)
	}
	if err == nil {
		err = s.ensureTokenIndexes(ctx)
	}
	if err == nil {
		err = s.ensureUserIndexes(ctx)
	}
	if err == nil {
		err = s.ensureStatusIndexes(ctx)
	}
	if err == nil {
		err = s.ensureBillIndexes(ctx)
	}
	if err == nil {
		err = s.ensureBankIndexes(ctx)
	}
	if err == nil {
		err = s.ensureNetworkIndexes(ctx)
	}
	if err != nil {
		_ = client.Disconnect(ctx)
		return nil, err
	}
	return s, nil
}

func (s *Store) ensureIndexes(ctx context.Context, ttl time.Duration) error {
	invIdx := options.Index()
	if ttl > 0 {
		invIdx.SetExpireAfterSeconds(int32(ttl.Seconds()))
	}
	if _, err := s.db.Collection("inventories").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "collected_at", Value: -1}}, Options: invIdx,
	}); err != nil {
		return fmt.Errorf("mongo index inventories: %w", err)
	}
	if _, err := s.db.Collection("audit").Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "time", Value: -1}}},
		{Keys: bson.D{{Key: "target", Value: 1}, {Key: "time", Value: -1}}},
	}); err != nil {
		return fmt.Errorf("mongo index audit: %w", err)
	}
	return nil
}

// inventoryDoc stores the inventory as its JSON form, so the Go model
// stays free of bson tags. collected_at is duplicated for indexing.
type inventoryDoc struct {
	CollectedAt time.Time `bson:"collected_at"`
	JSON        string    `bson:"json"`
}

func (s *Store) SaveInventory(ctx context.Context, inv *core.Inventory) error {
	raw, err := json.Marshal(inv)
	if err != nil {
		return err
	}
	_, err = s.db.Collection("inventories").InsertOne(ctx, inventoryDoc{CollectedAt: inv.CollectedAt, JSON: string(raw)})
	return err
}

func (s *Store) LatestInventory(ctx context.Context) (*core.Inventory, error) {
	var d inventoryDoc
	err := s.db.Collection("inventories").
		FindOne(ctx, bson.D{}, options.FindOne().SetSort(bson.D{{Key: "collected_at", Value: -1}})).
		Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var inv core.Inventory
	if err := json.Unmarshal([]byte(d.JSON), &inv); err != nil {
		return nil, err
	}
	return &inv, nil
}

func (s *Store) AppendAudit(ctx context.Context, e store.AuditEvent) error {
	_, err := s.db.Collection("audit").InsertOne(ctx, e)
	return err
}

func (s *Store) ListAudit(ctx context.Context, f store.AuditFilter) ([]store.AuditEvent, error) {
	q := bson.D{}
	if f.Target != "" {
		q = append(q, bson.E{Key: "target", Value: f.Target})
	}
	if !f.Since.IsZero() {
		q = append(q, bson.E{Key: "time", Value: bson.D{{Key: "$gte", Value: f.Since}}})
	}
	opt := options.Find().SetSort(bson.D{{Key: "time", Value: -1}})
	if f.Limit > 0 {
		opt.SetLimit(int64(f.Limit))
	}
	cur, err := s.db.Collection("audit").Find(ctx, q, opt)
	if err != nil {
		return nil, err
	}
	var out []store.AuditEvent
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) Close(ctx context.Context) error { return s.client.Disconnect(ctx) }
