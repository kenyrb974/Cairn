// Package store defines where Cairn keeps inventories and the audit log.
// The core never imports a database driver: backends live in sub-packages.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// AuditStep is the stage of an action recorded in the audit log.
type AuditStep string

const (
	StepIntent AuditStep = "intent" // written before touching any system
	StepDone   AuditStep = "done"
	StepFailed AuditStep = "failed"
	// StepUnknown: the system did not answer and its state could not be
	// read back. Someone has to look before trying again.
	StepUnknown AuditStep = "unknown"
)

// AuditEvent is one append-only audit entry. It never holds secrets or
// full response bodies.
type AuditEvent struct {
	Time   time.Time `json:"time" bson:"time"`
	Actor  string    `json:"actor" bson:"actor"`
	Action string    `json:"action" bson:"action"` // "suspend", "unsuspend"
	Target string    `json:"target" bson:"target"` // SourceRef string
	Step   AuditStep `json:"step" bson:"step"`
	OpID   string    `json:"op_id" bson:"op_id"` // groups the events of one operation
	Detail string    `json:"detail,omitempty" bson:"detail,omitempty"`
}

type AuditFilter struct {
	Actor  string
	Target string
	Step   AuditStep
	Since  time.Time // this instant included
	Until  time.Time // this instant included
	Limit  int
}

// Store persists inventories and the audit log. Implementations expose no
// way to modify or delete audit events.
type Store interface {
	SaveInventory(ctx context.Context, inv *core.Inventory) error
	LatestInventory(ctx context.Context) (*core.Inventory, error)
	AppendAudit(ctx context.Context, e AuditEvent) error
	ListAudit(ctx context.Context, f AuditFilter) ([]AuditEvent, error)
	Close(ctx context.Context) error
}

var ErrNotFound = errors.New("not found")
