package tenant

import (
	"errors"
	"time"
)

// Session is a customer signed in, kept so that they stay so when the
// portal restarts. The database holds the hash of what is in the cookie:
// reading it does not let anyone in.
type Session struct {
	Hash     string    `bson:"_id"`
	Account  string    `bson:"account"`
	Stamp    string    `bson:"stamp"`              // Account.Stamp when it was opened
	Access   string    `bson:"access,omitempty"`   // the customer being looked at, when there are several
	Provider string    `bson:"provider,omitempty"` // Provider.Key of the external sign-in that opened it, "" for a password
	Created  time.Time `bson:"created_at"`
	Seen     time.Time `bson:"seen_at"`
	Expires  time.Time `bson:"expires_at"` // MongoDB deletes it then
}

// ErrNoSessions: the database account of the portal has no right on the
// sessions, because deploy/mongo-portal.js was not run again since they
// are kept there.
var ErrNoSessions = errors.New("no right to keep the sessions of customers")
