package fossbilling

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const (
	ticketPage       = "100"
	openTicketPages  = 5 // of ticketPage, for each status
	closedTicketKept = "50"
	messagesKept     = 100
)

type ticket struct {
	ID        num    `json:"id"`
	ClientID  num    `json:"client_id"`
	Subject   string `json:"subject"`
	Status    string `json:"status"`
	RelType   string `json:"rel_type"`
	RelID     num    `json:"rel_id"`
	CreatedAt stamp  `json:"created_at"`
	UpdatedAt stamp  `json:"updated_at"`
	Helpdesk  struct {
		Name string `json:"name"`
	} `json:"helpdesk"`
	Messages []message `json:"messages"`
}

type message struct {
	ID         num    `json:"id"`
	ClientID   num    `json:"client_id"`
	AdminID    num    `json:"admin_id"`
	Content    string `json:"content"`
	Attachment string `json:"attachment"`
	CreatedAt  stamp  `json:"created_at"`
	Author     struct {
		Name string `json:"name"`
	} `json:"author"`
}

// Tickets lists the open tickets and the last closed ones.
func (a *Adapter) Tickets(ctx context.Context) (core.TicketList, error) {
	var out core.TicketList
	for _, want := range []struct {
		status, size string
		pages        int
	}{{"open", ticketPage, openTicketPages}, {"on_hold", ticketPage, openTicketPages}, {"closed", closedTicketKept, 1}} {
		got, more, err := list(ctx, a, "support/ticket_get_list", url.Values{"status": {want.status}, "per_page": {want.size}}, want.pages,
			func(t ticket) num { return t.ID })
		if err != nil {
			return core.TicketList{}, ticketError(err)
		}
		for _, t := range got {
			out.Tickets = append(out.Tickets, a.toTicket(t))
		}
		out.Cut = out.Cut || more && want.status != "closed"
	}
	return out, nil
}

// CustomerTicketURL follows the routes of FOSSBilling: desk is its page
// /support.
func (a *Adapter) CustomerTicketURL(desk string, t core.Ticket) string {
	return desk + "/ticket/" + url.PathEscape(t.Ref.ID)
}

func ticketError(err error) error {
	var se *httpx.StatusError
	if errors.As(err, &se) && se.Code == http.StatusForbidden {
		return fmt.Errorf("%w: %w", core.ErrTicketRights, err)
	}
	return err
}

// FOSSBilling opens a ticket again when the customer writes, and puts it on
// hold when the team does.
var ticketStatuses = map[string]core.TicketStatus{"open": core.TicketWaiting, "on_hold": core.TicketAnswered, "closed": core.TicketClosed}

// toTicket leaves out the priority: it is a free number.
func (a *Adapter) toTicket(t ticket) core.Ticket {
	out := core.Ticket{Ref: a.ref(t.ID), Subject: t.Subject, Status: ticketStatuses[t.Status], Department: t.Helpdesk.Name,
		OpenedAt: t.CreatedAt.Time, UpdatedAt: t.UpdatedAt.Time, URL: a.baseURL + "/admin/support/ticket/" + t.ID.String()}
	if out.Status == "" {
		out.Status = core.TicketOpen
	}
	if t.ClientID > 0 {
		out.CustomerRef = a.ref(t.ClientID).String()
	}
	if t.RelType == "order" && t.RelID > 0 {
		out.ServiceRef = a.ref(t.RelID).String()
	}
	return out
}

// Conversation reads the messages of a ticket.
func (a *Adapter) Conversation(ctx context.Context, t core.Ticket) (core.Conversation, error) {
	var out core.Conversation
	id, err := positive(t.Ref.ID)
	if err != nil {
		return out, fmt.Errorf("ticket: %w", err)
	}
	got, err := get[ticket](ctx, a, "support/ticket_get", url.Values{"id": {num(id).String()}})
	if err != nil {
		return out, ticketError(err)
	}
	slices.SortFunc(got.Messages, func(x, y message) int { return int(x.ID - y.ID) })
	out.Cut = len(got.Messages) > messagesKept
	for _, m := range got.Messages[max(0, len(got.Messages)-messagesKept):] {
		msg := core.TicketMessage{Author: strings.TrimSpace(m.Author.Name), At: m.CreatedAt.Time, Text: m.Content}
		switch {
		case m.AdminID > 0:
			msg.Side = core.SideStaff
		case m.ClientID > 0 && m.ClientID == got.ClientID:
			msg.Side = core.SideCustomer
		}
		if m.Attachment != "" {
			msg.Files = []string{m.Attachment}
		}
		out.Messages = append(out.Messages, msg)
	}
	return out, nil
}
