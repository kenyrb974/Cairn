package store

import (
	"context"
	"errors"
	"time"

	"github.com/kenyrb974/cairn/internal/agent"
	"github.com/kenyrb974/cairn/internal/core"
)

// Agent is the right of one machine to send its own figures, and what it
// sent last. Its token opens nothing else.
type Agent struct {
	ID        string         `bson:"id"` // public part of the token
	Machine   core.SourceRef `bson:"machine"`
	Kind      string         `bson:"kind"` // of core.Usage: node, vm, ct
	Name      string         `bson:"name"` // of the machine when it was added
	Hash      string         `bson:"hash"`
	CreatedAt time.Time      `bson:"created_at"`
	CreatedBy string         `bson:"created_by"`
	RevokedAt *time.Time     `bson:"revoked_at,omitempty"`

	SeenAt time.Time    `bson:"seen_at,omitempty"` // when the last report came, zero before the first
	Report agent.Report `bson:"report,omitempty"`
}

func (a Agent) Matches(secret string) bool { return matches(secret, a.Hash) }

var ErrAgentExists = errors.New("this machine already has an agent")

// AgentStore keeps the agents. Revoked, never deleted, like the API tokens.
type AgentStore interface {
	// CreateAgent answers ErrAgentExists when the machine has one that is
	// not revoked.
	CreateAgent(ctx context.Context, a Agent) error
	AgentByID(ctx context.Context, id string) (Agent, error) // ErrNotFound
	// Agents gives those that are not revoked, by name.
	Agents(ctx context.Context) ([]Agent, error)
	// RevokeAgent answers ErrNotFound for one unknown or already revoked.
	RevokeAgent(ctx context.Context, id string, at time.Time) error
	// SaveReport keeps the last report only. ErrNotFound once revoked.
	SaveReport(ctx context.Context, id string, r agent.Report, at time.Time) error
}

// agentPrefix differs from the one of the API tokens: neither is ever taken
// for the other.
const agentPrefix = "cairna_"

// NewAgent returns the token to show once, and the record to store.
func NewAgent(machine core.SourceRef, kind, name, by string, now time.Time) (string, Agent, error) {
	id, secret, err := newSecret()
	if err != nil {
		return "", Agent{}, err
	}
	return agentPrefix + id + "_" + secret, Agent{ID: id, Machine: machine, Kind: kind, Name: name, Hash: hashSecret(secret),
		CreatedAt: now.UTC().Truncate(time.Millisecond), CreatedBy: by}, nil
}

// ParseAgentToken splits a presented token into its id and secret.
func ParseAgentToken(raw string) (id, secret string, ok bool) { return parseToken(raw, agentPrefix) }
