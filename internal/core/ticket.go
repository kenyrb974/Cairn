package core

import (
	"context"
	"errors"
	"time"
)

// KindSupport is a system that only brings support tickets.
const KindSupport Kind = "support"

type TicketStatus string

const (
	TicketWaiting  TicketStatus = "waiting"  // the customer waits for an answer
	TicketAnswered TicketStatus = "answered" // the team answered last
	TicketOpen     TicketStatus = "open"     // open, the system does not say who answers next
	TicketClosed   TicketStatus = "closed"
)

// Ticket is a support request. Tickets are customers' private words: they
// are read when a page asks for them and are never part of an Inventory,
// which is stored, compared and given to extensions.
type Ticket struct {
	Ref        SourceRef
	Subject    string
	Status     TicketStatus
	Priority   string // low, medium, high or ""
	Department string
	// CustomerRef and ServiceRef are only what the system itself says.
	CustomerRef string
	ServiceRef  string
	// Contact is the account that asks, on a system that does not know the
	// customers (Discord). Empty when it is not certain.
	Contact   TicketContact
	OpenedAt  time.Time
	UpdatedAt time.Time
	URL       string // where the team answers
}

type TicketContact struct{ ID, Name string }

// LinkKey is what a person ties to a customer by hand: the contact, for
// all its tickets, or this ticket alone when the contact is unknown.
func (t Ticket) LinkKey() string {
	if t.Contact.ID != "" {
		return SourceRef{t.Ref.System, t.Ref.Instance, "user/" + t.Contact.ID}.String()
	}
	return t.Ref.String()
}

type TicketSide string

const (
	SideCustomer TicketSide = "customer"
	SideStaff    TicketSide = "staff"
	SideBot      TicketSide = "bot"
	SideUnknown  TicketSide = ""
)

type TicketMessage struct {
	Author string
	Side   TicketSide
	At     time.Time
	Text   string
	Files  []string // names only
	Hidden bool     // the system refused to give the text
}

// TicketList is what a source has now. Cut: there were more.
type TicketList struct {
	Tickets []Ticket
	Cut     bool
}

// Conversation holds the last messages, oldest first.
type Conversation struct {
	Messages []TicketMessage
	Cut      bool // older messages exist
}

// TicketReader is implemented by the adapters that read tickets. It never
// writes.
type TicketReader interface {
	Name() string
	System() string
	Tickets(ctx context.Context) (TicketList, error)
	// Conversation takes a ticket as Tickets gave it.
	Conversation(ctx context.Context, t Ticket) (Conversation, error)
}

// CustomerDesk is a TicketReader that knows its customers and has pages for
// them. desk is the address of these pages, as the customers open it.
type CustomerDesk interface {
	TicketReader
	CustomerTicketURL(desk string, t Ticket) string
}

// ErrTicketRights: the key works but may not read the tickets.
var ErrTicketRights = errors.New("the key may not read the tickets")
