package portal

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The tickets of a customer, for the owner only: titles and states. They
// are read and answered in the system that holds them.

const (
	ticketsKey  = "tickets"
	ticketsPath = "/tickets"
)

var ticketLabels = map[core.TicketStatus]string{
	core.TicketWaiting: "En attente de notre réponse", core.TicketAnswered: "Nous avons répondu", core.TicketOpen: "Ouvert", core.TicketClosed: "Fermé",
}
var ticketTones = map[core.TicketStatus]string{core.TicketWaiting: "info", core.TicketAnswered: "warn", core.TicketOpen: "info", core.TicketClosed: "muted"}

type ticketRow struct {
	tenant.Ticket
	Source      string
	Label, Tone string
	ServiceName string
}

type ticketsData struct {
	Rows   []ticketRow
	Desks  []string // where to write
	Unread bool     // a system could not be read
}

func (s *Server) ticketsOf(ctx context.Context, v *visit) (d ticketsData, err error) {
	if !v.access.Owner || len(v.set.Tickets) == 0 {
		return d, nil
	}
	lists, err := s.Store.ClientTickets(ctx, v.access.Customer)
	if err != nil {
		return d, err
	}
	for _, p := range v.set.Tickets {
		if !strings.HasPrefix(v.access.Customer, p.Source+":") {
			continue // of another system, which knows nothing of them
		}
		d.Desks = append(d.Desks, p.URL)
		i := slices.IndexFunc(lists, func(t tenant.Tickets) bool { return t.Source == p.Source && s.Now().Before(t.ExpiresAt) })
		if i < 0 {
			d.Unread = true
			continue
		}
		for _, t := range lists[i].List {
			row := ticketRow{Ticket: t, Source: p.Source, Label: ticketLabels[t.Status], Tone: ticketTones[t.Status]}
			if v.view != nil {
				sv, _ := v.view.Service(t.Service)
				row.ServiceName = sv.Name
			}
			d.Rows = append(d.Rows, row)
		}
	}
	return d, nil
}

func (s *Server) tickets(w http.ResponseWriter, r *http.Request, v *visit) {
	if len(v.set.Tickets) == 0 {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	d, err := s.ticketsOf(r.Context(), v)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	s.render(w, r, http.StatusOK, "tickets", v, page{Title: "Mes tickets", Desc: "Vos demandes au support, et où en est chacune.", Nav: ticketsKey, Data: d})
}

// ticketNotices say that the team answered. The rest of the notifications
// does without them when they cannot be read.
func (s *Server) ticketNotices(ctx context.Context, v *visit) []notice {
	d, err := s.ticketsOf(ctx, v)
	if err != nil {
		s.Logf("portal: tickets (are the rights of deploy/mongo-portal.js up to date?): %v", err)
	}
	var out []notice
	for _, t := range d.Rows {
		if t.Status == core.TicketAnswered && s.Now().Sub(t.UpdatedAt) < noticeKeep {
			out = append(out, notice{Key: "ticket:" + t.Source + ":" + t.ID + ":" + strconv.FormatInt(t.UpdatedAt.Unix(), 10), Kind: "ticket.answered", Tone: "info",
				Text: m("Ticket « %s » : nous vous avons répondu.", t.Subject), At: t.UpdatedAt, URL: ticketsPath})
		}
	}
	return out
}
