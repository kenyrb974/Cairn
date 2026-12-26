package tenant

import (
	"time"
)

// Entry is a form of an extension that an owner sent from their page. The
// portal writes it, the console gives it to the extension and writes the
// answer. What was typed is erased then.
type Entry struct {
	ID        string            `bson:"id"`
	Extension string            `bson:"extension"`
	Customer  string            `bson:"customer"`
	Form      string            `bson:"form"`
	Lang      string            `bson:"lang"`
	Values    map[string]string `bson:"values,omitempty"`
	State     string            `bson:"state"`

	Message string            `bson:"message,omitempty"`
	Tone    string            `bson:"tone,omitempty"`
	Errors  map[string]string `bson:"errors,omitempty"`  // by field
	Written bool              `bson:"written,omitempty"` // Message comes from the extension: not to translate

	CreatedAt time.Time  `bson:"created_at"`
	EndedAt   *time.Time `bson:"ended_at,omitempty"`
	ExpiresAt time.Time  `bson:"expires_at"` // then it is deleted
}

const (
	EntryWaiting = "waiting"
	EntryRunning = "running"
	EntryDone    = "done"
	EntryFailed  = "failed"

	// EntryPatience: a form nobody took by then is not handled any more. The
	// customer was told so.
	EntryPatience  = 10 * time.Minute
	EntryTTL       = 24 * time.Hour
	MaxEntriesOpen = 3 // per customer
)

// Over says whether an answer is still to come.
func (e Entry) Over(now time.Time) bool {
	return e.State == EntryDone || e.State == EntryFailed || now.Sub(e.CreatedAt) > EntryPatience+time.Minute
}
