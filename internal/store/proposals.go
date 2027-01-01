package store

import (
	"context"
	"strings"
	"time"
)

// Actions an extension may propose. The names are part of the protocol.
const (
	ProposeSuspend   = "service.suspend"
	ProposeUnsuspend = "service.unsuspend"
	ProposeRestart   = "server.restart"
	ProposeBackup    = "server.backup"
	ProposeJob       = "job.run" // a long work of the extension itself
	// AllowRotate is not proposed: it lets ProposeBackup delete the oldest
	// that the extension made, see Proposal.Keep. Off until an administrator
	// puts it in Extension.Auto.
	AllowRotate = "server.backup.rotate"
)

const (
	ProposalOpen    = "open"
	ProposalRunning = "running" // allowed in advance, see Extension.Auto
	ProposalRefused = "refused"
	ProposalDone    = "done"
	ProposalFailed  = "failed"  // approved, then the action did not succeed
	ProposalUnknown = "unknown" // the order was sent, its result was not seen
	ProposalExpired = "expired" // never stored, see Now
)

// Proposal is an action an extension asks for. It changes nothing by
// itself: a person approves it by running the action, with their own rights.
type Proposal struct {
	ID        string    `json:"id" bson:"_id"`
	Extension string    `json:"extension" bson:"extension"`
	Action    string    `json:"action" bson:"action"`
	Target    string    `json:"target" bson:"target"` // reference of the service or of the server
	Reason    string    `json:"reason" bson:"reason"` // written by the extension: never trusted
	State     string    `json:"state" bson:"state"`
	CreatedAt time.Time `json:"created_at" bson:"created_at"`
	ExpiresAt time.Time `json:"expires_at" bson:"expires_at"`
	// Customer asked for it, from their page; Service is what they call the
	// target.
	Customer string `json:"customer,omitempty" bson:"customer,omitempty"`
	Service  string `json:"-" bson:"service,omitempty"`
	// Of ProposeJob, whose Target is the name of the work. Of ProposeBackup,
	// Title alone: the name of the extension, given to the backup.
	Title string `json:"title,omitempty" bson:"title,omitempty"`
	Key   string `json:"key,omitempty" bson:"key,omitempty"`
	Args  string `json:"args,omitempty" bson:"args,omitempty"` // JSON
	// Rule asked for it instead of an extension: an automation. Extension
	// is then empty, and the Target of ProposeJob is "extension/name".
	Rule     string   `json:"rule,omitempty" bson:"rule,omitempty"`
	RuleName string   `json:"rule_name,omitempty" bson:"rule_name,omitempty"`
	Needs    []string `json:"needs,omitempty" bson:"needs,omitempty"` // permissions to read, all of them, to see it
	// Of ProposeJob, asked for by an automation: the job that was started, and
	// whether the automation waits for its end.
	Work string `json:"work,omitempty" bson:"work,omitempty"`
	Wait bool   `json:"wait,omitempty" bson:"wait,omitempty"`
	// Auto: no person decided on this one.
	Auto bool `json:"auto,omitempty" bson:"auto,omitempty"`
	// Of ProposeBackup: the one that was made, as its panel names it, or what
	// prevented it (protocol.Problem...).
	Backup  string `json:"backup,omitempty" bson:"backup,omitempty"`
	Problem string `json:"problem,omitempty" bson:"problem,omitempty"`
	// Keep: once made, only so many of those this extension made of this server
	// for this customer stay. 0 deletes nothing.
	Keep      int        `json:"keep,omitempty" bson:"keep,omitempty"`
	DecidedAt *time.Time `json:"decided_at,omitempty" bson:"decided_at,omitempty"`
	DecidedBy string     `json:"decided_by,omitempty" bson:"decided_by,omitempty"`
}

// RunningLimit: an action under way for longer was cut. BackupLimit is that of
// a backup, which may take hours.
const (
	RunningLimit = time.Hour
	BackupLimit  = 12 * time.Hour
)

// Job names the work of a ProposeJob, and its extension.
func (p Proposal) Job() (ext, name string) {
	if p.Rule == "" {
		return p.Extension, p.Target
	}
	if p.Action != ProposeJob {
		return "", "" // an automation acts on a server or a service: no extension
	}
	ext, name, _ = strings.Cut(p.Target, "/")
	return ext, name
}

// Now is the state at a time: an open proposal ends by itself.
func (p Proposal) Now(t time.Time) string {
	if p.State == ProposalOpen && !t.Before(p.ExpiresAt) {
		return ProposalExpired
	}
	if p.State != ProposalRunning {
		return p.State
	}
	since := p.CreatedAt
	if p.DecidedAt != nil { // someone approved it, maybe days later
		since = *p.DecidedAt
	}
	switch age := t.Sub(since); {
	case p.Action == ProposeBackup && age > BackupLimit:
		return ProposalUnknown // the panel may have ended it
	case p.Action != ProposeBackup && age > RunningLimit:
		return ProposalFailed
	}
	return p.State
}

// ProposalStore is part of ExtensionStore.
type ProposalStore interface {
	AddProposal(ctx context.Context, p Proposal) error
	// Proposals gives the newest first; ext "" means every extension.
	Proposals(ctx context.Context, ext string, limit int) ([]Proposal, error)
	ProposalByID(ctx context.Context, id string) (Proposal, error) // ErrNotFound
	// DecideProposal closes an open or running proposal, once: ErrConflict after
	// that. With ProposalRunning, it starts one that is approved.
	DecideProposal(ctx context.Context, id, state, by string, at time.Time) error
	// NoteProposal keeps what a running ProposeBackup gave, before it is closed.
	NoteProposal(ctx context.Context, id, backup, problem string) error
	// NoteProposalWork keeps the job that a ProposeJob started.
	NoteProposalWork(ctx context.Context, id, job string) error
	// ProposedBackups are the backups an extension had made of a server for a
	// customer, "" for none, as Proposal.Backup.
	ProposedBackups(ctx context.Context, ext, target, customer string) ([]string, error)
}
