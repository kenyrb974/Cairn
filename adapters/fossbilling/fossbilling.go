// Package fossbilling reads customers, orders, invoices and tickets from
// FOSSBilling through its admin API (/api/admin), and can suspend an order.
// Checked in the source code of FOSSBilling 0.8.9 and against it.
//
// The key is the API key of a staff member and has the rights of their
// groups: client.view and order.view; order.manage to suspend; invoice.view
// and invoice.manage_transactions for the payments; support.view for the
// tickets.
//
// FOSSBilling knows no game panel: an order is tied to its server by
// external_id when an extension sets it, else by hand in Cairn.
package fossbilling

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const maxPages = 10000 // a server that always announces more

// pageSize is what one request asks for: FOSSBilling allows 500, and 1000
// requests an hour. Tests make it smaller.
var pageSize = 500

type Adapter struct {
	name, baseURL, panelType string
	http                     *httpx.Client
}

// New builds the adapter. panelType ("pterodactyl", "pelican" or "")
// tells which panel the services live on.
func New(name, baseURL, token, panelType string) *Adapter {
	req := http.Request{Header: http.Header{}}
	req.SetBasicAuth("admin", token) // the role, not a name
	return &Adapter{name: name, baseURL: strings.TrimRight(baseURL, "/"), panelType: panelType,
		http: httpx.New(map[string]string{"Authorization": req.Header.Get("Authorization"), "Accept": "application/json"})}
}

// WithClient replaces the HTTP client (tests).
func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }

func (a *Adapter) Name() string    { return a.name }
func (a *Adapter) System() string  { return "fossbilling" }
func (a *Adapter) Kind() core.Kind { return core.KindBilling }

func (a *Adapter) ref(n num) core.SourceRef {
	return core.SourceRef{System: "fossbilling", Instance: a.name, ID: n.String()}
}

// --- wire types ---------------------------------------------------------------

// num is an id: FOSSBilling gives the same one as a number or as text.
type num int

func (n num) String() string { return strconv.Itoa(int(n)) }

func (n *num) UnmarshalJSON(b []byte) error {
	b = bytes.Trim(b, `"`)
	if len(b) == 0 || string(b) == "null" {
		*n = 0
		return nil
	}
	v, err := strconv.Atoi(string(b))
	*n = num(v)
	return err
}

// amount is a number that FOSSBilling also gives as text.
type amount float64

func (a *amount) UnmarshalJSON(b []byte) error {
	b = bytes.Trim(b, `"`)
	if len(b) == 0 || string(b) == "null" {
		*a = 0
		return nil
	}
	v, err := strconv.ParseFloat(string(b), 64)
	if err == nil && (math.IsInf(v, 0) || math.IsNaN(v)) {
		err = fmt.Errorf("invalid number %q", b)
	}
	*a = amount(v)
	return err
}

// stamp is a moment, in the time zone of FOSSBilling: UTC unless it was
// changed in its configuration file.
type stamp struct{ time.Time }

func (s *stamp) UnmarshalJSON(b []byte) error {
	var v string
	if err := json.Unmarshal(b, &v); err != nil || v == "" || strings.HasPrefix(v, "0000") {
		return err // null leaves v empty
	}
	t, err := time.Parse(time.DateTime, v)
	s.Time = t
	return err
}

func (s stamp) day() time.Time { return s.Truncate(24 * time.Hour) }

type client struct {
	ID        num    `json:"id"`
	Email     string `json:"email"`
	Firstname string `json:"first_name"`
	Lastname  string `json:"last_name"`
	Company   string `json:"company"`
}

func (c client) name() string {
	if n := strings.TrimSpace(c.Firstname + " " + c.Lastname); n != "" {
		return n
	}
	return c.Company
}

type order struct {
	ID        num    `json:"id"`
	ClientID  num    `json:"client_id"`
	ProductID num    `json:"product_id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	ExpiresAt stamp  `json:"expires_at"`
	CreatedAt stamp  `json:"created_at"`
	Client    owner  `json:"client"`
}

// owner is a client, or an empty list when it was deleted.
type owner struct{ client }

func (o *owner) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || b[0] != '{' {
		return nil
	}
	return json.Unmarshal(b, &o.client)
}

// --- requests -----------------------------------------------------------------

// answer wraps every reply. Most errors come with the status 200.
type answer[T any] struct {
	Result T `json:"result"`
	Error  *struct {
		Message string `json:"message"`
		Code    int    `json:"code"`
	} `json:"error"`
}

const noAccess = 725 // the staff member may not open the module

func get[T any](ctx context.Context, a *Adapter, method string, q url.Values) (out T, err error) {
	u := a.baseURL + "/api/admin/" + method
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var got answer[T]
	if err := a.http.GetJSON(ctx, u, &got); err != nil {
		return out, err
	}
	return got.Result, got.failure("GET " + u)
}

func (r answer[T]) failure(label string) error {
	switch {
	case r.Error == nil:
		return nil
	case r.Error.Code == noAccess:
		return &httpx.StatusError{Code: http.StatusForbidden, URL: label, Body: r.Error.Message}
	}
	return fmt.Errorf("%s: %s", label, strings.Join(strings.Fields(r.Error.Message), " "))
}

type page[T any] struct {
	Pages num `json:"pages"`
	List  []T `json:"list"`
}

// list reads the pages of a list, newest first, limit at most. Something
// created meanwhile pushes the rest down: what comes twice is given once.
func list[T any](ctx context.Context, a *Adapter, method string, q url.Values, limit int, id func(T) num) (out []T, more bool, err error) {
	seen := map[num]bool{}
	if q == nil {
		q = url.Values{}
	}
	if !q.Has("per_page") {
		q.Set("per_page", strconv.Itoa(pageSize))
	}
	for n := 1; n <= limit; n++ {
		q.Set("page", strconv.Itoa(n))
		p, err := get[page[T]](ctx, a, method, q)
		if err != nil {
			return nil, false, err
		}
		if err := httpx.Listed(p.List); err != nil {
			return nil, false, err
		}
		for _, x := range p.List {
			if !seen[id(x)] {
				seen[id(x)] = true
				out = append(out, x)
			}
		}
		if n >= int(p.Pages) || len(p.List) == 0 {
			return out, false, nil
		}
	}
	return out, true, nil
}

// every is list to the end.
func every[T any](ctx context.Context, a *Adapter, method string, q url.Values, id func(T) num) ([]T, error) {
	out, more, err := list(ctx, a, method, q, maxPages, id)
	if err == nil && more {
		err = errors.New("the list has no end")
	}
	return out, err
}

// --- reading ------------------------------------------------------------------

// Collect lists the clients and the orders. It only issues GET requests.
// Add-ons are listed when FOSSBilling itself shows them among the orders.
func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	clients, err := every(ctx, a, "client/get_list", nil, func(c client) num { return c.ID })
	if err != nil {
		return nil, fmt.Errorf("clients: %w", err)
	}
	orders, err := every(ctx, a, "order/get_list", nil, func(o order) num { return o.ID })
	if err != nil {
		return nil, fmt.Errorf("orders: %w", err)
	}
	p := &core.Partial{}
	for _, c := range clients {
		p.Customers = append(p.Customers, core.Customer{Ref: a.ref(c.ID), Email: c.Email, Name: c.name()})
	}
	for _, o := range orders {
		p.Services = append(p.Services, a.toService(o))
	}
	return p, nil
}

var statuses = map[string]core.ServiceStatus{
	"active":        core.StatusActive,
	"suspended":     core.StatusSuspended,
	"canceled":      core.StatusCancelled,
	"pending_setup": core.StatusPending,
	"failed_setup":  core.StatusPending,
}

func (a *Adapter) toService(o order) core.Service {
	s := core.Service{Ref: a.ref(o.ID), CustomerID: o.ClientID.String(), CustomerEmail: o.Client.Email, Product: o.ProductID.String(),
		Name: strings.TrimSpace(o.Title), Status: statuses[o.Status], PanelType: a.panelType, CreatedAt: o.CreatedAt.Time}
	if s.Status == "" {
		s.Status = core.ServiceStatus(o.Status) // failed_renew
	}
	if !o.ExpiresAt.IsZero() {
		s.DueDate = o.ExpiresAt.day()
	}
	return s
}

// --- actions ------------------------------------------------------------------

func positive(id string) (int, error) {
	n, err := strconv.Atoi(id)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid id %q", id)
	}
	return n, nil
}

// Service re-reads one order.
func (a *Adapter) Service(ctx context.Context, id string) (core.Service, error) {
	n, err := positive(id)
	if err != nil {
		return core.Service{}, err
	}
	o, err := get[order](ctx, a, "order/get", url.Values{"id": {strconv.Itoa(n)}})
	if err != nil {
		return core.Service{}, err
	}
	if int(o.ID) != n {
		return core.Service{}, fmt.Errorf("order %d: another one was answered", n)
	}
	return a.toService(o), nil
}

// Suspend suspends the order. FOSSBilling then acts on the hosting panels
// it knows, never on a game panel: the caller checks the server.
func (a *Adapter) Suspend(ctx context.Context, id string) error { return a.act(ctx, "suspend", id) }

// Unsuspend is the reverse of Suspend, with the same limit.
func (a *Adapter) Unsuspend(ctx context.Context, id string) error {
	return a.act(ctx, "unsuspend", id)
}

func (a *Adapter) act(ctx context.Context, what, id string) error {
	n, err := positive(id)
	if err != nil {
		return err
	}
	u := a.baseURL + "/api/admin/order/" + what
	var got answer[json.RawMessage]
	if err := a.http.Post(ctx, u, map[string]int{"id": n}, &got); err != nil {
		return err
	}
	if err := got.failure("POST " + u); err != nil {
		return err
	}
	if string(got.Result) != "true" {
		return fmt.Errorf("POST %s: not confirmed", u)
	}
	return nil
}
