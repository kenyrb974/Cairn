// Package whmcs reads clients and services from WHMCS through its public
// HTTP API (includes/api.php) and can suspend / unsuspend services with
// ModuleSuspend / ModuleUnsuspend. No WHMCS code is used.
//
// WHMCS uses POST for every call. Reads go through a fixed allowlist of
// read-only actions; writes through a separate, never retried path.
//
// The Pterodactyl WHMCS module (pterodactyl/whmcs) sets the panel server's
// external_id to the WHMCS service id and stores "ip:port" in dedicatedip.
//
// Minimal API role: GetClients, GetClientsProducts, and ModuleSuspend /
// ModuleUnsuspend only if actions are used. Restrict the credential by IP.
package whmcs

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const pageSize = 250

// readActions is the allowlist used by Collect and Service.
var readActions = map[string]bool{"GetClients": true, "GetClientsProducts": true, "GetInvoices": true, "GetInvoice": true}

type Adapter struct {
	name       string
	endpoint   string
	identifier string
	secret     string
	panelType  string
	http       *httpx.Client

	clients httpx.Kept[client]
}

// New builds the adapter. panelType ("pterodactyl", "pelican" or "")
// tells which panel the services live on, since WHMCS does not say it.
func New(name, baseURL, identifier, secret, panelType string) *Adapter {
	return &Adapter{
		name:       name,
		endpoint:   strings.TrimRight(baseURL, "/") + "/includes/api.php",
		identifier: identifier,
		secret:     secret,
		panelType:  panelType,
		http:       httpx.New(map[string]string{"Accept": "application/json"}),
	}
}

func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }
func (a *Adapter) Name() string                        { return a.name }
func (a *Adapter) System() string                      { return "whmcs" }
func (a *Adapter) Kind() core.Kind                     { return core.KindBilling }

// flexInt accepts WHMCS numbers sent as strings or numbers.
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	n, err := strconv.Atoi(s)
	*f = flexInt(n)
	return err
}

type status struct {
	Result  string `json:"result"`
	Message string `json:"message"`
}

type clientsResp struct {
	status
	TotalResults flexInt `json:"totalresults"`
	NumReturned  flexInt `json:"numreturned"`
	Clients      struct {
		Client []client `json:"client"`
	} `json:"clients"`
}

type product struct {
	ID          flexInt `json:"id"`
	ClientID    flexInt `json:"clientid"`
	PID         flexInt `json:"pid"`
	Name        string  `json:"name"`
	GroupName   string  `json:"groupname"`
	Domain      string  `json:"domain"`
	DedicatedIP string  `json:"dedicatedip"`
	AssignedIPs string  `json:"assignedips"`
	NextDueDate string  `json:"nextduedate"`
	RegDate     string  `json:"regdate"`
	Status      string  `json:"status"`
}

type productsResp struct {
	status
	TotalResults flexInt `json:"totalresults"`
	NumReturned  flexInt `json:"numreturned"`
	Products     struct {
		Product []product `json:"product"`
	} `json:"products"`
}

// WHMCS returns "products": "" (a string) when there is nothing; tolerate it.
func (p *productsResp) UnmarshalJSON(b []byte) error {
	type alias productsResp
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if v, ok := raw["products"]; ok && len(v) > 0 && v[0] != '{' {
		delete(raw, "products")
		b, _ = json.Marshal(raw)
	}
	return json.Unmarshal(b, (*alias)(p))
}

func (c *clientsResp) UnmarshalJSON(b []byte) error {
	type alias clientsResp
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if v, ok := raw["clients"]; ok && len(v) > 0 && v[0] != '{' {
		delete(raw, "clients")
		b, _ = json.Marshal(raw)
	}
	return json.Unmarshal(b, (*alias)(c))
}

func (a *Adapter) form(action string, extra url.Values) url.Values {
	f := url.Values{}
	for k, v := range extra {
		f[k] = v
	}
	f.Set("identifier", a.identifier)
	f.Set("secret", a.secret)
	f.Set("action", action)
	f.Set("responsetype", "json")
	return f
}

func (a *Adapter) read(ctx context.Context, action string, extra url.Values, out interface{ err() error }) error {
	if !readActions[action] {
		return fmt.Errorf("whmcs: %s is not an allowed read action", action)
	}
	if err := a.http.PostFormRead(ctx, a.endpoint, "action="+action, a.form(action, extra), out); err != nil {
		return err
	}
	return out.err()
}

func (s status) err() error {
	if s.Result != "success" {
		if s.Message == "" {
			s.Message = "unknown error"
		}
		return fmt.Errorf("whmcs: %s", s.Message)
	}
	return nil
}

type client struct {
	ID        flexInt `json:"id"`
	Firstname string  `json:"firstname"`
	Lastname  string  `json:"lastname"`
	Company   string  `json:"companyname"`
	Email     string  `json:"email"`
}

func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	p := &core.Partial{}
	clients, kept, err := a.allClients(ctx)
	if err != nil {
		return nil, fmt.Errorf("clients: %w", err)
	}
	products, err := pages(ctx, func(ctx context.Context, start, num int) ([]product, int, error) {
		var r productsResp
		err := a.read(ctx, "GetClientsProducts", url.Values{"limitstart": {strconv.Itoa(start)}, "limitnum": {strconv.Itoa(num)}}, &r)
		return r.Products.Product, int(r.TotalResults), err
	})
	if err != nil {
		return nil, fmt.Errorf("services: %w", err)
	}
	emails := emailsOf(clients)
	if kept && slices.ContainsFunc(products, func(p product) bool { _, ok := emails[int(p.ClientID)]; return !ok && p.ClientID > 0 }) {
		// One gone and one new leave the same number.
		a.clients.Forget()
		if clients, _, err = a.allClients(ctx); err != nil {
			return nil, fmt.Errorf("clients: %w", err)
		}
		emails = emailsOf(clients)
	}
	for _, c := range clients {
		name := strings.TrimSpace(c.Firstname + " " + c.Lastname)
		if name == "" {
			name = c.Company
		}
		p.Customers = append(p.Customers, core.Customer{Ref: a.ref(int(c.ID)), Email: c.Email, Name: name})
	}
	for _, pr := range products {
		s, err := a.toService(pr, emails)
		if err != nil {
			return nil, fmt.Errorf("service %d: %w", pr.ID, err)
		}
		p.Services = append(p.Services, s)
	}
	return p, nil
}

func emailsOf(list []client) map[int]string {
	out := make(map[int]string, len(list))
	for _, c := range list {
		out[int(c.ID)] = c.Email
	}
	return out
}

func (a *Adapter) allClients(ctx context.Context) ([]client, bool, error) {
	get := func(ctx context.Context, start, num int) ([]client, int, error) {
		var r clientsResp
		err := a.read(ctx, "GetClients", url.Values{"limitstart": {strconv.Itoa(start)}, "limitnum": {strconv.Itoa(num)}, "orderby": {"id"}}, &r)
		return r.Clients.Client, int(r.TotalResults), err
	}
	return a.clients.Get(ctx, func(ctx context.Context) (int, error) {
		_, n, err := get(ctx, 0, 1)
		return n, err
	}, func(ctx context.Context) ([]client, error) { return pages(ctx, get) })
}

// pages reads a list by offset. Some installations give fewer objects than
// asked: the size of the first answer is then the step.
func pages[T any](ctx context.Context, get func(ctx context.Context, start, num int) ([]T, int, error)) ([]T, error) {
	step := pageSize
	return httpx.Pages(ctx, func(ctx context.Context, n int) ([]T, int, error) {
		items, total, err := get(ctx, (n-1)*step, step)
		if n == 1 && len(items) > 0 && len(items) < step && len(items) < total {
			step = len(items)
		}
		return items, (total + step - 1) / step, err
	})
}

func (a *Adapter) ref(id int) core.SourceRef {
	return core.SourceRef{System: "whmcs", Instance: a.name, ID: strconv.Itoa(id)}
}

// statuses maps WHMCS service statuses to Cairn's.
var statuses = map[string]core.ServiceStatus{
	"Active":     core.StatusActive,
	"Suspended":  core.StatusSuspended,
	"Pending":    core.StatusPending,
	"Terminated": core.StatusExpired,
	"Cancelled":  core.StatusCancelled,
	"Fraud":      core.StatusCancelled,
	"Completed":  "completed",
}

func (a *Adapter) toService(p product, emails map[int]string) (core.Service, error) {
	st, ok := statuses[p.Status]
	if !ok {
		st = core.ServiceStatus(strings.ToLower(p.Status))
	}
	name := p.Domain
	if name == "" {
		name = p.Name
	}
	s := core.Service{
		Ref:           a.ref(int(p.ID)),
		CustomerEmail: emails[int(p.ClientID)],
		Product:       strconv.Itoa(int(p.PID)),
		Name:          name,
		Status:        st,
		PanelType:     a.panelType,
		IPs:           parseIPs(p.DedicatedIP + "\n" + p.AssignedIPs),
	}
	if p.ClientID > 0 {
		s.CustomerID = strconv.Itoa(int(p.ClientID))
	}
	if p.NextDueDate != "" && !strings.HasPrefix(p.NextDueDate, "0000") {
		d, err := time.Parse("2006-01-02", p.NextDueDate)
		if err != nil {
			return s, fmt.Errorf("nextduedate: %w", err)
		}
		s.DueDate = d
	}
	// "0000-00-00" when unknown. Only used for statistics.
	s.CreatedAt, _ = time.Parse("2006-01-02", p.RegDate)
	return s, nil
}

// parseIPs reads "ip", "ip:port", "[v6]:port" entries separated by
// newlines, commas or spaces. Invalid entries are ignored.
func parseIPs(raw string) []netip.Addr {
	var out []netip.Addr
	seen := map[netip.Addr]bool{}
	for _, f := range strings.FieldsFunc(raw, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ' ' }) {
		if h, _, err := net.SplitHostPort(f); err == nil {
			f = h
		}
		ip, err := netip.ParseAddr(strings.Trim(f, "[]"))
		if err != nil || seen[ip] {
			continue
		}
		seen[ip] = true
		out = append(out, ip)
	}
	return out
}

// --- actions ---------------------------------------------------------------

// Service re-reads one service with GetClientsProducts serviceid=…
func (a *Adapter) Service(ctx context.Context, id string) (core.Service, error) {
	n, err := strconv.Atoi(id)
	if err != nil {
		return core.Service{}, fmt.Errorf("invalid service id %q", id)
	}
	var r productsResp
	if err := a.read(ctx, "GetClientsProducts", url.Values{"serviceid": {id}}, &r); err != nil {
		return core.Service{}, err
	}
	for _, p := range r.Products.Product {
		if int(p.ID) == n {
			return a.toService(p, nil)
		}
	}
	return core.Service{}, fmt.Errorf("service %s not found", id)
}

// Suspend runs ModuleSuspend, which also suspends the server through the
// product's module.
func (a *Adapter) Suspend(ctx context.Context, id string) error {
	return a.write(ctx, "ModuleSuspend", id, url.Values{"suspendreason": {"Suspended from Cairn"}})
}

// Unsuspend runs ModuleUnsuspend.
func (a *Adapter) Unsuspend(ctx context.Context, id string) error {
	return a.write(ctx, "ModuleUnsuspend", id, nil)
}

func (a *Adapter) write(ctx context.Context, action, id string, extra url.Values) error {
	if _, err := strconv.Atoi(id); err != nil {
		return fmt.Errorf("invalid service id %q", id)
	}
	if extra == nil {
		extra = url.Values{}
	}
	extra.Set("serviceid", id)
	var r status
	if err := a.http.PostFormWrite(ctx, a.endpoint, "action="+action, a.form(action, extra), &r); err != nil {
		return err
	}
	return r.err()
}
