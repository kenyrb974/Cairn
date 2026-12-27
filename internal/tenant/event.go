package tenant

import "time"

// Event is a line of the history of a customer: what they, or someone they
// gave an access to, did in the portal. The portal adds them and changes
// none; the console writes how an action ended.
type Event struct {
	ID       string    `bson:"id"` // that of the Entry, for an action
	Customer string    `bson:"customer"`
	Account  string    `bson:"account"`       // who did it
	API      bool      `bson:"api,omitempty"` // with a token
	Kind     string    `bson:"kind"`          // an action, or one of the Event constants
	Service  string    `bson:"service,omitempty"`
	Name     string    `bson:"name,omitempty"`  // of the service, then
	About    string    `bson:"about,omitempty"` // an address, a name: shown as it is
	State    string    `bson:"state,omitempty"` // of an action, as in Entry
	Message  string    `bson:"message,omitempty"`
	At       time.Time `bson:"at"`

	EndedAt   *time.Time `bson:"ended_at,omitempty"`
	ExpiresAt time.Time  `bson:"expires_at"`
}

const (
	EventInvite        = "member.invite"
	EventUninvite      = "member.uninvite"
	EventJoin          = "member.join"
	EventRevoke        = "member.revoke"
	EventMember        = "member.change"
	EventToken         = "token.create"
	EventTokenEnd      = "token.revoke"
	EventRequest       = "request.send"
	EventRequestEnd    = "request.cancel"
	EventHandover      = "handover.offer"
	EventHandoverTaken = "handover.accept"
	EventHandoverSure  = "handover.confirm"
	EventHandoverEnd   = "handover.cancel"
	EventForm          = "form"

	// EventTTL: a year, then MongoDB deletes them.
	EventTTL = 365 * 24 * time.Hour
	// MaxEvents is how far back the history shows.
	MaxEvents = 500
)

// Over says whether the end of an action is known, or will never be.
func (e Event) Over(now time.Time) bool {
	return e.State == "" || Entry{Form: e.Kind, State: e.State, CreatedAt: e.At}.patient(now)
}

// patient is Over for who only knows that the action was sent.
func (e Entry) patient(now time.Time) bool {
	if e.State == EntryWaiting {
		e.State = EntryRunning // the event is not told when it is taken
	}
	return e.Over(now)
}
