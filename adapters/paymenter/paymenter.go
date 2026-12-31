// Package paymenter reads customers, services and tickets from Paymenter
// through its admin API (/api/v1/admin, JSON:API), and can suspend a
// service. Checked in the source code of Paymenter 1.6.3 and against it.
//
// Its Pterodactyl extension sets the panel server's external_id to the
// service id. The API does not say which panel a service lives on.
//
// Permissions of the key: admin.users.view, admin.services.view and
// admin.products.view; admin.services.update to suspend;
// admin.tickets.view and admin.ticket_messages.view for the tickets.
//
// The API gives neither the date nor the means of a payment, nor what was
// paid of an invoice: no accounting is read from it.
package paymenter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const (
	perPage  = 100
	maxPages = 10000 // a server that always announces a next page
)

type Adapter struct {
	name, baseURL, panelType string
	http                     *httpx.Client
}

// New builds the adapter. panelType ("pterodactyl", "pelican" or "")
// tells which panel the services live on.
func New(name, baseURL, token, panelType string) *Adapter {
	return &Adapter{name: name, baseURL: strings.TrimRight(baseURL, "/"), panelType: panelType,
		http: httpx.New(map[string]string{"Authorization": "Bearer " + token, "Accept": "application/json"})}
}

// WithClient replaces the HTTP client (tests).
func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }

func (a *Adapter) Name() string    { return a.name }
func (a *Adapter) System() string  { return "paymenter" }
func (a *Adapter) Kind() core.Kind { return core.KindBilling }

func (a *Adapter) ref(id string) core.SourceRef {
	return core.SourceRef{System: "paymenter", Instance: a.name, ID: id}
}

// --- wire types (JSON:API) --------------------------------------------------

type resource struct {
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	Attributes    json.RawMessage `json:"attributes"`
	Relationships map[string]struct {
		Data json.RawMessage `json:"data"` // one, several or null
	} `json:"relationships"`
}

type link struct {
	ID string `json:"id"`
}

// one gives the id of a single related object, "" without one.
func (r resource) one(name string) string {
	var l link
	if json.Unmarshal(r.Relationships[name].Data, &l) != nil {
		return ""
	}
	return l.ID
}

func (r resource) many(name string) []string {
	var l []link
	if json.Unmarshal(r.Relationships[name].Data, &l) != nil {
		return nil
	}
	out := make([]string, 0, len(l))
	for _, x := range l {
		out = append(out, x.ID)
	}
	return out
}

type page struct {
	Data  []resource `json:"data"`
	Links struct {
		Next string `json:"next"`
	} `json:"links"`
	Included []resource `json:"included"`
}

type user struct {
	Firstname string `json:"first_name"`
	Lastname  string `json:"last_name"`
	Email     string `json:"email"`
}

func (u user) name() string { return strings.TrimSpace(u.Firstname + " " + u.Lastname) }

func toUser(r resource) (user, error) {
	var u user
	if err := json.Unmarshal(r.Attributes, &u); err != nil {
		return u, fmt.Errorf("user %s: %w", r.ID, err)
	}
	return u, nil
}

type service struct {
	Label     string  `json:"label"`
	Status    string  `json:"status"`
	ExpiresAt *string `json:"expires_at"`
	CreatedAt string  `json:"created_at"`
}

// --- reading ----------------------------------------------------------------

func (a *Adapter) url(path string, q url.Values) string {
	return a.baseURL + "/api/v1/admin/" + path + "?" + q.Encode()
}

// list reads the pages of a list, limit at most. The API gives no total:
// the address of the next page only tells that there is one, and is not
// followed, since behind a proxy it may be wrong.
func (a *Adapter) list(ctx context.Context, path string, q url.Values, size, limit int, each func(page) error) (more bool, err error) {
	q.Set("per_page", strconv.Itoa(size))
	for n := 1; n <= limit; n++ {
		q.Set("page", strconv.Itoa(n))
		var p page
		if err := a.http.GetJSON(ctx, a.url(path, q), &p); err != nil {
			return false, err
		}
		if err := httpx.Listed(p.Data); err != nil {
			return false, err
		}
		if err := each(p); err != nil {
			return false, err
		}
		if p.Links.Next == "" || len(p.Data) == 0 {
			return false, nil
		}
	}
	return true, nil
}

// Collect lists the users and the services. It only issues GET requests.
func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	p := &core.Partial{}
	more, err := a.list(ctx, "users", url.Values{"sort": {"id"}}, perPage, maxPages, func(pg page) error {
		for _, r := range pg.Data {
			u, err := toUser(r)
			if err != nil {
				return err
			}
			p.Customers = append(p.Customers, core.Customer{Ref: a.ref(r.ID), Email: u.Email, Name: u.name()})
		}
		return nil
	})
	if err != nil || more {
		return nil, fmt.Errorf("users: %w", orEndless(err))
	}
	more, err = a.list(ctx, "services", url.Values{"sort": {"id"}, "include": {"user,product"}}, perPage, maxPages, func(pg page) error {
		list, err := a.toServices(pg)
		p.Services = append(p.Services, list...)
		return err
	})
	if err != nil || more {
		return nil, fmt.Errorf("services: %w", orEndless(rightsOf(err)))
	}
	return p, nil
}

func orEndless(err error) error {
	if err == nil {
		return errors.New("the list has no end")
	}
	return err
}

// rightsOf explains the 400 of a key that may not read what is asked with
// the services.
func rightsOf(err error) error {
	var se *httpx.StatusError
	if errors.As(err, &se) && se.Code == http.StatusBadRequest {
		return fmt.Errorf("the key needs admin.users.view and admin.products.view: %w", err)
	}
	return err
}

func (a *Adapter) toServices(pg page) ([]core.Service, error) {
	emails := map[string]string{}
	for _, r := range pg.Included {
		if r.Type == "users" {
			u, err := toUser(r)
			if err != nil {
				return nil, err
			}
			emails[r.ID] = u.Email
		}
	}
	out := make([]core.Service, 0, len(pg.Data))
	for _, r := range pg.Data {
		s, err := a.toService(r)
		if err != nil {
			return nil, fmt.Errorf("service %s: %w", r.ID, err)
		}
		s.CustomerEmail = emails[s.CustomerID]
		out = append(out, s)
	}
	return out, nil
}

var statuses = map[string]core.ServiceStatus{
	"active":    core.StatusActive,
	"suspended": core.StatusSuspended,
	"pending":   core.StatusPending,
	"cancelled": core.StatusCancelled,
}

func (a *Adapter) toService(r resource) (core.Service, error) {
	var w service
	if err := json.Unmarshal(r.Attributes, &w); err != nil {
		return core.Service{}, err
	}
	s := core.Service{Ref: a.ref(r.ID), CustomerID: r.one("user"), Product: r.one("product"), Name: strings.TrimSpace(w.Label),
		Status: statuses[w.Status], PanelType: a.panelType}
	if s.Status == "" {
		s.Status = core.ServiceStatus(w.Status)
	}
	var err error
	if w.ExpiresAt != nil {
		var t time.Time
		if t, err = optionalTime(*w.ExpiresAt); err != nil {
			return s, fmt.Errorf("expires_at: %w", err)
		}
		if !t.IsZero() {
			// A date, given as the midnight of Paymenter's time zone in UTC.
			s.DueDate = t.Add(12 * time.Hour).Truncate(24 * time.Hour)
		}
	}
	if s.CreatedAt, err = optionalTime(w.CreatedAt); err != nil {
		return s, fmt.Errorf("created_at: %w", err)
	}
	return s, nil
}

func optionalTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t.UTC(), err
}

// --- actions ----------------------------------------------------------------

func (a *Adapter) serviceURL(id string) (string, error) {
	if n, err := strconv.Atoi(id); err != nil || n <= 0 {
		return "", fmt.Errorf("invalid service id %q", id)
	}
	return a.baseURL + "/api/v1/admin/services/" + id, nil
}

// Service re-reads one service.
func (a *Adapter) Service(ctx context.Context, id string) (core.Service, error) {
	u, err := a.serviceURL(id)
	if err != nil {
		return core.Service{}, err
	}
	var got struct {
		Data resource `json:"data"`
	}
	if err := a.http.GetJSON(ctx, u, &got); err != nil {
		return core.Service{}, err
	}
	if got.Data.ID != id {
		return core.Service{}, fmt.Errorf("service %s: another one was answered", id)
	}
	return a.toService(got.Data)
}

// Suspend changes the status of the service. Paymenter itself then does
// nothing on the panel: the caller checks the server and acts there.
// Once the customer pays, Paymenter puts both back by itself.
func (a *Adapter) Suspend(ctx context.Context, id string) error {
	return a.setStatus(ctx, id, "suspended")
}

// Unsuspend is the reverse of Suspend, with the same limit.
func (a *Adapter) Unsuspend(ctx context.Context, id string) error {
	return a.setStatus(ctx, id, "active")
}

func (a *Adapter) setStatus(ctx context.Context, id, status string) error {
	u, err := a.serviceURL(id)
	if err != nil {
		return err
	}
	return a.http.Patch(ctx, u, map[string]string{"status": status}, nil)
}
