package store

import (
	"context"
	"time"
)

// Transfer is the copy of a server over another one. The source is only
// read; a person says at the end whether the copy is good.
type Transfer struct {
	ID        string    `json:"id" bson:"_id"`
	Rev       int       `json:"rev" bson:"rev"`
	From      string    `json:"from" bson:"from"` // server references
	To        string    `json:"to" bson:"to"`
	FromName  string    `json:"from_name" bson:"from_name"`
	ToName    string    `json:"to_name" bson:"to_name"`
	By        string    `json:"by" bson:"by"`
	CreatedAt time.Time `json:"created_at" bson:"created_at"`
	State     string    `json:"state" bson:"state"`
	// Outside: the source is not in the inventory. Access says where it is
	// and how to read it, sealed; it is erased when the transfer ends.
	Outside bool   `json:"outside,omitempty" bson:"outside,omitempty"`
	Access  string `json:"-" bson:"access,omitempty"`
	// Request is the one of the customer who asked for it: tenant.Request.
	Request string `json:"request,omitempty" bson:"request,omitempty"`
	// What to carry besides the files. EveryVariable: all but those that
	// belong to one server, such as its port.
	Variables     []string `json:"variables,omitempty" bson:"variables,omitempty"`
	EveryVariable bool     `json:"every_variable,omitempty" bson:"every_variable,omitempty"`
	Schedules     bool     `json:"schedules,omitempty" bson:"schedules,omitempty"`
	// Undo puts them back, sealed: it holds values. Erased at the end.
	Undo string         `json:"-" bson:"undo,omitempty"`
	Left []TransferLeft `json:"left,omitempty" bson:"left,omitempty"` // to do by hand
	// Snapshots Cairn asked the panels for.
	Copy   string `json:"copy,omitempty" bson:"copy,omitempty"`     // of the source, what is copied
	Before string `json:"before,omitempty" bson:"before,omitempty"` // of the target, to go back
	Check  string `json:"check,omitempty" bson:"check,omitempty"`   // of the target, to compare
	// Writing: the target may have changed since Before.
	Writing   bool       `json:"writing,omitempty" bson:"writing,omitempty"`
	DecidedBy string     `json:"decided_by,omitempty" bson:"decided_by,omitempty"`
	DecidedAt *time.Time `json:"decided_at,omitempty" bson:"decided_at,omitempty"`
}

// Setup: something is carried besides the files.
func (t Transfer) Setup() bool { return len(t.Variables) > 0 || t.EveryVariable || t.Schedules }

// TransferLeft is a variable or a schedule that was not carried.
type TransferLeft struct {
	Name string `json:"name" bson:"name"`
	Why  string `json:"why" bson:"why"`
}

// States of a transfer.
const (
	TransferCopying   = "copying"   // or stopped halfway: its job says
	TransferReady     = "ready"     // checked, waits for a person
	TransferReturning = "returning" // the target is being put back
	TransferAccepted  = "accepted"
	TransferReturned  = "returned"
)

// Open: its two servers are not free for another one.
func (t Transfer) Open() bool { return t.State != TransferAccepted && t.State != TransferReturned }

// TransferStore keeps the transfers.
type TransferStore interface {
	// AddTransfer refuses, with ErrConflict, a server that an open transfer
	// already uses.
	AddTransfer(ctx context.Context, t Transfer) error
	Transfer(ctx context.Context, id string) (Transfer, error) // ErrNotFound
	Transfers(ctx context.Context, limit int) ([]Transfer, error)
	// SaveTransfer replaces the one that still has t.Rev, else ErrConflict.
	SaveTransfer(ctx context.Context, t Transfer) (Transfer, error)

	// The same for the exports: one open at a time for a server.
	AddExport(ctx context.Context, e Export) error
	Export(ctx context.Context, id string) (Export, error)
	Exports(ctx context.Context, limit int) ([]Export, error)
	SaveExport(ctx context.Context, e Export) (Export, error)
}
