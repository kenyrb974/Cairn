package web

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The tickets each owner sees in the customer portal: a list made here from
// what the system of the tickets says, without the messages. A customer
// chosen by hand (Discord) does not count: a mistake would show someone the
// words of another.

const clientTicketsEvery = 5 * time.Minute

func ticketSource(r core.TicketReader) string { return r.System() + ":" + r.Name() }

func (s *Server) customerDesks() []core.CustomerDesk {
	op, ok := s.Operator.(ticketSources)
	if !ok {
		return nil
	}
	var out []core.CustomerDesk
	for _, r := range op.TicketReaders() {
		if d, ok := r.(core.CustomerDesk); ok {
			out = append(out, d)
		}
	}
	return out
}

// ticketDesks lists the systems that can be shown, and those already set.
func (s *Server) ticketDesks(set []tenant.Panel) []tenant.Panel {
	out := slices.Clone(set)
	for _, d := range s.customerDesks() {
		if src := ticketSource(d); !slices.ContainsFunc(out, func(p tenant.Panel) bool { return p.Source == src }) {
			out = append(out, tenant.Panel{Source: src})
		}
	}
	slices.SortFunc(out, func(a, b tenant.Panel) int { return strings.Compare(a.Source, b.Source) })
	return out
}

// WatchClientTickets keeps these lists up to date until ctx ends.
func (s *Server) WatchClientTickets(ctx context.Context) {
	t := time.NewTicker(clientTicketsEvery)
	defer t.Stop()
	for {
		if err := s.publishTickets(ctx); err != nil && ctx.Err() == nil {
			s.Logf("espace client : tickets non préparés : %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) publishTickets(ctx context.Context) error {
	ts, ok := s.portalStore()
	if !ok {
		return nil
	}
	set, err := ts.PortalSettings(ctx)
	if err != nil || !set.Open || len(set.Tickets) == 0 {
		return err
	}
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return err
	}
	now := s.Now().UTC().Truncate(time.Millisecond)
	customers, err := ts.OwnedCustomers(ctx, now)
	if err != nil {
		return err
	}
	ix := tenant.NewIndex(inv, nil, nil)
	for _, f := range s.ticketFeeds(ctx, ticketTimeout) {
		desk, ok := f.reader.(core.CustomerDesk)
		source := ticketSource(f.reader)
		page := set.TicketDesk(source)
		// After a failed reading the former list stays, until it expires.
		if !ok || page == "" || f.err != nil || f.at.IsZero() {
			continue
		}
		mine := map[string][]core.Ticket{}
		for _, t := range f.list.Tickets {
			mine[t.CustomerRef] = append(mine[t.CustomerRef], t)
		}
		for _, c := range customers {
			if !strings.HasPrefix(c, source+":") { // of another system
				continue
			}
			view, err := ix.View(tenant.Access{Customer: c, Rights: tenant.OwnerRights()}, now)
			if errors.Is(err, tenant.ErrNoCustomer) {
				continue
			}
			if err != nil {
				return err
			}
			out := tenant.Tickets{Customer: c, Source: source, At: f.at.UTC(), ExpiresAt: f.at.Add(tenant.TicketsTTL).UTC()}
			for _, t := range mine[c] {
				x := tenant.Ticket{ID: t.Ref.ID, Subject: t.Subject, Status: t.Status, URL: desk.CustomerTicketURL(page, t), OpenedAt: t.OpenedAt.UTC(), UpdatedAt: latest(t.OpenedAt, t.UpdatedAt).UTC()}
				if sv, ok := view.Service(tenant.ID(t.ServiceRef)); ok {
					x.Service = sv.ID
				}
				out.List = append(out.List, x)
			}
			slices.SortStableFunc(out.List, func(a, b tenant.Ticket) int {
				if over := a.Status == core.TicketClosed; over != (b.Status == core.TicketClosed) {
					if over {
						return 1
					}
					return -1
				}
				return b.UpdatedAt.Compare(a.UpdatedAt)
			})
			out.List = out.List[:min(len(out.List), tenant.MaxTickets)]
			if err := ts.SaveClientTickets(ctx, out); err != nil {
				return err
			}
		}
	}
	return nil
}
