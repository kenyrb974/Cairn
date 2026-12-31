package mongostore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The customer portal: portal_settings (one document, written by the
// console only), portal_accounts, portal_accesses, portal_invites and
// portal_tokens (hashes only). Nothing in them is ever deleted.
// portal_sessions holds who is signed in, until they leave. portal_pages
// holds the pages of extensions, drawn by the console and replaced each time,
// portal_notices what extensions tell the customers. The rights the portal needs on each collection are in deploy/mongo-portal.js.

// checkPortalSchema only reads. Without a schema version, no console of
// this version has prepared the database yet.
func (s *Store) checkPortalSchema(ctx context.Context) error {
	v, err := s.schemaVersion(ctx)
	switch {
	case err != nil:
		return fmt.Errorf("mongo schema version: %w", err)
	case v > len(migrations):
		return fmt.Errorf("%w (schema %d, this version knows %d)", ErrNewerSchema, v, len(migrations))
	case v < len(migrations):
		return errors.New("this database is not ready: start the console (cairn web) of this version once, then the portal")
	}
	return nil
}

func (s *Store) ensurePortalIndexes(ctx context.Context) error {
	unique := func(keys ...string) mongo.IndexModel {
		m := index(keys...)
		m.Options = options.Index().SetUnique(true)
		return m
	}
	identity := unique("identities.provider", "identities.subject")
	identity.Options.SetPartialFilterExpression(bson.D{{Key: "identities.subject", Value: bson.D{{Key: "$exists", Value: true}}}})
	for coll, idx := range map[string][]mongo.IndexModel{
		"portal_accounts": {unique("id"), unique("email"), identity},
		"portal_accesses": {unique("id"), index("account", "created_at"), index("customer", "created_at")},
		"portal_index":    {index("email")},
		"portal_invites":  {unique("id"), unique("hash"), index("customer", "created_at")},
		"portal_pages":    {unique("extension", "customer"), index("customer")},
		"portal_notices": {unique("id"), index("customer", "at"),
			{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)}},
		"portal_handovers": {unique("id"), unique("hash"), index("from", "created_at"), index("to", "created_at"), index("created_at")},
		"portal_entries": {unique("id"), index("state", "created_at"), index("customer", "state"),
			{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)}},
		"portal_events": {unique("id"), index("customer", "at"),
			{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)}},
		"portal_requests": {unique("id"), index("customer", "created_at"), index("state", "created_at")},
		"portal_sessions": {{Keys: by("account", 1)}, {Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)}},
		"portal_usage":    {unique("customer", "service"), {Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)}},
		"portal_tickets":  {unique("customer", "source"), {Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)}},
		"portal_tokens":   {unique("id"), unique("hash"), index("access", "created_at")},
	} {
		if _, err := s.db.Collection(coll).Indexes().CreateMany(ctx, idx); err != nil {
			return fmt.Errorf("mongo index %s: %w", coll, err)
		}
	}
	return nil
}

// --- what the portal knows of the inventory -----------------------------------

// portal_index is made from the last inventory, the hostnames attached by
// hand and the addresses of the panels. Whatever changes one of them makes it
// again. It holds one document per customer (customerDoc), all that the
// portal reads, and one of them all (wholeDoc), for the portals of before.
const (
	portalIndexID  = "latest"
	portalCustomer = "c:" // then the reference of the customer
)

type wholeDoc struct {
	Doc inventoryDoc `bson:",inline"`
	// Split: the documents of the customers were written too. An older
	// console replaces this one without it, and they no longer count.
	Split bool `bson:"split,omitempty"`
}

type customerDoc struct {
	ID    string       `bson:"_id"`
	Doc   inventoryDoc `bson:",inline"`
	Email string       `bson:"email,omitempty"` // tenant.EmailKey
}

// PublishPortal makes what the portal reads from the last inventory saved.
// Without an inventory there is nothing to do.
func (s *Store) PublishPortal(ctx context.Context) error {
	inv, err := s.LatestInventory(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.publishPortal(ctx, inv)
}

func (s *Store) publishPortal(ctx context.Context, inv *core.Inventory) error {
	if err := s.expireRequests(ctx, time.Now()); err != nil {
		return err
	}
	ix, err := s.newPortalIndex(ctx, inv)
	if err != nil {
		return err
	}
	if err := s.publishCustomers(ctx, inv.CollectedAt, ix.Split()); err != nil {
		return fmt.Errorf("customer portal: %w", err)
	}
	d, err := pack(inv.CollectedAt, ix)
	if err != nil {
		return err
	}
	// An older inventory never replaces a newer one: the filter then finds
	// nothing and the insert hits the document in place.
	_, err = s.db.Collection("portal_index").ReplaceOne(ctx, notNewer(portalIndexID, inv.CollectedAt),
		wholeDoc{Doc: d, Split: true}, options.Replace().SetUpsert(true))
	if err != nil && !mongo.IsDuplicateKeyError(err) {
		return fmt.Errorf("customer portal: %w", err)
	}
	return nil
}

func notNewer(id any, at time.Time) bson.D {
	return bson.D{{Key: "_id", Value: id}, {Key: "collected_at", Value: bson.D{{Key: "$lte", Value: at}}}}
}

// notOlder leaves out the customer who left, whom a console late by one
// inventory wrote again.
func notOlder(what bson.E, whole time.Time) bson.D {
	return bson.D{what, {Key: "collected_at", Value: bson.D{{Key: "$gte", Value: whole}}}}
}

func (s *Store) publishCustomers(ctx context.Context, at time.Time, parts []tenant.Part) error {
	index := s.db.Collection("portal_index")
	ids := []string{portalIndexID}
	var writes []mongo.WriteModel
	for _, p := range parts {
		d, err := pack(at, p.Index)
		if err != nil {
			return err
		}
		id := portalCustomer + p.Customer
		ids = append(ids, id)
		writes = append(writes, mongo.NewReplaceOneModel().SetFilter(notNewer(id, at)).SetUpsert(true).
			SetReplacement(customerDoc{ID: id, Doc: d, Email: p.Email}))
	}
	if len(writes) > 0 {
		// A duplicate key is a newer document in place, as above.
		if _, err := index.BulkWrite(ctx, writes, options.BulkWrite().SetOrdered(false)); err != nil && !onlyDuplicates(err) {
			return err
		}
	}
	// Customers who left, unless a newer inventory has them.
	_, err := index.DeleteMany(ctx, notNewer(bson.D{{Key: "$nin", Value: ids}}, at))
	return err
}

// PortalCustomer is what the portal knows of one customer, and nothing of
// the others: an empty index when the last inventory does not have them,
// store.ErrNotFound when there is none yet.
func (s *Store) PortalCustomer(ctx context.Context, customer string) (*tenant.Index, error) {
	split, at, err := s.portalSplit(ctx)
	if err != nil {
		return nil, err
	}
	if split {
		var d customerDoc
		err := s.db.Collection("portal_index").FindOne(ctx, notOlder(bson.E{Key: "_id", Value: portalCustomer + customer}, at)).Decode(&d)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return tenant.NewIndex(&core.Inventory{CollectedAt: at}, nil, nil), nil
		}
		if err != nil {
			return nil, err
		}
		var ix tenant.Index
		if err := d.Doc.unpack(&ix); !errors.Is(err, tenant.ErrFormat) {
			return &ix, err
		}
	}
	ix, err := s.wholePortalIndex(ctx)
	if err != nil {
		return nil, err
	}
	return ix.Of(customer), nil
}

// PortalCustomerByEmail finds the only customer, of all billing systems, with
// an address. "" when there is none or more than one.
func (s *Store) PortalCustomerByEmail(ctx context.Context, email string) (string, error) {
	key := tenant.EmailKey(email)
	if key == "" {
		return "", nil
	}
	split, at, err := s.portalSplit(ctx)
	if err != nil {
		return "", err
	}
	if !split {
		ix, err := s.wholePortalIndex(ctx)
		if err != nil {
			return "", err
		}
		return ix.CustomerByEmail(email), nil
	}
	cur, err := s.db.Collection("portal_index").Find(ctx, notOlder(bson.E{Key: "email", Value: key}, at), options.Find().SetLimit(2).SetProjection(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return "", err
	}
	var found []customerDoc
	if err := cur.All(ctx, &found); err != nil || len(found) != 1 {
		return "", err
	}
	return strings.TrimPrefix(found[0].ID, portalCustomer), nil
}

// portalSplit tells whether portal_index has a document per customer.
func (s *Store) portalSplit(ctx context.Context) (split bool, at time.Time, err error) {
	var d wholeDoc
	err = s.db.Collection("portal_index").FindOne(ctx, by("_id", portalIndexID),
		options.FindOne().SetProjection(bson.D{{Key: "split", Value: 1}, {Key: "collected_at", Value: 1}})).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) || hasCode(err, codeUnauthorized) {
		return false, at, nil
	}
	return d.Split, d.Doc.CollectedAt, err
}

// wholePortalIndex serves until a console of this version has started. The
// MongoDB account of a portal installed before portal_index existed may not
// read it, but may read the inventories: they serve until
// deploy/mongo-portal.js is run again.
func (s *Store) wholePortalIndex(ctx context.Context) (*tenant.Index, error) {
	var d inventoryDoc
	err := s.db.Collection("portal_index").FindOne(ctx, by("_id", portalIndexID)).Decode(&d)
	if err == nil {
		var ix tenant.Index
		if err = d.unpack(&ix); err == nil {
			return &ix, nil
		}
	}
	if !errors.Is(err, mongo.ErrNoDocuments) && !hasCode(err, codeUnauthorized) && !errors.Is(err, tenant.ErrFormat) {
		return nil, err
	}
	inv, err := s.LatestInventory(ctx)
	if hasCode(err, codeUnauthorized) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.newPortalIndex(ctx, inv)
}

func (s *Store) newPortalIndex(ctx context.Context, inv *core.Inventory) (*tenant.Index, error) {
	links, err := s.HostLinks(ctx)
	if err != nil {
		return nil, err
	}
	set, err := s.PortalSettings(ctx)
	if err != nil {
		return nil, err
	}
	return tenant.NewIndex(inv, store.ManualHosts(links), set.Panels), nil
}

func index(keys ...string) mongo.IndexModel {
	d := bson.D{}
	for _, k := range keys {
		d = append(d, bson.E{Key: k, Value: 1})
	}
	return mongo.IndexModel{Keys: d}
}

func by(key string, value any) bson.D { return bson.D{{Key: key, Value: value}} }

func one[T any](ctx context.Context, c *mongo.Collection, q bson.D) (T, error) {
	var v T
	err := c.FindOne(ctx, q).Decode(&v)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return v, store.ErrNotFound
	}
	return v, err
}

func many[T any](ctx context.Context, c *mongo.Collection, q bson.D) ([]T, error) {
	cur, err := c.Find(ctx, q, options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var out []T
	return out, cur.All(ctx, &out)
}

// update changes the record with an id, else store.ErrNotFound.
func update(ctx context.Context, c *mongo.Collection, id string, change bson.D) error {
	res, err := c.UpdateOne(ctx, by("id", id), change)
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) PortalSettings(ctx context.Context) (tenant.Settings, error) {
	v, err := one[tenant.Settings](ctx, s.db.Collection("portal_settings"), by("_id", "portal"))
	if errors.Is(err, store.ErrNotFound) {
		return tenant.Settings{}, nil
	}
	return v, err
}

func (s *Store) SavePortalSettings(ctx context.Context, v tenant.Settings) error {
	_, err := s.db.Collection("portal_settings").ReplaceOne(ctx, by("_id", "portal"), v, options.Replace().SetUpsert(true))
	if err != nil {
		return err
	}
	return s.PublishPortal(ctx)
}

// identityFilter finds an account by its external sign-in. Its index is
// partial: without the last condition, which adds nothing to the result,
// MongoDB does not see that it may use it, and reads every account.
func identityFilter(provider, subject string) bson.D {
	return bson.D{{Key: "identities", Value: by("$elemMatch", bson.D{{Key: "provider", Value: provider}, {Key: "subject", Value: subject}})},
		{Key: "identities.subject", Value: subject}}
}

func (s *Store) accounts() *mongo.Collection { return s.db.Collection("portal_accounts") }

func (s *Store) CreateClient(ctx context.Context, a tenant.Account) error {
	_, err := s.accounts().InsertOne(ctx, a)
	if !mongo.IsDuplicateKeyError(err) {
		return err
	}
	if _, err := s.ClientByEmail(ctx, a.Email); err == nil {
		return tenant.ErrEmailTaken
	}
	return tenant.ErrIdentityTaken
}

func (s *Store) ClientByID(ctx context.Context, id string) (tenant.Account, error) {
	return one[tenant.Account](ctx, s.accounts(), by("id", id))
}

func (s *Store) ClientByEmail(ctx context.Context, email string) (tenant.Account, error) {
	return one[tenant.Account](ctx, s.accounts(), by("email", email))
}

func (s *Store) ClientByIdentity(ctx context.Context, provider, subject string) (tenant.Account, error) {
	return one[tenant.Account](ctx, s.accounts(), identityFilter(provider, subject))
}

func (s *Store) SetClientPassword(ctx context.Context, id, hash string) error {
	return update(ctx, s.accounts(), id, by("$set", by("password_hash", hash)))
}

func (s *Store) SetClientTOTP(ctx context.Context, id, secret string, since *time.Time, recovery []string) error {
	if secret == "" {
		return update(ctx, s.accounts(), id, by("$unset", bson.D{{Key: "totp_secret", Value: ""}, {Key: "totp_since", Value: ""}, {Key: "totp_last_step", Value: ""}, {Key: "recovery_codes", Value: ""}}))
	}
	return update(ctx, s.accounts(), id, bson.D{
		{Key: "$set", Value: bson.D{{Key: "totp_secret", Value: secret}, {Key: "totp_since", Value: since}, {Key: "recovery_codes", Value: recovery}}},
		{Key: "$unset", Value: by("totp_last_step", "")},
	})
}

func (s *Store) SetClientRecoveryCodes(ctx context.Context, id string, recovery []string) error {
	return update(ctx, s.accounts(), id, by("$set", by("recovery_codes", recovery)))
}

// UseClientTOTPStep only moves forward, in one atomic update: of two
// sign-ins racing with the same code, one passes.
func (s *Store) UseClientTOTPStep(ctx context.Context, id string, step int64) (bool, error) {
	res, err := s.accounts().UpdateOne(ctx, bson.D{{Key: "id", Value: id}, {Key: "$or", Value: bson.A{
		by("totp_last_step", by("$exists", false)), by("totp_last_step", by("$lt", step)),
	}}}, by("$set", by("totp_last_step", step)))
	return err == nil && res.MatchedCount == 1, err
}

func (s *Store) UseClientRecoveryCode(ctx context.Context, id, hash string) (bool, error) {
	res, err := s.accounts().UpdateOne(ctx, bson.D{{Key: "id", Value: id}, {Key: "recovery_codes", Value: hash}}, by("$pull", by("recovery_codes", hash)))
	return err == nil && res.MatchedCount == 1, err
}

func (s *Store) AddClientIdentity(ctx context.Context, id string, i tenant.Identity) error {
	err := update(ctx, s.accounts(), id, by("$push", by("identities", i)))
	if mongo.IsDuplicateKeyError(err) {
		return tenant.ErrIdentityTaken
	}
	return err
}

func (s *Store) FollowClientIdentity(ctx context.Context, id, name, email string, i tenant.Identity) error {
	res, err := s.accounts().UpdateOne(ctx,
		bson.D{{Key: "id", Value: id}, {Key: "identities", Value: by("$elemMatch", bson.D{{Key: "provider", Value: i.Provider}, {Key: "subject", Value: i.Subject}})}},
		by("$set", bson.D{{Key: "name", Value: name}, {Key: "email", Value: email}, {Key: "identities.$.email", Value: i.Email}}))
	switch {
	case mongo.IsDuplicateKeyError(err):
		return tenant.ErrEmailTaken
	case err == nil && res.MatchedCount == 0:
		return store.ErrNotFound
	}
	return err
}

func (s *Store) CountLinked(ctx context.Context, provider string) (linked, only int, err error) {
	all, err := s.accounts().CountDocuments(ctx, by("identities.provider", provider))
	if err != nil {
		return 0, 0, err
	}
	alone, err := s.accounts().CountDocuments(ctx, bson.D{
		{Key: "identities.provider", Value: provider},
		{Key: "identities.1", Value: by("$exists", false)},
		{Key: "password_hash", Value: by("$in", bson.A{nil, ""})}, // nil: no such field
	})
	return int(all), int(alone), err
}

func (s *Store) RemoveClientIdentity(ctx context.Context, id, provider string) error {
	return update(ctx, s.accounts(), id, by("$pull", by("identities", by("provider", provider))))
}

func (s *Store) SetClientReadKeys(ctx context.Context, id string, keys []string) error {
	return update(ctx, s.accounts(), id, by("$set", by("read_keys", keys)))
}

func (s *Store) SetClientMail(ctx context.Context, id string, kinds []string, lang string, mailed []string) error {
	return update(ctx, s.accounts(), id, by("$set", bson.D{{Key: "mail_kinds", Value: kinds}, {Key: "mail_lang", Value: lang}, {Key: "mailed_keys", Value: mailed}}))
}

func (s *Store) SetClientMailed(ctx context.Context, id string, mailed []string) error {
	return update(ctx, s.accounts(), id, by("$set", by("mailed_keys", mailed)))
}

// AddClientLogin forgets the old ones, then adds: MongoDB does not do both to
// a list at once.
func (s *Store) AddClientLogin(ctx context.Context, id string, l tenant.Login) error {
	list, keep := "logins", tenant.MaxLogins
	if l.Refused {
		list, keep = "refused_logins", tenant.MaxRefused
	}
	old := by("$pull", by(list, by("at", by("$lt", l.At.Add(-tenant.LoginTTL)))))
	add := by("$push", by(list, bson.D{{Key: "$each", Value: bson.A{l}}, {Key: "$slice", Value: -keep}}))
	return errors.Join(update(ctx, s.accounts(), id, old), update(ctx, s.accounts(), id, add))
}

func (s *Store) ForgetClientLogins(ctx context.Context, before time.Time) error {
	old := by("at", by("$lt", before))
	for _, list := range []string{"logins", "refused_logins"} {
		if _, err := s.accounts().UpdateMany(ctx, by(list+".at", by("$lt", before)), by("$pull", by(list, old))); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) SetClientAlerts(ctx context.Context, id string, list []tenant.UsageAlert) error {
	return update(ctx, s.accounts(), id, by("$set", by("usage_alerts", list)))
}

func (s *Store) SetClientAlarms(ctx context.Context, id string, list []tenant.UsageAlarm) error {
	return update(ctx, s.accounts(), id, by("$set", by("usage_alarms", list)))
}

func (s *Store) ClientsToAlert(ctx context.Context) ([]tenant.Account, error) {
	return many[tenant.Account](ctx, s.accounts(), by("$or", bson.A{by("usage_alerts.0", by("$exists", true)), by("usage_alarms.0", by("$exists", true))}))
}

func (s *Store) ClientsToMail(ctx context.Context) ([]tenant.Account, error) {
	return many[tenant.Account](ctx, s.accounts(), by("mail_kinds.0", by("$exists", true)))
}

// SaveClientDevice takes the old one away, then adds: see AddClientLogin.
func (s *Store) SaveClientDevice(ctx context.Context, id string, d tenant.PushDevice) error {
	same := by("$or", bson.A{by("id", d.ID), by("sub.endpoint", d.Endpoint)})
	if err := update(ctx, s.accounts(), id, by("$pull", by("devices", same))); err != nil {
		return err
	}
	return update(ctx, s.accounts(), id, by("$push", by("devices", bson.D{{Key: "$each", Value: bson.A{d}}, {Key: "$slice", Value: -tenant.MaxDevices}})))
}

func (s *Store) RemoveClientDevice(ctx context.Context, id, device string) error {
	return update(ctx, s.accounts(), id, by("$pull", by("devices", by("id", device))))
}

func (s *Store) AddClientPasskey(ctx context.Context, id string, p tenant.Passkey) error {
	return update(ctx, s.accounts(), id, by("$push", by("passkeys", bson.D{{Key: "$each", Value: bson.A{p}}, {Key: "$slice", Value: -tenant.MaxPasskeys}})))
}

func (s *Store) UpdateClientPasskey(ctx context.Context, id string, p tenant.Passkey) error {
	res, err := s.accounts().UpdateOne(ctx, bson.D{{Key: "id", Value: id}, {Key: "passkeys.id", Value: p.ID}}, by("$set", by("passkeys.$", p)))
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) RemoveClientPasskey(ctx context.Context, id, passkey string) error {
	return update(ctx, s.accounts(), id, by("$pull", by("passkeys", by("id", passkey))))
}

func (s *Store) SetClientPushOff(ctx context.Context, id string, kinds []string) error {
	return update(ctx, s.accounts(), id, by("$set", by("push_off", kinds)))
}

func (s *Store) SetClientPushed(ctx context.Context, id string, keys []string) error {
	return update(ctx, s.accounts(), id, by("$set", by("pushed_keys", keys)))
}

func (s *Store) ClientsToPush(ctx context.Context) ([]tenant.Account, error) {
	return many[tenant.Account](ctx, s.accounts(), by("devices.0", by("$exists", true)))
}

func (s *Store) accesses() *mongo.Collection { return s.db.Collection("portal_accesses") }

func (s *Store) CreateClientAccess(ctx context.Context, a tenant.Access) error {
	_, err := s.accesses().InsertOne(ctx, a)
	return err
}

func (s *Store) ClientAccess(ctx context.Context, id string) (tenant.Access, error) {
	return one[tenant.Access](ctx, s.accesses(), by("id", id))
}

func (s *Store) AccessesOfClient(ctx context.Context, account string) ([]tenant.Access, error) {
	return many[tenant.Access](ctx, s.accesses(), by("account", account))
}

func (s *Store) AccessesToCustomer(ctx context.Context, customer string) ([]tenant.Access, error) {
	return many[tenant.Access](ctx, s.accesses(), by("customer", customer))
}

func (s *Store) RevokeClientAccess(ctx context.Context, id string, at time.Time) error {
	return closeOnce(ctx, s.accesses(), id, "revoked_at", at)
}

func (s *Store) SetClientAccessRights(ctx context.Context, id string, r tenant.Rights, until *time.Time) error {
	set := bson.D{{Key: "$set", Value: by("rights", r)}, {Key: "$unset", Value: by("expires_at", "")}}
	if until != nil {
		set = by("$set", bson.D{{Key: "rights", Value: r}, {Key: "expires_at", Value: *until}})
	}
	res, err := s.accesses().UpdateOne(ctx, bson.D{{Key: "id", Value: id}, {Key: "rights.owner", Value: false}, {Key: "revoked_at", Value: nil}}, set)
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return err
}

func (s *Store) CreateClientInvite(ctx context.Context, i tenant.Invite) error {
	_, err := s.db.Collection("portal_invites").InsertOne(ctx, i)
	return err
}

func (s *Store) ClientInviteByHash(ctx context.Context, hash string) (tenant.Invite, error) {
	return one[tenant.Invite](ctx, s.db.Collection("portal_invites"), by("hash", hash))
}

func (s *Store) InvitesToCustomer(ctx context.Context, customer string) ([]tenant.Invite, error) {
	return many[tenant.Invite](ctx, s.db.Collection("portal_invites"), by("customer", customer))
}

func (s *Store) CloseClientInvite(ctx context.Context, id string, at time.Time) (bool, error) {
	res, err := s.db.Collection("portal_invites").UpdateOne(ctx, open(id, "closed_at"), by("$set", by("closed_at", at)))
	if err != nil {
		return false, err
	}
	return res.MatchedCount == 1, nil
}

func (s *Store) CreateClientToken(ctx context.Context, t tenant.Token) error {
	_, err := s.db.Collection("portal_tokens").InsertOne(ctx, t)
	return err
}

func (s *Store) ClientTokenByHash(ctx context.Context, hash string) (tenant.Token, error) {
	return one[tenant.Token](ctx, s.db.Collection("portal_tokens"), by("hash", hash))
}

func (s *Store) TokensOfAccess(ctx context.Context, access string) ([]tenant.Token, error) {
	return many[tenant.Token](ctx, s.db.Collection("portal_tokens"), by("access", access))
}

func (s *Store) SetClientTokenUsed(ctx context.Context, id string, at time.Time) error {
	return update(ctx, s.db.Collection("portal_tokens"), id, by("$set", by("used_at", at)))
}

func (s *Store) RevokeClientToken(ctx context.Context, id string, at time.Time) error {
	return closeOnce(ctx, s.db.Collection("portal_tokens"), id, "revoked_at", at)
}

// open matches a record that was not closed yet.
func open(id, field string) bson.D {
	return bson.D{{Key: "id", Value: id}, {Key: field, Value: by("$exists", false)}}
}

// closeOnce sets a closing date and keeps the first one.
func closeOnce(ctx context.Context, c *mongo.Collection, id, field string, at time.Time) error {
	res, err := c.UpdateOne(ctx, open(id, field), by("$set", by(field, at)))
	if err != nil || res.MatchedCount == 1 {
		return err
	}
	_, err = one[bson.M](ctx, c, by("id", id))
	return err
}

func (s *Store) OwnedCustomers(ctx context.Context, now time.Time) ([]string, error) {
	var out []string
	err := s.accesses().Distinct(ctx, "customer", bson.D{{Key: "rights.owner", Value: true}, {Key: "revoked_at", Value: by("$exists", false)},
		{Key: "$or", Value: bson.A{by("expires_at", by("$exists", false)), by("expires_at", by("$gt", now))}}}).Decode(&out)
	return out, err
}

func (s *Store) SavePortalPage(ctx context.Context, p tenant.Page) error {
	_, err := s.db.Collection("portal_pages").ReplaceOne(ctx, bson.D{{Key: "extension", Value: p.Extension}, {Key: "customer", Value: p.Customer}}, p, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) PortalPages(ctx context.Context, customer string) ([]tenant.Page, error) {
	cur, err := s.db.Collection("portal_pages").Find(ctx, by("customer", customer), options.Find().SetSort(by("extension", 1)))
	if err != nil {
		return nil, err
	}
	var out []tenant.Page
	return out, cur.All(ctx, &out)
}

func (s *Store) AddPortalNotice(ctx context.Context, n tenant.Notice) (bool, error) {
	_, err := s.db.Collection("portal_notices").InsertOne(ctx, n)
	if mongo.IsDuplicateKeyError(err) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) PortalNotices(ctx context.Context, customer string) ([]tenant.Notice, error) {
	cur, err := s.db.Collection("portal_notices").Find(ctx, by("customer", customer), options.Find().SetSort(by("at", -1)).SetLimit(tenant.MaxNotices))
	if err != nil {
		return nil, err
	}
	var out []tenant.Notice
	return out, cur.All(ctx, &out)
}

func (s *Store) PrunePortalNotices(ctx context.Context, keep []string) error {
	if keep == nil {
		keep = []string{} // null is refused
	}
	_, err := s.db.Collection("portal_notices").DeleteMany(ctx, by("extension", by("$nin", keep)))
	return err
}

func (s *Store) SaveClientUsage(ctx context.Context, u tenant.Usage) error {
	_, err := s.db.Collection("portal_usage").ReplaceOne(ctx, bson.D{{Key: "customer", Value: u.Customer}, {Key: "service", Value: u.Service}}, u, options.Replace().SetUpsert(true))
	return err
}

func (s *Store) ClientUsage(ctx context.Context, customer string) ([]tenant.Usage, error) {
	cur, err := s.db.Collection("portal_usage").Find(ctx, by("customer", customer))
	if err != nil {
		return nil, err
	}
	var out []tenant.Usage
	return out, cur.All(ctx, &out)
}

func (s *Store) PrunePortalPages(ctx context.Context, keep []string, before time.Time) error {
	if keep == nil {
		keep = []string{} // null is refused
	}
	_, err := s.db.Collection("portal_pages").DeleteMany(ctx, by("$or", bson.A{by("extension", by("$nin", keep)), by("at", by("$lt", before))}))
	return err
}

func (s *Store) sessions() *mongo.Collection { return s.db.Collection("portal_sessions") }

func sessionErr(err error) error {
	if hasCode(err, codeUnauthorized) {
		return tenant.ErrNoSessions
	}
	return err
}

func (s *Store) CreateClientSession(ctx context.Context, v tenant.Session) error {
	_, err := s.sessions().InsertOne(ctx, v)
	return sessionErr(err)
}

func (s *Store) ClientSession(ctx context.Context, hash string) (tenant.Session, error) {
	v, err := one[tenant.Session](ctx, s.sessions(), by("_id", hash))
	return v, sessionErr(err)
}

func (s *Store) ClientSessions(ctx context.Context, account string) ([]tenant.Session, error) {
	list, err := many[tenant.Session](ctx, s.sessions(), by("account", account))
	return list, sessionErr(err)
}

func (s *Store) UpdateClientSession(ctx context.Context, v tenant.Session) error {
	res, err := s.sessions().ReplaceOne(ctx, by("_id", v.Hash), v)
	if err == nil && res.MatchedCount == 0 {
		return store.ErrNotFound
	}
	return sessionErr(err)
}

// EndClientSessions follows tenant.SessionEnd.Ends.
func (s *Store) EndClientSessions(ctx context.Context, e tenant.SessionEnd) error {
	var which bson.A
	if e.ProviderSession != "" {
		which = append(which, by("provider_session", e.ProviderSession))
	}
	if e.Account != "" {
		f := by("account", e.Account)
		if e.ProviderSession != "" {
			f = append(f, bson.E{Key: "provider_session", Value: by("$exists", false)})
		}
		which = append(which, f)
	}
	if e.Provider == "" || len(which) == 0 {
		return nil
	}
	_, err := s.sessions().DeleteMany(ctx, bson.D{{Key: "provider", Value: e.Provider}, {Key: "$or", Value: which}})
	return sessionErr(err)
}

func (s *Store) DeleteClientSession(ctx context.Context, hash string) error {
	_, err := s.sessions().DeleteOne(ctx, by("_id", hash))
	return sessionErr(err)
}
