package web

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

type fakeDesk struct{ *fakeTickets }

func (fakeDesk) CustomerTicketURL(desk string, t core.Ticket) string { return desk + "/" + t.Ref.ID }

func TestClientTickets(t *testing.T) {
	s, st, _, h := liveServer(t)
	xcms, discord := demoTickets(demoNow)
	s.Operator = ticketOperator{Operator: s.Operator, readers: []core.TicketReader{fakeDesk{xcms}, discord}}
	ctx := t.Context()
	const alice, source = "clientxcms:main:1", "clientxcms:main"
	for _, c := range []string{alice, "clientxcms:main:2"} {
		if err := st.CreateClientAccess(ctx, tenant.Access{ID: c, Account: c, Customer: c, Rights: tenant.OwnerRights(), CreatedAt: s.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	of := func(customer string) []tenant.Tickets {
		t.Helper()
		if err := s.publishTickets(ctx); err != nil {
			t.Fatal(err)
		}
		list, err := st.ClientTickets(ctx, customer)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	_, body := b.get(portalSet)
	if !strings.Contains(body, `name="tickets:clientxcms:main"`) || strings.Contains(body, "tickets:discord") {
		t.Error("the settings must offer the systems that know their customers, and no other")
	}
	form := url.Values{"open": {"1"}, "title": {"T"}, "public_url": {"https://clients.example.com"}}
	b.post(portalSet, portalSet, form)
	if n := of(alice); len(n) != 0 {
		t.Fatalf("not asked for: %+v", n)
	}
	form.Set("tickets:"+source, "https://www.example.com/client/support/")
	b.post(portalSet, portalSet, form)
	list := of(alice)
	if len(list) != 1 || len(list[0].List) != 1 {
		t.Fatalf("alice: %+v", list)
	}
	if x := list[0].List[0]; x.ID != "41" || x.URL != "https://www.example.com/client/support/41" || x.Service != tenant.ID("clientxcms:main:101") || x.Status != core.TicketWaiting {
		t.Errorf("ticket: %+v", x)
	}
	// Ticket 38 of customer 2 names a service of Alice: not shown with it.
	if l := of("clientxcms:main:2"); len(l) != 1 || len(l[0].List) != 1 || l[0].List[0].Service != "" {
		t.Errorf("another customer: %+v", l)
	}
	xcms.err = errors.New("down")
	s.ticketCache.mu.Lock()
	for _, f := range s.ticketCache.feeds {
		f.tried = time.Time{}
	}
	s.ticketCache.mu.Unlock()
	xcms.list = core.TicketList{}
	if l := of(alice); len(l) != 1 || len(l[0].List) != 1 {
		t.Errorf("a broken source erases the list: %+v", l)
	}
	form.Set("tickets:"+source, "")
	b.post(portalSet, portalSet, form)
	if l := of(alice); len(l) != 0 {
		t.Errorf("no longer shown, still kept: %+v", l)
	}
}
