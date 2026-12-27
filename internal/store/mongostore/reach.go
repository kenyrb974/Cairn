package mongostore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// portalRights is what the MongoDB account of the portal needs, the same as
// in deploy/mongo-portal.js (a test compares them).
var portalRights = map[string][]string{
	"portal_index":     {"find"},
	"status_page":      {"find"},
	"status_notices":   {"find"},
	"portal_settings":  {"find"},
	"portal_pages":     {"find"},
	"portal_notices":   {"find"},
	"portal_usage":     {"find"},
	"portal_tickets":   {"find"},
	"meta":             {"find"},
	"audit":            {"insert"},
	"portal_accounts":  {"find", "insert", "update"},
	"portal_accesses":  {"find", "insert", "update"},
	"portal_invites":   {"find", "insert", "update"},
	"portal_tokens":    {"find", "insert", "update"},
	"portal_entries":   {"find", "insert"},
	"portal_events":    {"find", "insert"},
	"portal_requests":  {"find", "insert", "update"},
	"portal_handovers": {"find", "insert", "update"},
	"portal_sessions":  {"find", "insert", "update", "remove"},
}

// Reach is what the MongoDB account in use may do beyond the needs of the
// customer portal.
type Reach struct {
	Open  bool     // MongoDB asks for no password
	Extra []string // "find on ledger"; one per place, the first ones
	// Inventories: only the inventories, as the accounts made before
	// portal_index existed.
	Inventories bool
	Missing     []string // "find on portal_usage": the account is older than this version
}

const reachShown = 3

// PortalReach asks MongoDB what the account of this connection may do.
func (s *Store) PortalReach(ctx context.Context) (Reach, error) {
	r, err := s.accountReach(ctx)
	if err != nil || r.Open || len(r.Extra) > 0 {
		return r, err
	}
	// Rights mean nothing on a server that does not enforce them: reading
	// the accounts of the console must fail.
	err = s.db.Collection("users").FindOne(ctx, bson.D{}, options.FindOne().SetProjection(bson.D{{Key: "_id", Value: 1}})).Err()
	if err == nil || errors.Is(err, mongo.ErrNoDocuments) {
		return Reach{Open: true}, nil
	}
	if !hasCode(err, codeUnauthorized) {
		return r, err
	}
	return r, nil
}

func (s *Store) accountReach(ctx context.Context) (Reach, error) {
	var st struct {
		Auth struct {
			Users []struct {
				User string `bson:"user"`
			} `bson:"authenticatedUsers"`
			Privileges privileges `bson:"authenticatedUserPrivileges"`
		} `bson:"authInfo"`
	}
	cmd := bson.D{{Key: "connectionStatus", Value: 1}, {Key: "showPrivileges", Value: true}}
	if err := s.db.RunCommand(ctx, cmd).Decode(&st); err != nil {
		return Reach{}, fmt.Errorf("mongo connectionStatus: %w", err)
	}
	if len(st.Auth.Users) == 0 {
		return Reach{Open: true}, nil
	}
	var r Reach
	for coll, actions := range portalRights {
		for _, a := range actions {
			if !st.Auth.Privileges.can(s.db.Name(), coll, a) {
				r.Missing = append(r.Missing, a+" on "+coll)
			}
		}
	}
	slices.Sort(r.Missing)
	rank := map[string]int{} // by place, the widest first
	for _, p := range st.Auth.Privileges {
		where, needed, wide := "the whole server", []string(nil), 0
		if p.Resource.DB != nil && p.Resource.Collection != nil {
			db, coll := *p.Resource.DB, *p.Resource.Collection
			ours := db == s.db.Name() || db == ""
			wide = 3
			if ours {
				wide = 2
			}
			switch {
			case db == "" && coll == "":
				where, wide = "every database", 0
			case coll == "":
				where, wide = fmt.Sprintf("every collection of %q", db), wide-1
			case ours && strings.HasPrefix(coll, "portal_") && !slices.Contains(collections, coll) && !slices.Contains(notSaved, coll):
				// Of a newer version of the portal, before a rollback: this
				// one keeps nothing there.
				continue
			case ours:
				where, needed = coll, portalRights[coll]
			default:
				where = db + "." + coll
			}
		}
		extra := slices.DeleteFunc(slices.Clone(p.Actions), func(a string) bool { return slices.Contains(needed, a) })
		if where == "inventories" && slices.Equal(extra, []string{"find"}) {
			r.Inventories = true
			continue
		}
		if _, seen := rank[where]; seen || len(extra) == 0 {
			continue
		}
		if slices.Contains(extra, "find") { // says the most
			extra[0] = "find"
		}
		what := extra[0] + " on " + where
		rank[where], rank[what] = wide, wide
		r.Extra = append(r.Extra, what)
	}
	slices.SortStableFunc(r.Extra, func(a, b string) int { return rank[a] - rank[b] })
	r.Extra = r.Extra[:min(len(r.Extra), reachShown)]
	return r, nil
}
