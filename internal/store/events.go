package store

import (
	"context"
	"time"
)

// States of an event sent to an extension.
const (
	EventWaiting = "waiting"
	EventDone    = "done"   // handled, or no longer allowed: kept to recognize a duplicate
	EventFailed  = "failed" // given up after several tries, a person may send it again
)

// How long each is kept, from the last change of its state.
const (
	EventWaitingFor = 7 * 24 * time.Hour
	EventDoneFor    = 7 * 24 * time.Hour
	EventFailedFor  = 30 * 24 * time.Hour
)

// ExtensionEvent is one event on its way to one extension.
type ExtensionEvent struct {
	Key       string `json:"-" bson:"_id"` // EventKey: the same event is never queued twice
	Extension string `json:"extension" bson:"extension"`
	ID        string `json:"id" bson:"event"`
	Type      string `json:"type" bson:"type"`
	// Body is the protocol.Event as JSON. It is erased once handled: it may
	// name customers.
	Body string `json:"-" bson:"body,omitempty"`
	// Needs are the rights on the console of who sent it. An extension that
	// has fewer when its turn comes does not receive it.
	Needs    []string  `json:"-" bson:"needs,omitempty"`
	Seq      int64     `json:"-" bson:"seq"` // order of delivery
	State    string    `json:"state" bson:"state"`
	Tries    int       `json:"tries" bson:"tries"`
	Error    string    `json:"error,omitempty" bson:"error,omitempty"`
	QueuedAt time.Time `json:"queued_at" bson:"queued_at"`
	EndedAt  time.Time `json:"ended_at,omitzero" bson:"ended_at,omitempty"`
	ExpireAt time.Time `json:"-" bson:"expire_at"`
}

func EventKey(ext, id string) string { return ext + "/" + id }

// EventStore keeps the events on their way to the extensions.
type EventStore interface {
	// QueueEvents adds those whose Key is not known yet.
	QueueEvents(ctx context.Context, list []ExtensionEvent) error
	// TrimEvents keeps the newest of an extension in this state, and tells
	// how many it erased.
	TrimEvents(ctx context.Context, ext, state string, keep int) (int, error)
	NextEvent(ctx context.Context, ext string) (ExtensionEvent, error) // the first waiting; ErrNotFound
	// TryEvent counts a delivery that is about to be made, so that one that
	// takes Cairn or the extension down counts too.
	TryEvent(ctx context.Context, key string) error
	// EndEvent closes a waiting event. No error when it is gone.
	EndEvent(ctx context.Context, key, state, reason string, at time.Time) error
	// ExtensionEvents lists those in this state, newest first.
	ExtensionEvents(ctx context.Context, ext, state string, limit int) ([]ExtensionEvent, error)
	CountEvents(ctx context.Context, ext, state string) (int, error)
	// RetryEvent puts a failed event back at the end of the queue. ErrNotFound
	RetryEvent(ctx context.Context, key string, seq int64, at time.Time) error
	// DropEvent erases a failed event. ErrNotFound
	DropEvent(ctx context.Context, key string) error

	// EventCursor is the date of the last inventory whose changes were
	// announced. ErrNotFound
	EventCursor(ctx context.Context) (time.Time, error)
	SetEventCursor(ctx context.Context, at time.Time) error
}

// EventExpiry is when an event that enters this state is erased.
func EventExpiry(state string, at time.Time) time.Time {
	switch state {
	case EventFailed:
		return at.Add(EventFailedFor)
	case EventDone:
		return at.Add(EventDoneFor)
	}
	return at.Add(EventWaitingFor)
}
