package fossbilling

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const token = "FOSStest"

// server answers GET requests from fixtures, by method, status and page.
func server(t *testing.T, files map[string]string) *Adapter {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("reading sent a %s", r.Method)
		}
		if user, pass, _ := r.BasicAuth(); user != "admin" || pass != token {
			t.Error("wrong credentials")
		}
		q := r.URL.Query()
		key := strings.TrimPrefix(r.URL.Path, "/api/")
		key = strings.TrimPrefix(key, "admin/")
		for _, k := range []string{"status", "id", "code"} {
			if v := q.Get(k); v != "" {
				key += "/" + v
			}
		}
		if p := q.Get("page"); p != "" && p != "1" {
			key += "?" + p
		}
		name, ok := files[key]
		if !ok {
			t.Errorf("unexpected request %s (%s)", r.URL, key)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.HasPrefix(name, "{") {
			io.WriteString(w, name)
			return
		}
		b, err := os.ReadFile("../../testdata/fossbilling/v0.8/" + name + ".json")
		if err != nil {
			t.Error(err)
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return New("main", srv.URL+"/", token, "pterodactyl")
}

func day(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }

func TestCollect(t *testing.T) {
	a := server(t, map[string]string{"client/get_list": "clients_1", "client/get_list?2": "clients_2",
		"order/get_list": "orders_1", "order/get_list?2": "orders_2"})
	p, err := a.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Customers) != 2 || p.Customers[1].Ref.String() != "fossbilling:main:1" || p.Customers[1].Name != "Alice Martin" || p.Customers[1].Email != "alice@example.com" {
		t.Errorf("customers: %+v", p.Customers)
	}
	got := map[string]core.Service{}
	for _, s := range p.Services {
		got[s.Ref.ID] = s
	}
	for id, want := range map[string]core.ServiceStatus{"1": core.StatusActive, "2": core.StatusSuspended, "3": core.StatusCancelled, "4": core.StatusPending, "5": core.StatusActive} {
		if got[id].Status != want {
			t.Errorf("order %s: %q, want %q", id, got[id].Status, want)
		}
	}
	s := got["1"]
	if s.CustomerID != "1" || s.CustomerEmail != "alice@example.com" || s.Product != "2" || s.Name != "Minecraft 4 Go" || s.PanelType != "pterodactyl" ||
		!s.DueDate.Equal(time.Date(2027, 3, 15, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("order 1: %+v", s)
	}
}

func TestPayments(t *testing.T) {
	a := server(t, map[string]string{"invoice/get_list/paid": "invoices_paid", "invoice/get_list/refunded": "invoices_refunded",
		"invoice/transaction_get_list/processed": "transactions"})
	list, err := a.Payments(context.Background(), day(1))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]finance.Payment{}
	for _, p := range list {
		got[p.ExternalID] = p
	}
	// 3 is a deposit. 4 and 9 were paid with it: not a second time. 2 was
	// marked as paid by hand, without a transaction.
	want := map[string]finance.Cents{"1": 990, "3": 5000, "8": 2000, "1-refund": -990, "8-refund": -2000}
	if len(list) != len(want) {
		t.Errorf("%d payments, want %d: %+v", len(list), len(want), list)
	}
	for id, amount := range want {
		if got[id].Amount != amount {
			t.Errorf("payment %s: %s, want %s", id, got[id].Amount, amount)
		}
	}
	p := got["1"]
	if p.Source != "fossbilling:main" || p.Party != "Alice Martin" || p.Method != "Custom" || p.Reference != "00001" ||
		p.Date.IsZero() || !p.WallClock || len(p.Services) != 1 || p.Services[0] != "fossbilling:main:1" {
		t.Errorf("payment 1: %+v", p)
	}
	if list, err = a.Payments(context.Background(), day(31).AddDate(0, 0, 1)); err != nil || len(list) != 0 {
		t.Errorf("before the date asked: %v, %v", list, err)
	}
}

// Two payments of one invoice are both counted; one that did not pay it is too.
func TestPaymentsInParts(t *testing.T) {
	tx := func(id, invoice, at string) string {
		return `{"id":` + id + `,"invoice_id":` + invoice + `,"gateway":"PayPal","amount":"5.00","currency":"EUR","created_at":"2026-12-30 08:00:00","updated_at":"` + at + `"}`
	}
	a := server(t, map[string]string{
		"invoice/get_list/paid":     `{"result":{"pages":1,"list":[{"id":1,"currency":"EUR","currency_rate":"1.0","status":"paid","total":5,"paid_at":"2026-12-30 09:00:00"}]},"error":null}`,
		"invoice/get_list/refunded": `{"result":{"pages":0,"list":[]},"error":null}`,
		"invoice/get/7":             `{"result":{"id":7,"currency":"EUR","currency_rate":1,"status":"unpaid","total":9},"error":null}`,
		"currency/get/EUR":          "currency_EUR", "guest/currency/get/EUR": "currency_EUR",
		"invoice/transaction_get_list/processed": `{"result":{"pages":1,"list":[` + tx("3", "7", "2026-12-30 12:00:00") + "," + tx("2", "1", "2026-12-30 09:00:00") + "," + tx("1", "1", "2026-12-30 11:00:00") + `]},"error":null}`})
	list, err := a.Payments(context.Background(), day(1))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range list {
		if p.Amount != 500 {
			t.Errorf("%s: %s", p.ExternalID, p.Amount)
		}
		ids = append(ids, p.ExternalID)
	}
	if s := strings.Join(ids, " "); s != "1 1-1 7-3" { // the late one does not take the first place
		t.Errorf("ids: %s", s)
	}

	// An installation that wrote a part under the invoice's own id keeps it.
	book := func(held ...string) string {
		list, err := a.NewPayments(context.Background(), day(1), func(_, id string) bool { return slices.Contains(held, id) })
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, p := range list {
			ids = append(ids, p.ExternalID)
		}
		return strings.Join(ids, " ")
	}
	if s := book("7"); s != "1 1-1 7" {
		t.Errorf("part already in the ledger: %s", s)
	}
	if s := book("1-2"); s != "1-2 1 7-3" { // paid in full since
		t.Errorf("settled after a part: %s", s)
	}
}

func TestUnpaid(t *testing.T) {
	a := server(t, map[string]string{"invoice/get_list/unpaid": "invoices_unpaid",
		"invoice/transaction_get_list/processed": `{"result":{"pages":1,"list":[{"id":1,"invoice_id":5,"amount":"4.00","currency":"EUR","type":"payment"}]},"error":null}`,
		"guest/currency/get/EUR":                 "currency_EUR", "guest/currency/get/USD": "currency_USD"})
	list, err := a.Unpaid(context.Background(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]finance.OpenInvoice{}
	for _, i := range list {
		got[i.ExternalID] = i
	}
	// 6 is a draft. 4 € of 5 are already paid. 11 is 25 dollars, shown by FOSSBilling at a rate of 1.
	if len(got) != 2 || got["5"].Amount != 590 || got["11"].Amount != 2000 || !got["11"].Due.Equal(day(20)) || got["5"].Services[0] != "fossbilling:main:5" {
		t.Errorf("unpaid: %+v", got)
	}
}

func TestTickets(t *testing.T) {
	a := server(t, map[string]string{"support/ticket_get_list/open": "tickets_open", "support/ticket_get_list/on_hold": "tickets_on_hold",
		"support/ticket_get_list/closed": "tickets_closed", "support/ticket_get/1": "ticket"})
	list, err := a.Tickets(context.Background())
	if err != nil || list.Cut || len(list.Tickets) != 3 {
		t.Fatalf("tickets: %+v, %v", list, err)
	}
	for i, want := range []core.TicketStatus{core.TicketWaiting, core.TicketAnswered, core.TicketClosed} {
		if list.Tickets[i].Status != want {
			t.Errorf("ticket %d: %q, want %q", i, list.Tickets[i].Status, want)
		}
	}
	first := list.Tickets[0]
	if first.CustomerRef != "fossbilling:main:1" || first.ServiceRef != "fossbilling:main:1" || first.Department != "General" ||
		!strings.HasSuffix(first.URL, "/admin/support/ticket/1") || a.CustomerTicketURL("https://x/support", first) != "https://x/support/ticket/1" {
		t.Errorf("ticket: %+v", first)
	}
	talk, err := a.Conversation(context.Background(), first)
	if err != nil || len(talk.Messages) != 2 || talk.Messages[0].Side != core.SideStaff || talk.Messages[1].Side != core.SideCustomer ||
		talk.Messages[1].Author != "Alice Martin" || talk.Messages[1].Text != "Voici le journal" {
		t.Errorf("conversation: %+v, %v", talk, err)
	}
}

func TestErrors(t *testing.T) {
	a := server(t, map[string]string{"support/ticket_get_list/open": "no_right", "invoice/get_list/paid": "no_right", "order/get/999": "order_unknown", "order/get/1": "order", "order/get/2": "order"})
	ctx := context.Background()
	if _, err := a.Tickets(ctx); !errors.Is(err, core.ErrTicketRights) {
		t.Errorf("tickets without the right: %v", err)
	}
	var se *httpx.StatusError
	if _, err := a.Payments(ctx, time.Time{}); !errors.As(err, &se) || se.Code != http.StatusForbidden {
		t.Errorf("payments without the right: %v", err)
	}
	if _, err := a.Service(ctx, "999"); err == nil || !strings.Contains(err.Error(), "Order Not Found") {
		t.Errorf("unknown order: %v", err)
	}
	if s, err := a.Service(ctx, "1"); err != nil || s.Status != core.StatusActive {
		t.Errorf("order 1: %+v, %v", s, err)
	}
	if _, err := a.Service(ctx, "2"); err == nil {
		t.Error("the answer for another order was accepted")
	}
	if _, err := a.Service(ctx, "1/../2"); err == nil {
		t.Error("a strange id was sent")
	}
}

func TestSuspend(t *testing.T) {
	answer := `{"result":true,"error":null}`
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]int
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost || body["id"] != 5 || len(body) != 1 {
			t.Errorf("%s %v, %v", r.Method, body, err)
		}
		paths = append(paths, r.URL.Path)
		io.WriteString(w, answer)
	}))
	defer srv.Close()
	a := New("main", srv.URL, token, "")
	if err := errors.Join(a.Suspend(context.Background(), "5"), a.Unsuspend(context.Background(), "5")); err != nil {
		t.Fatal(err)
	}
	if s := strings.Join(paths, " "); s != "/api/admin/order/suspend /api/admin/order/unsuspend" {
		t.Error(s)
	}
	for _, answer = range []string{`{"result":null,"error":{"message":"Only active orders can be suspended","code":0}}`, `{"result":false,"error":null}`, `{}`} {
		if a.Suspend(context.Background(), "5") == nil {
			t.Errorf("%s was taken for a success", answer)
		}
	}
}
