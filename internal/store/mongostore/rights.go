package mongostore

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/kenyrb974/cairn/internal/store"
)

// appendOnly collections only grow: Cairn never changes a line of them.
// With the account of deploy/mongo-console.js MongoDB refuses it too, so
// that a flaw in Cairn cannot rewrite what happened.
var appendOnly = []string{"audit", "ledger"}

// changing are the actions that alter or lose what is written, or give the
// right to. An index can: with an expiry, it deletes.
var changing = []string{"update", "remove", "dropCollection", "createIndex", "collMod", "convertToCapped",
	"renameCollectionSameDB", "dropDatabase", "grantRole", "createRole"}

type privilege struct {
	Resource struct {
		DB          *string `bson:"db"`
		Collection  *string `bson:"collection"`
		AnyResource bool    `bson:"anyResource"`
	} `bson:"resource"`
	Actions []string `bson:"actions"`
}

func (p privilege) covers(db, coll, action string) bool {
	if !slices.Contains(p.Actions, action) && !slices.Contains(p.Actions, "anyAction") {
		return false
	}
	if p.Resource.AnyResource {
		return true
	}
	if p.Resource.DB == nil || p.Resource.Collection == nil { // the cluster
		return false
	}
	return (*p.Resource.DB == "" || *p.Resource.DB == db) && (*p.Resource.Collection == "" || *p.Resource.Collection == coll)
}

type privileges []privilege

func (l privileges) can(db, coll, action string) bool {
	return slices.ContainsFunc(l, func(p privilege) bool { return p.covers(db, coll, action) })
}

// AccountRights asks MongoDB what the account of this connection may do.
func (s *Store) AccountRights(ctx context.Context) (store.AccountRights, error) {
	var st struct {
		Auth struct {
			Users      []bson.Raw `bson:"authenticatedUsers"`
			Privileges privileges `bson:"authenticatedUserPrivileges"`
		} `bson:"authInfo"`
	}
	cmd := bson.D{{Key: "connectionStatus", Value: 1}, {Key: "showPrivileges", Value: true}}
	if err := s.db.RunCommand(ctx, cmd).Decode(&st); err != nil {
		return store.AccountRights{}, fmt.Errorf("mongo connectionStatus: %w", err)
	}
	if len(st.Auth.Users) == 0 {
		return store.AccountRights{Open: true, Clear: s.clear, Restore: true}, nil
	}
	r := rightsOf(st.Auth.Privileges, s.db.Name())
	r.Clear = s.clear
	// Rights mean nothing on a server that does not enforce them: reading
	// where the account has no right must fail.
	const elsewhere, nothing = "cairn_controle_acces", "rien"
	if !st.Auth.Privileges.can(elsewhere, nothing, "find") {
		err := s.client.Database(elsewhere).Collection(nothing).FindOne(ctx, bson.D{}).Err()
		if err == nil || errors.Is(err, mongo.ErrNoDocuments) {
			return store.AccountRights{Open: true, Clear: s.clear, Restore: true}, nil
		}
		if !hasCode(err, codeUnauthorized) {
			return store.AccountRights{}, err
		}
	}
	return r, nil
}

func rightsOf(list privileges, db string) store.AccountRights {
	r := store.AccountRights{AppendOnly: true, Restore: true}
	for _, coll := range slices.Concat(collections, notSaved, []string{"meta"}) {
		needed := []string{"find", "insert", "update", "remove", "createIndex"}
		if slices.Contains(appendOnly, coll) {
			needed = needed[:2]
			r.AppendOnly = r.AppendOnly && !slices.ContainsFunc(changing, func(a string) bool { return list.can(db, coll, a) })
		}
		for _, a := range needed {
			if !list.can(db, coll, a) {
				r.Missing = append(r.Missing, a+" on "+coll)
			}
		}
		r.Restore = r.Restore && list.can(db, coll, "dropCollection") && list.can(db, stagePrefix+coll, "renameCollectionSameDB")
	}
	return r
}

// ensureKept creates the indexes of an append-only collection. An account
// that may not finds them made: the script asks for a database that Cairn
// has already opened.
func (s *Store) ensureKept(ctx context.Context, coll string, models []mongo.IndexModel) error {
	idx := s.db.Collection(coll).Indexes()
	_, err := idx.CreateMany(ctx, models)
	if !hasCode(err, codeUnauthorized) {
		return err
	}
	have, listErr := idx.ListSpecifications(ctx)
	if listErr != nil {
		return err
	}
	for _, m := range models {
		keys, e := bson.Marshal(m.Keys)
		if e != nil {
			return e
		}
		if !slices.ContainsFunc(have, func(h mongo.IndexSpecification) bool { return sameKeys(h.KeysDocument, keys) }) {
			return err
		}
	}
	return nil
}

// sameKeys compares names and directions; MongoDB may give back a number in
// another type.
func sameKeys(a, b bson.Raw) bool {
	x, errX := a.Elements()
	y, errY := b.Elements()
	return errX == nil && errY == nil && slices.EqualFunc(x, y, func(i, j bson.RawElement) bool {
		m, okM := i.Value().AsInt64OK()
		n, okN := j.Value().AsInt64OK()
		return i.Key() == j.Key() && okM && okN && m == n
	})
}

// leavesClear tells whether the connection goes to another machine without
// TLS. A name without a dot is not judged: it is often a container next door.
func leavesClear(hosts []string, tls bool) bool {
	return !tls && slices.ContainsFunc(hosts, func(h string) bool {
		if strings.HasPrefix(h, "/") { // a socket
			return false
		}
		if name, _, err := net.SplitHostPort(h); err == nil {
			h = name
		}
		h = strings.Trim(h, "[]")
		if ip := net.ParseIP(h); ip != nil {
			return !ip.IsLoopback()
		}
		return strings.Contains(h, ".")
	})
}
