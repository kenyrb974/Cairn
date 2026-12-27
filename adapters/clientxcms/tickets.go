package clientxcms

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// Tickets need tickets:index and tickets:show, and the administrator who
// owns the key needs the right to manage tickets (checked in
// ClientXCMS/ClientXCMS, AuthorizeApplicationApi).

const (
	openTicketPages  = 5 // of perPage
	closedTicketKept = 50
)

type ticket struct {
	ID          int     `json:"id"`
	Subject     string  `json:"subject"`
	Status      string  `json:"status"`
	Priority    string  `json:"priority"`
	CustomerID  *int    `json:"customer_id"` // null once the customer is erased
	RelatedType *string `json:"related_type"`
	RelatedID   *int    `json:"related_id"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
	Department  *struct {
		Name string `json:"name"`
	} `json:"department"`
	Messages    []ticketMessage `json:"messages"`
	Attachments []struct {
		Filename  string `json:"filename"`
		MessageID *int   `json:"message_id"`
	} `json:"attachments"`
}

type ticketMessage struct {
	ID         int       `json:"id"`
	CustomerID *int      `json:"customer_id"`
	Message    string    `json:"message"`
	CreatedAt  string    `json:"created_at"`
	Customer   *customer `json:"customer"`
	Admin      *struct {
		Username string `json:"username"`
	} `json:"admin"`
}

// Tickets lists every open ticket and the last closed ones.
func (a *Adapter) Tickets(ctx context.Context) (core.TicketList, error) {
	var out core.TicketList
	read := func(status string, pages, size int) (more bool, err error) {
		for n := 1; n <= pages; n++ {
			q := url.Values{"filter[status]": {status}, "include": {"department"}, "sort": {"-updated_at"},
				"per_page": {strconv.Itoa(size)}, "page": {strconv.Itoa(n)}}
			var pg page[ticket]
			if err := a.http.GetJSON(ctx, a.baseURL+"/api/application/tickets?"+q.Encode(), &pg); err != nil {
				return false, ticketError(err)
			}
			for _, t := range pg.Data {
				ct, err := a.toTicket(t)
				if err != nil {
					return false, fmt.Errorf("ticket %d: %w", t.ID, err)
				}
				out.Tickets = append(out.Tickets, ct)
			}
			if pg.lastPage() <= n || len(pg.Data) == 0 {
				return false, nil
			}
		}
		return true, nil
	}
	var err error
	if out.Cut, err = read("open,answered", openTicketPages, perPage); err != nil {
		return core.TicketList{}, err
	}
	if _, err = read("closed", 1, closedTicketKept); err != nil {
		return core.TicketList{}, err
	}
	return out, nil
}

// CustomerTicketURL follows the routes of ClientXCMS: desk is the page
// /client/support of the customers.
func (a *Adapter) CustomerTicketURL(desk string, t core.Ticket) string {
	return desk + "/" + url.PathEscape(t.Ref.ID)
}

func ticketError(err error) error {
	var se *httpx.StatusError
	if errors.As(err, &se) && se.Code == http.StatusForbidden {
		return fmt.Errorf("%w: %w", core.ErrTicketRights, err)
	}
	return err
}

var ticketStatuses = map[string]core.TicketStatus{"open": core.TicketWaiting, "answered": core.TicketAnswered, "closed": core.TicketClosed}

func (a *Adapter) toTicket(t ticket) (core.Ticket, error) {
	out := core.Ticket{Ref: a.ref(t.ID), Subject: t.Subject, Status: ticketStatuses[t.Status], Priority: t.Priority,
		URL: a.baseURL + "/admin/helpdesk/tickets/" + strconv.Itoa(t.ID)}
	if out.Status == "" {
		out.Status = core.TicketOpen
	}
	if t.Department != nil {
		out.Department = t.Department.Name
	}
	if t.CustomerID != nil {
		out.CustomerRef = a.ref(*t.CustomerID).String()
	}
	if t.RelatedType != nil && *t.RelatedType == "service" && t.RelatedID != nil {
		out.ServiceRef = a.ref(*t.RelatedID).String()
	}
	var err error
	if out.OpenedAt, err = optionalTime(t.CreatedAt); err != nil {
		return out, err
	}
	out.UpdatedAt, err = optionalTime(t.UpdatedAt)
	return out, err
}

func optionalTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return parseTime(s)
}

// Conversation reads the messages of a ticket. The internal comments of
// the team are left out.
func (a *Adapter) Conversation(ctx context.Context, ref core.Ticket) (core.Conversation, error) {
	var out core.Conversation
	id, err := strconv.Atoi(ref.Ref.ID)
	if err != nil {
		return out, fmt.Errorf("ticket id %q: %w", ref.Ref.ID, err)
	}
	// This route answers a page that holds one ticket.
	var pg page[ticket]
	if err := a.http.GetJSON(ctx, fmt.Sprintf("%s/api/application/tickets/%d?include=messages,attachments", a.baseURL, id), &pg); err != nil {
		return out, ticketError(err)
	}
	if len(pg.Data) != 1 || pg.Data[0].ID != id {
		return out, &httpx.StatusError{Code: http.StatusNotFound, URL: "ticket " + ref.Ref.ID}
	}
	t := pg.Data[0]
	files := map[int][]string{}
	for _, f := range t.Attachments {
		if f.MessageID != nil {
			files[*f.MessageID] = append(files[*f.MessageID], f.Filename)
		} else {
			files[0] = append(files[0], f.Filename)
		}
	}
	sort.SliceStable(t.Messages, func(i, j int) bool { return t.Messages[i].ID < t.Messages[j].ID })
	for _, m := range t.Messages {
		at, err := optionalTime(m.CreatedAt)
		if err != nil {
			return out, fmt.Errorf("message %d: %w", m.ID, err)
		}
		// An answer sent through the API has no author at all: only the
		// customer's messages carry a customer.
		msg := core.TicketMessage{Side: core.SideStaff, At: at, Text: m.Message, Files: files[m.ID]}
		if m.CustomerID != nil {
			msg.Side = core.SideCustomer
			if m.Customer != nil {
				msg.Author = strings.TrimSpace(m.Customer.Firstname + " " + m.Customer.Lastname)
			}
		} else if m.Admin != nil {
			msg.Author = m.Admin.Username
		}
		out.Messages = append(out.Messages, msg)
	}
	if len(files[0]) > 0 && len(out.Messages) > 0 { // tied to the ticket, not to a message
		out.Messages[0].Files = append(files[0], out.Messages[0].Files...)
	}
	return out, nil
}
