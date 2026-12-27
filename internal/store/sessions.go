package store

import (
	"context"
	"time"
)

// ConsoleSession is a member of the team signed in, kept so that a restart,
// or another Cairn that takes over, does not sign them out. It holds hashes
// only: reading the database does not let anyone in.
type ConsoleSession struct {
	Hash  string `bson:"_id"` // of what is in the cookie
	User  string `bson:"user"`
	Stamp string `bson:"stamp"` // hash of User.SessionStamp when it was opened

	// Provider that opened it, empty for a password.
	Issuer          string `bson:"issuer,omitempty"`
	Subject         string `bson:"subject,omitempty"`
	ProviderSession string `bson:"provider_session,omitempty"`

	Created time.Time `bson:"created_at"`
	Seen    time.Time `bson:"seen_at"`
	Expires time.Time `bson:"expires_at"` // MongoDB deletes it then
}

// ConsoleSessionStore keeps the sessions of the console.
type ConsoleSessionStore interface {
	CreateConsoleSession(ctx context.Context, s ConsoleSession) error
	ConsoleSession(ctx context.Context, hash string) (ConsoleSession, error) // ErrNotFound
	// ConsoleSessionSeen changes the dates of an open session: ErrNotFound
	// when it was closed meanwhile, never opened again.
	ConsoleSessionSeen(ctx context.Context, hash string, seen, expires time.Time) error
	ConsoleSessionsFrom(ctx context.Context, issuer string) ([]ConsoleSession, error)
	EndConsoleSession(ctx context.Context, hash string) error
	EndConsoleSessionsOf(ctx context.Context, user string) error
}
