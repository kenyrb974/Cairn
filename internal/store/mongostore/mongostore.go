// Package mongostore is the MongoDB Store. It is the only package that
// imports the MongoDB driver.
//
// Collections: inventories (optional TTL), audit (append-only from Cairn's
// side: the code has no update or delete call on it), ledger, api_tokens
// (hashes only; revocation is the only update), users (PBKDF2 hashes;
// password change and disabling are the only updates), the status page
// (see status.go), the bills and unpaid invoices (see bills.go), the
// network space (see network.go), the console settings (see settings.go),
// the customer portal (see portal.go), the extensions (see extensions.go), the
// use of the assistant (see aiuse.go), the long works (see jobs.go), the monthly marks of the growth page
// (see growth.go) and meta (schema version, see schema.go, and marks, see
// selfbackup.go).
package mongostore

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/writeconcern"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

type Store struct {
	client *mongo.Client
	db     database
	clear  bool // see leavesClear

	inventory inventoryCache
	ledger    ledgerCache
}

// database gives the collections of Cairn. With a prefix, it is a second,
// complete Cairn in the same database: see trial.go.
type database struct {
	*mongo.Database
	prefix string
}

func (d database) Collection(name string) *mongo.Collection {
	return d.Database.Collection(d.prefix + name)
}

// Options for Open.
type Options struct {
	URI            string
	Database       string
	InventoryTTL   time.Duration // 0 keeps inventories forever
	ConnectTimeout time.Duration
	// Portal opens the database for the customer portal, whose MongoDB user
	// has narrow rights (deploy/mongo-portal.js): nothing is migrated or
	// indexed, the console does it.
	Portal bool
	// Restoring opens a database whose restore is not finished.
	Restoring bool
}

// ErrAccountRights: the MongoDB account was made for an older version.
var ErrAccountRights = errors.New("le compte MongoDB n'a pas tous les droits de cette version : relance deploy/mongo-console.js, voir docs/MONGODB.md")

// firstTry is short: asking again costs nothing.
const firstTry = 2 * time.Second

// firstPing waits for the server. The driver (2.11) may miss its answer when
// it comes just as the first operation starts to wait for it, and then waits
// ten seconds for the next one. A second try sees what is already known.
func firstPing(ctx context.Context, client *mongo.Client, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	try, stop := context.WithTimeout(ctx, firstTry)
	defer stop()
	if err := client.Ping(try, nil); err == nil || try.Err() == nil {
		return err
	}
	return client.Ping(ctx, nil)
}

// clientOptions asks MongoDB to answer a write once it is on the disk. It
// otherwise answers up to a tenth of a second before: a power cut would then
// lose a line of the ledger, or the trace of an action that took place. How
// many servers must have it stays the choice of the cluster or of the URI.
func clientOptions(o Options) *options.ClientOptions {
	c := options.Client().ApplyURI(o.URI).SetServerSelectionTimeout(o.ConnectTimeout)
	var wc writeconcern.WriteConcern
	if c.WriteConcern != nil {
		wc = *c.WriteConcern
	}
	if wc.Journal == nil && wc.Acknowledged() {
		on := true
		wc.Journal = &on
		c.SetWriteConcern(&wc)
	}
	return c
}

// Open connects, checks the server answers and ensures indexes.
func Open(ctx context.Context, o Options) (*Store, error) {
	if o.Database == "" {
		o.Database = "cairn"
	}
	if o.ConnectTimeout == 0 {
		o.ConnectTimeout = 10 * time.Second
	}
	co := clientOptions(o)
	client, err := mongo.Connect(co)
	if err != nil {
		return nil, fmt.Errorf("mongo connect: %w", err)
	}
	s := &Store{client: client, db: database{Database: client.Database(o.Database)}, clear: leavesClear(co.Hosts, co.TLSConfig != nil)}
	if err := firstPing(ctx, client, o.ConnectTimeout); err != nil {
		_ = client.Disconnect(ctx)
		return nil, fmt.Errorf("mongo ping: %w", err)
	}
	if !o.Restoring {
		if err := s.checkRestored(ctx); err != nil {
			_ = client.Disconnect(ctx)
			return nil, err
		}
	}
	if o.Portal {
		if err := s.checkPortalSchema(ctx); err != nil {
			_ = client.Disconnect(ctx)
			return nil, err
		}
		return s, nil
	}
	err = s.prepare(ctx, o.InventoryTTL)
	if o.Restoring && errors.Is(err, ErrNewerSchema) {
		return s, nil // going back to this version: the backup replaces it all
	}
	if err != nil {
		_ = client.Disconnect(ctx)
		if hasCode(err, codeUnauthorized) {
			return nil, fmt.Errorf("%w: %w", ErrAccountRights, err)
		}
		return nil, err
	}
	return s, nil
}

// prepare brings the database to this version: migrations, then indexes.
func (s *Store) prepare(ctx context.Context, ttl time.Duration) error {
	err := s.migrate(ctx)
	if err == nil {
		err = s.ensureIndexes(ctx, ttl)
	}
	if err == nil {
		err = s.ensureLedgerIndexes(ctx)
	}
	if err == nil {
		err = s.ensureTokenIndexes(ctx)
	}
	if err == nil {
		err = s.ensureAgentIndexes(ctx)
	}
	if err == nil {
		err = s.ensureNetguardIndexes(ctx)
	}
	if err == nil {
		err = s.ensureUserIndexes(ctx)
	}
	if err == nil {
		err = s.ensureStatusIndexes(ctx)
	}
	if err == nil {
		err = s.ensureSLAIndexes(ctx)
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
	if err == nil {
		err = s.ensurePortalIndexes(ctx)
	}
	if err == nil {
		err = s.ensureSettingsIndexes(ctx)
	}
	if err == nil {
		err = s.ensureExtensionIndexes(ctx)
	}
	if err == nil {
		err = s.ensureExpiryIndexes(ctx)
	}
	if err == nil {
		err = s.ensureAutomationIndexes(ctx)
	}
	if err == nil {
		err = s.ensureGrowthIndexes(ctx)
	}
	if err == nil {
		err = s.ensureRoomIndexes(ctx)
	}
	if err == nil {
		err = s.ensureMetricsIndexes(ctx)
	}
	if err == nil {
		err = s.ensureAIUseIndexes(ctx)
	}
	if err == nil {
		err = s.ensureJobIndexes(ctx)
	}
	if err == nil {
		err = s.ensureTransferIndexes(ctx)
	}
	if err == nil {
		err = s.ensureExportIndexes(ctx)
	}
	if err == nil {
		err = s.ensureRunbookIndexes(ctx)
	}
	if err == nil {
		err = s.ensureRestoreTestIndexes(ctx)
	}
	if err == nil {
		err = s.ensureSessionIndexes(ctx)
	}
	return err
}

func (s *Store) ensureIndexes(ctx context.Context, ttl time.Duration) error {
	invIdx := options.Index()
	if ttl > 0 {
		invIdx.SetExpireAfterSeconds(int32(ttl.Seconds()))
	}
	model := mongo.IndexModel{Keys: bson.D{{Key: "collected_at", Value: -1}}, Options: invIdx}
	idx := s.db.Collection("inventories").Indexes()
	_, err := idx.CreateOne(ctx, model)
	if hasCode(err, codeIndexOptionsConflict) { // inventory_ttl was changed
		if err = idx.DropOne(ctx, "collected_at_-1"); err == nil || hasCode(err, codeIndexNotFound) {
			_, err = idx.CreateOne(ctx, model)
		}
	}
	if err == nil { // every page asks for the last one: see latestInventory
		_, err = idx.CreateOne(ctx, mongo.IndexModel{Keys: newestFirst})
	}
	if err != nil {
		return fmt.Errorf("mongo index inventories: %w", err)
	}
	if err := s.ensureKept(ctx, "audit", []mongo.IndexModel{
		{Keys: bson.D{{Key: "time", Value: -1}, {Key: "_id", Value: -1}}},
		{Keys: bson.D{{Key: "target", Value: 1}, {Key: "time", Value: -1}, {Key: "_id", Value: -1}}},
	}); err != nil {
		return fmt.Errorf("mongo index audit: %w", err)
	}
	return nil
}

// MongoDB error codes.
const (
	codeUnauthorized         = 13
	codeNamespaceNotFound    = 26
	codeIndexNotFound        = 27
	codeIndexOptionsConflict = 85
)

func hasCode(err error, code int) bool {
	var se mongo.ServerError
	return errors.As(err, &se) && se.HasErrorCode(code)
}

// inventoryDoc stores the inventory as its JSON form, so the Go model
// stays free of bson tags. collected_at is duplicated for indexing. A
// large inventory is compressed (GZ instead of JSON): MongoDB refuses
// documents above 16 MB.
type inventoryDoc struct {
	CollectedAt time.Time `bson:"collected_at"`
	JSON        string    `bson:"json,omitempty"`
	GZ          []byte    `bson:"gz,omitempty"`
}

// compressAbove leaves the inventories of most installations as plain
// JSON, readable by earlier versions too.
const compressAbove = 8 << 20

func (s *Store) SaveInventory(ctx context.Context, inv *core.Inventory) error {
	d, err := pack(inv.CollectedAt, inv)
	if err != nil {
		return err
	}
	if _, err := s.db.Collection("inventories").InsertOne(ctx, d); err != nil {
		return err
	}
	return s.publishPortal(ctx, inv)
}

func pack(at time.Time, v any) (inventoryDoc, error) {
	d := inventoryDoc{CollectedAt: at}
	raw, err := json.Marshal(v)
	if err != nil {
		return d, err
	}
	if len(raw) <= compressAbove {
		d.JSON = string(raw)
		return d, nil
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return d, err
	}
	if err := zw.Close(); err != nil {
		return d, err
	}
	d.GZ = buf.Bytes()
	return d, nil
}

func (d inventoryDoc) inventory() (*core.Inventory, error) {
	var inv core.Inventory
	return &inv, d.unpack(&inv)
}

func (d inventoryDoc) unpack(v any) error {
	r := io.Reader(strings.NewReader(d.JSON))
	if len(d.GZ) > 0 {
		zr, err := gzip.NewReader(bytes.NewReader(d.GZ))
		if err != nil {
			return fmt.Errorf("stored inventory: %w", err)
		}
		r = zr
	}
	raw, err := io.ReadAll(r) // to the end: gzip checks its checksum there
	if err != nil {
		return fmt.Errorf("stored inventory: %w", err)
	}
	return json.Unmarshal(raw, v)
}

// LatestInventory shares what it returns with the other readers (see
// cache.go): never change an element of its lists.
func (s *Store) LatestInventory(ctx context.Context) (*core.Inventory, error) {
	return s.latestInventory(ctx)
}

func (s *Store) AppendAudit(ctx context.Context, e store.AuditEvent) error {
	_, err := s.db.Collection("audit").InsertOne(ctx, e)
	return err
}

func (s *Store) ListAudit(ctx context.Context, f store.AuditFilter) ([]store.AuditEvent, error) {
	q := bson.D{}
	if f.Actor != "" {
		q = append(q, bson.E{Key: "actor", Value: f.Actor})
	}
	if f.Target != "" {
		q = append(q, bson.E{Key: "target", Value: f.Target})
	}
	if f.Step != "" {
		q = append(q, bson.E{Key: "step", Value: f.Step})
	}
	when := bson.D{}
	if !f.Since.IsZero() {
		when = append(when, bson.E{Key: "$gte", Value: f.Since})
	}
	if !f.Until.IsZero() {
		when = append(when, bson.E{Key: "$lte", Value: f.Until})
	}
	if len(when) > 0 {
		q = append(q, bson.E{Key: "time", Value: when})
	}
	// Times are kept to the millisecond: _id, which grows, orders the
	// events of the same instant.
	opt := options.Find().SetSort(bson.D{{Key: "time", Value: -1}, {Key: "_id", Value: -1}})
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

// Ping reports whether the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.client.Ping(ctx, nil) }

func (s *Store) Close(ctx context.Context) error { return s.client.Disconnect(ctx) }
