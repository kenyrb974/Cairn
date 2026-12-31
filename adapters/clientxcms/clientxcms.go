// Package clientxcms reads customers and services from a ClientXCMS
// instance through its Application API (/api/application).
//
// The link to game servers comes from the ClientXCMS Pterodactyl module:
// it stores the panel server id in service.data.server_id and sets the
// panel server's external_id to the service id (checked in
// ClientXCMS/module-pterodactyl).
package clientxcms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const perPage = 100 // API maximum

type Adapter struct {
	name    string
	baseURL string
	http    *httpx.Client

	customers httpx.Kept[customer]
}

func New(name, baseURL, token string) *Adapter {
	return &Adapter{
		name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		http: httpx.New(map[string]string{
			"Authorization": "Bearer " + token,
			"Accept":        "application/json",
		}),
	}
}

// WithClient replaces the HTTP client (tests).
func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }

func (a *Adapter) Name() string    { return a.name }
func (a *Adapter) System() string  { return "clientxcms" }
func (a *Adapter) Kind() core.Kind { return core.KindBilling }

// --- wire types (Laravel paginator) ---------------------------------------

type page[T any] struct {
	Data []T `json:"data"`
	Meta struct {
		CurrentPage int `json:"current_page"`
		LastPage    int `json:"last_page"`
		Total       int `json:"total"`
	} `json:"meta"`
	// Some Laravel versions put pagination at the top level.
	CurrentPage int `json:"current_page"`
	LastPage    int `json:"last_page"`
}

func (p page[T]) lastPage() int {
	if p.Meta.LastPage > 0 {
		return p.Meta.LastPage
	}
	return p.LastPage
}

type customer struct {
	ID        int    `json:"id"`
	Email     string `json:"email"`
	Firstname string `json:"firstname"`
	Lastname  string `json:"lastname"`
}

type service struct {
	ID         int             `json:"id"`
	CustomerID int             `json:"customer_id"`
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	ServerID   *int            `json:"server_id"`
	ProductID  *int            `json:"product_id"`
	Status     string          `json:"status"`
	ExpiresAt  *string         `json:"expires_at"`
	CreatedAt  string          `json:"created_at"`
	Data       json.RawMessage `json:"data"`
	Customer   *customer       `json:"customer"`
}

// --- collection -----------------------------------------------------------

// Collect lists customers and services. It only issues GET requests.
func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	p := &core.Partial{}

	customers, kept, err := a.allCustomers(ctx)
	if err != nil {
		return nil, fmt.Errorf("customers: %w", err)
	}

	services, err := fetchAll[service](ctx, a, "/api/application/services", url.Values{"include": {"customer"}})
	if err != nil {
		return nil, fmt.Errorf("services: %w", err)
	}
	known := make(map[int]customer, len(customers))
	for _, c := range customers {
		known[c.ID] = c
	}
	if kept {
		for _, s := range services {
			// One gone and one new leave the same number.
			if _, ok := known[s.CustomerID]; !ok && s.CustomerID > 0 {
				a.customers.Forget()
				if customers, _, err = a.allCustomers(ctx); err != nil {
					return nil, fmt.Errorf("customers: %w", err)
				}
				clear(known)
				for _, c := range customers {
					known[c.ID] = c
				}
				break
			}
		}
	}
	for _, s := range services {
		// A service comes with its customer as it is now.
		if c := s.Customer; c != nil && c.ID == s.CustomerID && c.Email != "" {
			if _, ok := known[c.ID]; ok {
				known[c.ID] = *c
			}
		}
	}
	emails := make(map[int]string, len(customers))
	for _, c := range customers {
		c = known[c.ID]
		emails[c.ID] = c.Email
		p.Customers = append(p.Customers, core.Customer{
			Ref:   a.ref(c.ID),
			Email: c.Email,
			Name:  strings.TrimSpace(c.Firstname + " " + c.Lastname),
		})
	}
	for _, s := range services {
		cs, err := a.toService(s, emails)
		if err != nil {
			return nil, fmt.Errorf("service %d: %w", s.ID, err)
		}
		p.Services = append(p.Services, cs)
	}
	return p, nil
}

func (a *Adapter) allCustomers(ctx context.Context) ([]customer, bool, error) {
	const path = "/api/application/customers"
	return a.customers.Get(ctx, func(ctx context.Context) (int, error) {
		var pg page[customer]
		err := a.http.GetJSON(ctx, a.baseURL+path+"?per_page=1&page=1", &pg)
		if err == nil {
			err = httpx.Listed(pg.Data)
		}
		return pg.Meta.Total, err
	}, func(ctx context.Context) ([]customer, error) { return fetchAll[customer](ctx, a, path, nil) })
}

func (a *Adapter) ref(id int) core.SourceRef {
	return core.SourceRef{System: "clientxcms", Instance: a.name, ID: strconv.Itoa(id)}
}

func (a *Adapter) toService(s service, emails map[int]string) (core.Service, error) {
	out := core.Service{
		Ref:           a.ref(s.ID),
		Name:          s.Name,
		Status:        core.ServiceStatus(s.Status),
		CustomerEmail: emails[s.CustomerID],
		PanelType:     s.Type,
	}
	if s.Customer != nil && s.Customer.Email != "" {
		out.CustomerEmail = s.Customer.Email
	}
	if s.CustomerID > 0 {
		out.CustomerID = strconv.Itoa(s.CustomerID)
	}
	if s.ProductID != nil {
		out.Product = strconv.Itoa(*s.ProductID)
	}
	if s.ExpiresAt != nil && *s.ExpiresAt != "" {
		t, err := parseTime(*s.ExpiresAt)
		if err != nil {
			return out, fmt.Errorf("expires_at: %w", err)
		}
		out.DueDate = t
	}
	// Only used for statistics: an unknown format must not lose the service.
	out.CreatedAt, _ = parseTime(s.CreatedAt)
	out.ServerHint = serverHint(s.Data)
	return out, nil
}

// serverHint reads data.server_id, which the module stores as a number or
// a string. Anything else is ignored: data is module-specific.
func serverHint(raw json.RawMessage) string {
	if len(raw) == 0 || raw[0] != '{' {
		return ""
	}
	var d map[string]json.RawMessage
	if json.Unmarshal(raw, &d) != nil {
		return ""
	}
	v, ok := d["server_id"]
	if !ok {
		return ""
	}
	var n json.Number
	if json.Unmarshal(v, &n) == nil {
		return n.String()
	}
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	return ""
}

func parseTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unknown time format %q", s)
}

func fetchAll[T any](ctx context.Context, a *Adapter, path string, q url.Values) ([]T, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", strconv.Itoa(perPage))
	out, err := httpx.Pages(ctx, func(ctx context.Context, n int) ([]T, int, error) {
		q := maps.Clone(q)
		q.Set("page", strconv.Itoa(n))
		var pg page[T]
		err := a.http.GetJSON(ctx, a.baseURL+path+"?"+q.Encode(), &pg)
		if err == nil {
			err = httpx.Listed(pg.Data)
		}
		return pg.Data, pg.lastPage(), err
	})
	if errors.Is(err, httpx.ErrTooManyPages) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, err
}
