package paymenter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const (
	openTicketPages  = 5 // of perPage
	closedTicketKept = 50
	messagesKept     = 100
)

type ticket struct {
	Subject    string `json:"subject"`
	Status     string `json:"status"`
	Priority   string `json:"priority"`
	Department string `json:"department"`
	UserID     *int   `json:"user_id"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// Tickets lists every open ticket and the last closed ones. The API does
// not tell the service a ticket is about.
func (a *Adapter) Tickets(ctx context.Context) (core.TicketList, error) {
	var out core.TicketList
	read := func(status string, size, pages int) (bool, error) {
		return a.list(ctx, "tickets", url.Values{"filter[status]": {status}, "sort": {"-updated_at,-id"}}, size, pages, func(p page) error {
			for _, r := range p.Data {
				t, err := a.toTicket(r)
				if err != nil {
					return fmt.Errorf("ticket %s: %w", r.ID, err)
				}
				out.Tickets = append(out.Tickets, t)
			}
			return nil
		})
	}
	var err error
	if out.Cut, err = read("open,replied", perPage, openTicketPages); err != nil {
		return core.TicketList{}, ticketError(err)
	}
	if _, err = read("closed", closedTicketKept, 1); err != nil {
		return core.TicketList{}, ticketError(err)
	}
	return out, nil
}

// CustomerTicketURL follows the routes of Paymenter: desk is its page
// /tickets.
func (a *Adapter) CustomerTicketURL(desk string, t core.Ticket) string {
	return desk + "/" + url.PathEscape(t.Ref.ID)
}

// ticketError: 403 without the right on the tickets, 400 without the one
// on their messages or on the users.
func ticketError(err error) error {
	var se *httpx.StatusError
	if errors.As(err, &se) && (se.Code == http.StatusForbidden || se.Code == http.StatusBadRequest) {
		return fmt.Errorf("%w: %w", core.ErrTicketRights, err)
	}
	return err
}

var ticketStatuses = map[string]core.TicketStatus{"open": core.TicketWaiting, "replied": core.TicketAnswered, "closed": core.TicketClosed}

func (a *Adapter) toTicket(r resource) (core.Ticket, error) {
	var w ticket
	if err := json.Unmarshal(r.Attributes, &w); err != nil {
		return core.Ticket{}, err
	}
	out := core.Ticket{Ref: a.ref(r.ID), Subject: w.Subject, Status: ticketStatuses[w.Status], Priority: w.Priority, Department: w.Department,
		URL: a.baseURL + "/admin/tickets/" + url.PathEscape(r.ID) + "/edit"}
	if out.Status == "" {
		out.Status = core.TicketOpen
	}
	if w.UserID != nil {
		out.CustomerRef = a.ref(strconv.Itoa(*w.UserID)).String()
	}
	var err error
	if out.OpenedAt, err = optionalTime(w.CreatedAt); err != nil {
		return out, err
	}
	out.UpdatedAt, err = optionalTime(w.UpdatedAt)
	return out, err
}

// Conversation reads the last messages. The ticket only gives their ids:
// their authors come with the messages themselves.
func (a *Adapter) Conversation(ctx context.Context, t core.Ticket) (core.Conversation, error) {
	var out core.Conversation
	id, err := strconv.Atoi(t.Ref.ID)
	if err != nil {
		return out, fmt.Errorf("ticket id %q: %w", t.Ref.ID, err)
	}
	var got struct {
		Data resource `json:"data"`
	}
	if err := a.http.GetJSON(ctx, a.url("tickets/"+strconv.Itoa(id), url.Values{"include": {"messages"}}), &got); err != nil {
		return out, ticketError(err)
	}
	var owner ticket
	if err := json.Unmarshal(got.Data.Attributes, &owner); err != nil {
		return out, fmt.Errorf("ticket %d: %w", id, err)
	}
	ids := got.Data.many("messages")
	if len(ids) == 0 {
		return out, nil
	}
	_, err = a.list(ctx, "ticket-messages", url.Values{"filter[id]": {strings.Join(newest(ids, messagesKept), ",")},
		"sort": {"id"}, "include": {"user,attachments"}}, messagesKept, 1, func(p page) error {
		known := map[string]resource{}
		for _, r := range p.Included {
			known[r.Type+"/"+r.ID] = r
		}
		for _, r := range p.Data {
			m, err := toMessage(r, known, owner.UserID)
			if err != nil {
				return fmt.Errorf("message %s: %w", r.ID, err)
			}
			out.Messages = append(out.Messages, m)
		}
		return nil
	})
	if err != nil {
		return core.Conversation{}, ticketError(err)
	}
	out.Cut = len(ids) > messagesKept
	return out, nil
}

// newest keeps the n highest ids, which are the last messages.
func newest(ids []string, n int) []string {
	ids = slices.Clone(ids)
	slices.SortFunc(ids, func(a, b string) int {
		x, _ := strconv.Atoi(a)
		y, _ := strconv.Atoi(b)
		return x - y
	})
	return ids[max(0, len(ids)-n):]
}

func toMessage(r resource, known map[string]resource, owner *int) (core.TicketMessage, error) {
	var w struct {
		Message   string `json:"message"`
		CreatedAt string `json:"created_at"`
	}
	if err := json.Unmarshal(r.Attributes, &w); err != nil {
		return core.TicketMessage{}, err
	}
	out := core.TicketMessage{Text: w.Message}
	author := r.one("user")
	switch {
	case author == "": // erased account: nothing tells who it was
	case owner != nil && author == strconv.Itoa(*owner):
		out.Side = core.SideCustomer
	default:
		out.Side = core.SideStaff
	}
	if u, ok := known["users/"+author]; ok {
		who, err := toUser(u)
		if err != nil {
			return out, err
		}
		out.Author = who.name()
	}
	for _, id := range r.many("attachments") {
		var f struct {
			Filename string `json:"filename"`
		}
		if json.Unmarshal(known["ticketMessageAttachments/"+id].Attributes, &f) == nil && f.Filename != "" {
			out.Files = append(out.Files, f.Filename)
		}
	}
	var err error
	out.At, err = optionalTime(w.CreatedAt)
	return out, err
}
