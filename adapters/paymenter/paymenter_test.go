package paymenter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const token = "PAYMtest"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../../testdata/paymenter/v1/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// server answers GET requests from fixtures, by path and page.
func server(t *testing.T, files map[string]string) *Adapter {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("reading sent a %s", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		q := r.URL.Query()
		key := strings.TrimPrefix(r.URL.Path, "/api/v1/admin/")
		if v := q.Get("filter[status]"); v != "" {
			key += "/" + v
		}
		if q.Get("page") != "" {
			key += "?" + q.Get("page")
		}
		name, ok := files[key]
		if !ok {
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write(fixture(t, name))
	}))
	t.Cleanup(srv.Close)
	return New("main", srv.URL+"/", token, "pterodactyl")
}

func TestCollect(t *testing.T) {
	a := server(t, map[string]string{"users?1": "users_page1.json", "users?2": "users_page2.json", "services?1": "services_page1.json", "services?2": "services_page2.json"})
	p, err := a.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Customers) != 4 || p.Customers[0].Name != "Alice Martin" || p.Customers[0].Email != "client0@example.com" || p.Customers[2].Name != "" {
		t.Errorf("customers = %+v", p.Customers)
	}
	if len(p.Services) != 5 {
		t.Fatalf("services = %+v", p.Services)
	}
	s := p.Services[0]
	if s.Ref.String() != "paymenter:main:1" || s.CustomerID != "1" || s.CustomerEmail != "client0@example.com" || s.Product != "1" || s.Name != "Minecraft 4 Go #1" ||
		s.Status != core.StatusActive || s.PanelType != "pterodactyl" || s.DueDate.Format(time.DateOnly) != "2027-01-15" || s.CreatedAt.IsZero() {
		t.Errorf("service = %+v", s)
	}
	for i, want := range []core.ServiceStatus{core.StatusActive, core.StatusSuspended, core.StatusCancelled, core.StatusPending, core.StatusActive} {
		if p.Services[i].Status != want {
			t.Errorf("service %d is %s", i+1, p.Services[i].Status)
		}
	}
	// Its product was deleted, and it never ends.
	if s := p.Services[4]; s.Product != "" || s.Name != "#5" || !s.DueDate.IsZero() || s.CustomerEmail != "client2@example.com" {
		t.Errorf("service = %+v", s)
	}
}

// Paymenter writes the midnight of its own time zone in UTC.
func TestDueDateInAnotherTimeZone(t *testing.T) {
	a := New("main", "https://clients.example.com", token, "")
	for in, want := range map[string]string{"2027-01-14T23:00:00.000000Z": "2027-01-15", "2027-01-15T05:00:00.000000Z": "2027-01-15", "2027-01-15T00:00:00.000000Z": "2027-01-15"} {
		s, err := a.toService(resource{ID: "1", Attributes: json.RawMessage(`{"status":"active","expires_at":"` + in + `"}`)})
		if err != nil || !s.DueDate.Equal(s.DueDate.Truncate(24*time.Hour)) || s.DueDate.Format(time.DateOnly) != want {
			t.Errorf("%s: %s, %v", in, s.DueDate, err)
		}
	}
}

func TestErrors(t *testing.T) {
	answer := func(code int, body string) *Adapter {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if code == http.StatusBadRequest && strings.HasSuffix(r.URL.Path, "/users") {
				fmt.Fprint(w, `{"data":[]}`)
				return
			}
			w.WriteHeader(code)
			fmt.Fprint(w, body)
		}))
		t.Cleanup(srv.Close)
		c := httpx.New(map[string]string{"Authorization": "Bearer " + token})
		c.MaxRetries = 0
		return New("main", srv.URL, token, "").WithClient(c)
	}
	for code, body := range map[int]string{401: `{}`, 403: `{"message":"This action is unauthorized."}`, 500: ``, 200: `<html>`, 400: `{}`} {
		p, err := answer(code, body).Collect(context.Background())
		if err == nil || p != nil {
			t.Errorf("%d: %+v, %v", code, p, err)
			continue
		}
		if strings.Contains(err.Error(), token) {
			t.Errorf("%d: the token is in the error", code)
		}
		if code == 400 && !strings.Contains(err.Error(), "admin.products.view") {
			t.Errorf("400: the missing right is not named: %v", err)
		}
	}
	for _, code := range []int{400, 403} {
		if _, err := answer(code, `{}`).Tickets(context.Background()); !errors.Is(err, core.ErrTicketRights) {
			t.Errorf("tickets, %d: %v", code, err)
		}
	}
}

func TestTickets(t *testing.T) {
	a := server(t, map[string]string{"tickets/open,replied?1": "tickets_open.json", "tickets/closed?1": "tickets_closed.json",
		"tickets/1": "ticket.json", "ticket-messages?1": "messages.json"})
	l, err := a.Tickets(context.Background())
	if err != nil || len(l.Tickets) != 3 || l.Cut {
		t.Fatalf("%+v, %v", l, err)
	}
	by := map[string]core.Ticket{}
	for _, x := range l.Tickets {
		by[x.Ref.ID] = x
	}
	x := by["1"]
	if x.Status != core.TicketWaiting || by["2"].Status != core.TicketAnswered || by["3"].Status != core.TicketClosed {
		t.Errorf("statuses: %+v", l.Tickets)
	}
	if x.CustomerRef != "paymenter:main:1" || x.Priority != "high" || x.Department != "Support" || !strings.HasSuffix(x.URL, "/admin/tickets/1/edit") || x.OpenedAt.IsZero() {
		t.Errorf("ticket = %+v", x)
	}
	if u := a.CustomerTicketURL("https://clients.example.com/tickets", x); u != "https://clients.example.com/tickets/1" {
		t.Error(u)
	}
	c, err := a.Conversation(context.Background(), x)
	if err != nil || len(c.Messages) != 2 || c.Cut {
		t.Fatalf("%+v, %v", c, err)
	}
	if m := c.Messages[0]; m.Side != core.SideCustomer || m.Author != "Alice Martin" || len(m.Files) != 1 || m.Files[0] != "latest.log" || m.At.IsZero() {
		t.Errorf("message = %+v", m)
	}
	if m := c.Messages[1]; m.Side != core.SideStaff || m.Author != "Equipe Une" || m.Text != "On regarde." {
		t.Errorf("message = %+v", m)
	}
	if ids := newest([]string{"9", "101", "10"}, 2); ids[0] != "10" || ids[1] != "101" {
		t.Errorf("newest = %v", ids)
	}
}

func TestSuspend(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(b)))
		if r.Method == http.MethodGet {
			w.Write(fixture(t, "service.json"))
			return
		}
		w.WriteHeader(http.StatusInternalServerError) // never sent again
	}))
	defer srv.Close()
	a := New("main", srv.URL, token, "")
	if err := a.Suspend(context.Background(), "2"); err == nil {
		t.Error("an error is hidden")
	}
	a.Unsuspend(context.Background(), "2")
	s, err := a.Service(context.Background(), "2")
	if err != nil || s.Status != core.StatusSuspended {
		t.Errorf("%+v, %v", s, err)
	}
	if want := `PATCH /api/v1/admin/services/2 {"status":"suspended"}|PATCH /api/v1/admin/services/2 {"status":"active"}|GET /api/v1/admin/services/2 `; strings.Join(got, "|") != want {
		t.Errorf("sent %q", got)
	}
	for _, id := range []string{"", "0", "-1", "1/../2", "x"} {
		if a.Suspend(context.Background(), id) == nil {
			t.Errorf("id %q accepted", id)
		}
	}
	if len(got) != 3 {
		t.Error("a wrong id was sent")
	}
	if _, err := a.Service(context.Background(), "7"); err == nil {
		t.Error("another service was taken for the right one")
	}
}
