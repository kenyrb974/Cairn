package store

import (
	"context"
	"time"
)

// Actions an extension may propose. The names are part of the protocol.
const (
	ProposeSuspend   = "service.suspend"
	ProposeUnsuspend = "service.unsuspend"
	ProposeRestart   = "server.restart"
)

const (
	ProposalOpen    = "open"
	ProposalRefused = "refused"
	ProposalDone    = "done"
	ProposalFailed  = "failed"  // approved, then the action did not succeed
	ProposalExpired = "expired" // never stored, see Now
)

// Proposal is an action an extension asks for. It changes nothing by
// itself: a person approves it by running the action, with their own rights.
type Proposal struct {
	ID        string     `json:"id" bson:"_id"`
	Extension string     `json:"extension" bson:"extension"`
	Action    string     `json:"action" bson:"action"`
	Target    string     `json:"target" bson:"target"` // reference of the service or of the server
	Reason    string     `json:"reason" bson:"reason"` // written by the extension: never trusted
	State     string     `json:"state" bson:"state"`
	CreatedAt time.Time  `json:"created_at" bson:"created_at"`
	ExpiresAt time.Time  `json:"expires_at" bson:"expires_at"`
	DecidedAt *time.Time `json:"decided_at,omitempty" bson:"decided_at,omitempty"`
	DecidedBy string     `json:"decided_by,omitempty" bson:"decided_by,omitempty"`
}

// Now is the state at a time: an open proposal ends by itself.
func (p Proposal) Now(t time.Time) string {
	if p.State == ProposalOpen && !t.Before(p.ExpiresAt) {
		return ProposalExpired
	}
	return p.State
}

// ProposalStore is part of ExtensionStore.
type ProposalStore interface {
	AddProposal(ctx context.Context, p Proposal) error
	// Proposals gives the newest first; ext "" means every extension.
	Proposals(ctx context.Context, ext string, limit int) ([]Proposal, error)
	ProposalByID(ctx context.Context, id string) (Proposal, error) // ErrNotFound
	// DecideProposal closes an open proposal, once: ErrConflict after that.
	DecideProposal(ctx context.Context, id, state, by string, at time.Time) error
}
