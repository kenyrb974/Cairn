package store

import (
	"context"
	"time"
)

// Kinds of Expiry.
const (
	ExpiryDomain      = "domain"
	ExpiryCertificate = "certificate"
)

// Expiry is a domain name or a certificate that is watched, with the last
// date that was read (see package expiry).
type Expiry struct {
	Key  string `json:"key" bson:"key"` // unique: kind:name, or kind:name:port
	Kind string `json:"kind" bson:"kind"`
	Name string `json:"name" bson:"name"`
	Port int    `json:"port,omitempty" bson:"port,omitempty"` // certificates
	// Asked: typed by an administrator. Expected: something is known to
	// answer there, so silence is worth a word (typed names, panel nodes).
	Asked    bool `json:"asked" bson:"asked"`
	Expected bool `json:"expected" bson:"expected"`
	// Edge: the certificate seen is that of Cloudflare's proxy.
	Edge bool `json:"edge,omitempty" bson:"edge,omitempty"`

	Expires time.Time `json:"expires,omitzero" bson:"expires"` // last date read; zero: never
	From    time.Time `json:"from,omitzero" bson:"from"`       // certificates: start of validity
	Typed   time.Time `json:"typed,omitzero" bson:"typed"`     // date typed by an administrator
	ReadAt  time.Time `json:"read_at,omitzero" bson:"read_at"`
	TriedAt time.Time `json:"tried_at,omitzero" bson:"tried_at"`
	// Reason is why the last reading failed ("" when it did not) and
	// Failures how many failed in a row.
	Reason   string `json:"reason,omitempty" bson:"reason,omitempty"`
	Failures int    `json:"failures,omitempty" bson:"failures,omitempty"`
	Flag     string `json:"flag,omitempty" bson:"flag,omitempty"` // a remark on the reading

	// What was already sent, so that a restart sends nothing twice.
	Warned     string `json:"-" bson:"warned,omitempty"`
	FailWarned bool   `json:"-" bson:"fail_warned,omitempty"`
}

// ExpiryStore keeps the expiry dates that were read.
type ExpiryStore interface {
	Expiries(ctx context.Context) ([]Expiry, error) // sorted by key
	// SaveExpiries makes list the whole content.
	SaveExpiries(ctx context.Context, list []Expiry) error
}
