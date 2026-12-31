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
	Databases     []string `json:"databases,omitempty" bson:"databases,omitempty"` // of the source, by name
	// Postgres is a database copied into an empty one a person gave.
	Postgres *TransferPostgres `json:"postgres,omitempty" bson:"postgres,omitempty"`
	// Skip is what is not copied: transfer.Skip. Rate is a limit in megabytes a
	// second, 0 without one. StartAt: not before that.
	// Clear: what the target has and the source has not is deleted first.
	Clear   bool            `json:"clear,omitempty" bson:"clear,omitempty"`
	Skip    []string        `json:"skip,omitempty" bson:"skip,omitempty"`
	Rate    int             `json:"rate,omitempty" bson:"rate,omitempty"`
	StartAt *time.Time      `json:"start_at,omitempty" bson:"start_at,omitempty"`
	Report  *TransferReport `json:"report,omitempty" bson:"report,omitempty"`
	// Built: Cairn asked for the target, for this copy. Ports are the ones of
	// the source, then of the target, in the same order.
	Built bool            `json:"built,omitempty" bson:"built,omitempty"`
	Ports []TransferPorts `json:"ports,omitempty" bson:"ports,omitempty"`
	// Records are the DNS records changed for this transfer, oldest first.
	Records []TransferRecord `json:"records,omitempty" bson:"records,omitempty"`
	// Undo puts them back, sealed: it holds values. Erased at the end.
	Undo string         `json:"-" bson:"undo,omitempty"`
	Left []TransferLeft `json:"left,omitempty" bson:"left,omitempty"` // to do by hand
	// Snapshots Cairn asked the panels for.
	Copy   string `json:"copy,omitempty" bson:"copy,omitempty"`     // of the source, what is copied
	Before string `json:"before,omitempty" bson:"before,omitempty"` // of the target, to go back
	Check  string `json:"check,omitempty" bson:"check,omitempty"`   // of the target, to compare
	// BeforeAt is when Before was made. Strays are snapshots nothing uses any
	// more, that could not be deleted yet.
	BeforeAt *time.Time      `json:"before_at,omitempty" bson:"before_at,omitempty"`
	Strays   []TransferStray `json:"strays,omitempty" bson:"strays,omitempty"`
	// Writing: the target may have changed since Before.
	Writing   bool       `json:"writing,omitempty" bson:"writing,omitempty"`
	DecidedBy string     `json:"decided_by,omitempty" bson:"decided_by,omitempty"`
	DecidedAt *time.Time `json:"decided_at,omitempty" bson:"decided_at,omitempty"`
}

// TransferStray is a snapshot to delete, of the target or of the source.
type TransferStray struct {
	ID     string `json:"id" bson:"id"`
	Target bool   `json:"target,omitempty" bson:"target,omitempty"`
}

// TransferPostgres says where a copy of PostgreSQL is. How to enter is in
// Access.
type TransferPostgres struct {
	TransferDatabase `bson:",inline"`
	Started          bool `json:"started,omitempty" bson:"started,omitempty"` // the target may hold it
	Done             bool `json:"done,omitempty" bson:"done,omitempty"`
}

// Setup: something is carried besides the files.
func (t Transfer) Setup() bool { return len(t.Variables) > 0 || t.EveryVariable || t.Schedules }

// TransferReport is what a copy did, kept when its operation is forgotten.
type TransferReport struct {
	StartedAt    time.Time          `json:"started_at" bson:"started_at"`
	CheckedAt    *time.Time         `json:"checked_at,omitempty" bson:"checked_at,omitempty"` // every file was the same
	Files        int                `json:"files" bson:"files"`                               // to copy
	Bytes        int64              `json:"bytes" bson:"bytes"`
	Sent         int                `json:"sent" bson:"sent"` // the others were already the same
	SentBytes    int64              `json:"sent_bytes" bson:"sent_bytes"`
	Again        int                `json:"again,omitempty" bson:"again,omitempty"`     // arrived different, sent once more
	Kept         int                `json:"kept" bson:"kept"`                           // of the target, that the source does not have
	Removed      int                `json:"removed,omitempty" bson:"removed,omitempty"` // of the target, before the copy: Clear
	Skipped      int                `json:"skipped,omitempty" bson:"skipped,omitempty"`
	SkippedBytes int64              `json:"skipped_bytes,omitempty" bson:"skipped_bytes,omitempty"`
	Special      int                `json:"special,omitempty" bson:"special,omitempty"`     // sockets, devices
	Databases    int                `json:"databases,omitempty" bson:"databases,omitempty"` // of the source
	Copied       []TransferDatabase `json:"copied,omitempty" bson:"copied,omitempty"`
}

// TransferPorts is a port that changed with the server.
type TransferPorts struct {
	From int `json:"from" bson:"from"`
	To   int `json:"to" bson:"to"`
}

// TransferRecord is a DNS record Cairn made lead to the target.
type TransferRecord struct {
	Ref  string `json:"ref" bson:"ref"`
	Zone string `json:"zone" bson:"zone"` // its native id
	Type string `json:"type" bson:"type"`
	Name string `json:"name" bson:"name"`
	From string `json:"from" bson:"from"`
	To   string `json:"to" bson:"to"`
	// The ports, of an SRV record only.
	FromPort uint16    `json:"from_port,omitempty" bson:"from_port,omitempty"`
	ToPort   uint16    `json:"to_port,omitempty" bson:"to_port,omitempty"`
	By       string    `json:"by" bson:"by"`
	At       time.Time `json:"at" bson:"at"`
	State    string    `json:"state" bson:"state"`
}

// States of a record: asked is written before the change, so that a stop of
// Cairn cannot hide one.
const (
	RecordAsked = "asked"
	RecordDone  = "done"
	RecordBack  = "back"
)

// TransferDatabase is one that was copied: its new name and address have to
// be written in the settings that used the old ones.
type TransferDatabase struct {
	From   string `json:"from" bson:"from"`
	To     string `json:"to" bson:"to"`
	Host   string `json:"host" bson:"host"`
	Tables int    `json:"tables" bson:"tables"`
	Rows   int    `json:"rows" bson:"rows"`
}

// Alone is how many databases of the source were not copied.
func (r TransferReport) Alone() int { return max(r.Databases-len(r.Copied), 0) }

// TransferLeft is a variable, a schedule or a database that was not carried.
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
