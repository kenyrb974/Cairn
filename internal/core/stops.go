package core

import (
	"context"
	"errors"
	"time"
)

// StopCause is why a machine stopped, as far as its system knows.
type StopCause string

const (
	StopAsked      StopCause = "asked"      // someone, or a program, gave the order
	StopPlanned    StopCause = "planned"    // a scheduled task did
	StopUnexpected StopCause = "unexpected" // its system knows of no order
)

// StopReader is implemented by the adapters whose system keeps the orders
// given to a machine: they tell a crash from a restart that was wanted. It
// only reads.
type StopReader interface {
	// StopCause looks for an order to stop between two moments. An error
	// means that it is not known: a silence is never taken for a crash.
	// ErrNotMine: the machine is of another system, or has no orders kept.
	StopCause(ctx context.Context, ref SourceRef, from, to time.Time) (StopCause, error)
}

var ErrNotMine = errors.New("not a machine of this system")
