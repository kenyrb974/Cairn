package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/netguard"
)

// NetNode is the right of one node to read its own plan, and what its guard
// (package netguard) said last. Its token opens nothing else.
type NetNode struct {
	ID        string         `bson:"id"` // public part of the token
	Node      core.SourceRef `bson:"node"`
	Name      string         `bson:"name"`
	Hash      string         `bson:"hash"`
	CreatedAt time.Time      `bson:"created_at"`
	CreatedBy string         `bson:"created_by"`
	RevokedAt *time.Time     `bson:"revoked_at,omitempty"`

	SeenAt time.Time       `bson:"seen_at,omitempty"`
	Report netguard.Report `bson:"report,omitempty"`
}

func (n NetNode) Matches(secret string) bool { return matches(secret, n.Hash) }

// NetLink is a wish: this server may open connections to that port of that
// one. Whether it holds is looked at each time a node asks: a server may have
// changed node, or customer, since.
type NetLink struct {
	ID        string         `bson:"id"`
	From      core.SourceRef `bson:"from"`
	To        core.SourceRef `bson:"to"`
	Port      uint16         `bson:"port"` // inside the container
	Protocol  string         `bson:"protocol"`
	CreatedAt time.Time      `bson:"created_at"`
	CreatedBy string         `bson:"created_by"`
	// Extension asked for it, "" for a person. The link needs its permission.
	Extension string `bson:"extension,omitempty"`
}

// Key is the same for two links that open the same thing, for the same one.
func (l NetLink) Key() string {
	k := netguard.Link{From: l.From.String(), To: l.To.String(), Port: l.Port, Protocol: l.Protocol}.String()
	if l.Extension != "" {
		k += " extension:" + l.Extension
	}
	return k
}

var (
	ErrNetNodeExists = errors.New("this node already has a guard")
	ErrNetLinkExists = errors.New("this link already exists")
)

// NetguardStore keeps the guards, revoked and never deleted, and the links.
type NetguardStore interface {
	CreateNetNode(ctx context.Context, n NetNode) error                                  // ErrNetNodeExists
	NetNodeByID(ctx context.Context, id string) (NetNode, error)                         // ErrNotFound
	NetNodes(ctx context.Context) ([]NetNode, error)                                     // not revoked, by name
	RevokeNetNode(ctx context.Context, id string, at time.Time) error                    // ErrNotFound
	SaveNetReport(ctx context.Context, id string, r netguard.Report, at time.Time) error // ErrNotFound once revoked

	CreateNetLink(ctx context.Context, l NetLink) error // ErrNetLinkExists
	NetLinks(ctx context.Context) ([]NetLink, error)    // the oldest first
	DeleteNetLink(ctx context.Context, id string) error // ErrNotFound
}

const netNodePrefix = "cairnn_"

// NewNetNode returns the token to show once, and the record to store.
func NewNetNode(node core.SourceRef, name, by string, now time.Time) (string, NetNode, error) {
	id, secret, err := newSecret()
	if err != nil {
		return "", NetNode{}, err
	}
	return netNodePrefix + id + "_" + secret, NetNode{ID: id, Node: node, Name: name, Hash: hashSecret(secret),
		CreatedAt: now.UTC().Truncate(time.Millisecond), CreatedBy: by}, nil
}

// ParseNetNodeToken splits a presented token into its id and secret.
func ParseNetNodeToken(raw string) (id, secret string, ok bool) {
	return parseToken(raw, netNodePrefix)
}

func NewNetLink(from, to core.SourceRef, port uint16, protocol, by string, now time.Time) NetLink {
	b := make([]byte, 8)
	rand.Read(b)
	return NetLink{ID: hex.EncodeToString(b), From: from, To: to, Port: port, Protocol: protocol, CreatedAt: now.UTC().Truncate(time.Millisecond), CreatedBy: by}
}
