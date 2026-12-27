package tenant

import (
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Ticket is a support request as its customer sees it in a list. What was
// written in it stays in the system that holds it.
type Ticket struct {
	ID        string            `bson:"id"` // of its system
	Subject   string            `bson:"subject"`
	Status    core.TicketStatus `bson:"status"`
	Service   string            `bson:"service,omitempty"` // public id
	URL       string            `bson:"url"`
	OpenedAt  time.Time         `bson:"opened_at"`
	UpdatedAt time.Time         `bson:"updated_at"`
}

// Tickets are those of one customer in one system, made again at each
// reading by the console and deleted soon after the last one.
type Tickets struct {
	Customer  string    `bson:"customer"`
	Source    string    `bson:"source"` // system:instance
	List      []Ticket  `bson:"list,omitempty"`
	At        time.Time `bson:"at"`
	ExpiresAt time.Time `bson:"expires_at"`
}

const (
	TicketsTTL = time.Hour
	MaxTickets = 50 // per customer and system, the last ones
)

// TicketDesk is the page of the customers in a system, "" when their
// tickets are not shown.
func (s Settings) TicketDesk(source string) string {
	if i := slices.IndexFunc(s.Tickets, func(p Panel) bool { return p.Source == source }); i >= 0 {
		return s.Tickets[i].URL
	}
	return ""
}
