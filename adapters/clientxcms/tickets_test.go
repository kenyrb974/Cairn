package clientxcms

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

func ticketAPI(t *testing.T, status int) *Adapter {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write: %s %s", r.Method, r.URL)
		}
		if status != http.StatusOK {
			http.Error(w, "forbidden", status)
			return
		}
		q, file := r.URL.Query(), ""
		switch r.URL.Path {
		case "/api/application/tickets":
			switch q.Get("filter[status]") {
			case "open,answered":
				file = "tickets_open_page" + q.Get("page") + ".json"
			case "closed":
				file = "tickets_closed_page" + q.Get("page") + ".json"
			}
			if q.Get("sort") != "-updated_at" || q.Get("include") != "department" {
				t.Errorf("query = %v", q)
			}
		case "/api/application/tickets/41":
			file = "ticket_41.json"
		}
		if file == "" {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(edgeCases, file))
	}))
	t.Cleanup(srv.Close)
	return New("main", srv.URL, "test-token")
}

func TestTickets(t *testing.T) {
	a := ticketAPI(t, http.StatusOK)
	list, err := a.Tickets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tickets) != 3 || list.Cut {
		t.Fatalf("list = %+v", list)
	}
	x := list.Tickets[0]
	if x.Status != core.TicketWaiting || x.CustomerRef != "clientxcms:main:1" || x.ServiceRef != "clientxcms:main:101" || x.Department != "Technique" ||
		x.URL != a.baseURL+"/admin/helpdesk/tickets/41" || x.UpdatedAt.Hour() != 15 {
		t.Errorf("ticket = %+v", x)
	}
	// An erased customer, and an invoice, which is not a service.
	if y := list.Tickets[1]; y.CustomerRef != "" || y.ServiceRef != "" || y.Status != core.TicketAnswered {
		t.Errorf("ticket = %+v", y)
	}
	if z := list.Tickets[2]; z.Status != core.TicketClosed {
		t.Errorf("ticket = %+v", z)
	}

	c, err := a.Conversation(context.Background(), x)
	if err != nil {
		t.Fatal(err)
	}
	m := c.Messages
	if len(m) != 3 || m[0].Author != "Alice Martin" || m[0].Side != core.SideCustomer || !slices.Equal(m[0].Files, []string{"capture.png", "latest.log"}) {
		t.Fatalf("messages = %+v", m)
	}
	if m[1].Author != "sam" || m[1].Side != core.SideStaff || m[2].Author != "" || m[2].Side != core.SideStaff {
		t.Errorf("messages = %+v", m)
	}
}

func TestTicketsRefused(t *testing.T) {
	a := ticketAPI(t, http.StatusForbidden)
	if _, err := a.Tickets(context.Background()); !errors.Is(err, core.ErrTicketRights) {
		t.Errorf("list: %v", err)
	}
	if _, err := a.Conversation(context.Background(), core.Ticket{Ref: a.ref(41)}); !errors.Is(err, core.ErrTicketRights) {
		t.Errorf("conversation: %v", err)
	}
}
