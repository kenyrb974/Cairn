// Package pufferpanel reads the servers and nodes of a PufferPanel 3 panel.
// Checked in the source code of PufferPanel 3.0.9 and against it.
//
// It signs in with an OAuth2 client that an administrator creates in their
// own account: a client has the rights of its user, and only an
// administrator is given the servers of everyone.
//
// PufferPanel has no suspension, no owner (only people with access) and no
// external id. The only write is the restart of a server.
package pufferpanel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// perPage is the panel's maximum. Tests make it smaller.
var perPage = 100

// ErrAdmin: the client works, but the panel would only list the servers of
// its user. Half a park would look like deleted servers.
var ErrAdmin = errors.New("the OAuth2 client does not belong to an administrator of PufferPanel")

type Adapter struct {
	name, baseURL, clientID, secret string
	http                            *httpx.Client
}

// New builds the adapter. caFile may be empty; otherwise it is a PEM CA
// trusted for this source only.
func New(name, baseURL, clientID, secret, caFile string) (*Adapter, error) {
	c := httpx.New(map[string]string{"Accept": "application/json"})
	if caFile != "" {
		if err := c.WithCAFile(caFile); err != nil {
			return nil, fmt.Errorf("pufferpanel %q: %w", name, err)
		}
	}
	return &Adapter{name: name, baseURL: strings.TrimRight(baseURL, "/"), clientID: clientID, secret: secret, http: c}, nil
}

// WithClient replaces the HTTP client (tests).
func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }

func (a *Adapter) Name() string    { return a.name }
func (a *Adapter) System() string  { return core.SystemPufferPanel }
func (a *Adapter) Kind() core.Kind { return core.KindPanel }

func (a *Adapter) ref(id string) core.SourceRef {
	return core.SourceRef{System: core.SystemPufferPanel, Instance: a.name, ID: id}
}

type node struct {
	ID         *uint  `json:"id"`
	Name       string `json:"name"`
	PublicHost string `json:"publicHost"`
	Local      bool   `json:"isLocal"`
}

type server struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Node comes without its id (0): only its name, unique, is right.
	Node *node  `json:"node"`
	IP   string `json:"ip"` // an address or a name
	Port uint16 `json:"port"`
}

type access struct {
	Email string `json:"email"`
}

// Collect lists the nodes, the servers and who has access to them.
func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	token, err := a.signIn(ctx)
	if err != nil {
		return nil, fmt.Errorf("sign in: %w", err)
	}
	var nodes []node
	if err := a.get(ctx, token, "/api/nodes", &nodes); err != nil {
		return nil, fmt.Errorf("nodes: %w", err)
	}
	if err := httpx.Listed(nodes); err != nil {
		return nil, fmt.Errorf("nodes: %w", err)
	}
	servers, err := a.servers(ctx, token)
	if err != nil {
		return nil, fmt.Errorf("servers: %w", err)
	}
	people, err := httpx.Each(ctx, len(servers), func(ctx context.Context, i int) ([]access, error) {
		return a.access(ctx, token, servers[i].ID)
	})
	if err != nil {
		return nil, err
	}

	p := &core.Partial{}
	ids, held := map[string]string{}, map[string]bool{}
	for _, s := range servers {
		if s.Node != nil {
			held[s.Node.Name] = true
		}
	}
	for _, n := range nodes {
		if n.ID == nil {
			return nil, fmt.Errorf("nodes: %w", httpx.ErrNoList)
		}
		id := strconv.FormatUint(uint64(*n.ID), 10)
		ids[n.Name] = id
		if n.Local && !held[n.Name] && len(nodes) > 1 {
			continue // always listed, even by a panel that runs no server itself
		}
		out := core.Node{Ref: a.ref(id), Name: n.Name}
		if n.PublicHost != "localhost" && n.PublicHost != "127.0.0.1" {
			out.FQDN = n.PublicHost
		}
		p.Nodes = append(p.Nodes, out)
	}
	for i, s := range servers {
		out := a.toServer(s)
		if s.Node != nil {
			out.NodeID = ids[s.Node.Name]
		}
		if len(people[i]) == 1 { // with several, nobody says whose it is
			out.OwnerEmail = people[i][0].Email
		}
		p.Servers = append(p.Servers, out)
	}
	return p, nil
}

func (a *Adapter) toServer(s server) core.Server {
	out := core.Server{Ref: a.ref(s.ID), Name: s.Name}
	if ip, err := netip.ParseAddr(s.IP); err == nil && !ip.IsUnspecified() {
		out.IPs = []netip.Addr{ip}
		if s.Port > 0 {
			out.Endpoints = []netip.AddrPort{netip.AddrPortFrom(ip, s.Port)}
		}
	}
	return out
}

// signIn: POST /oauth2/token. The token lasts an hour, a collection a few
// seconds: each one asks for its own.
func (a *Adapter) signIn(ctx context.Context) (string, error) {
	var out struct {
		Token string `json:"access_token"`
		Scope string `json:"scope"`
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {a.clientID}, "client_secret": {a.secret}}
	err := a.http.PostFormRead(ctx, a.baseURL+"/oauth2/token", "(client credentials)", form, &out)
	if se := (*httpx.StatusError)(nil); errors.As(err, &se) && se.Code == http.StatusBadRequest && strings.Contains(se.Body, `"invalid_`) {
		// An unknown client and a wrong secret are a "400" here.
		return "", &httpx.StatusError{Code: http.StatusUnauthorized, URL: se.URL, Body: se.Body}
	}
	if err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("no token in the answer: is this the address of a PufferPanel?")
	}
	if !slices.Contains(strings.Fields(out.Scope), "admin") {
		return "", ErrAdmin
	}
	return out.Token, nil
}

func (a *Adapter) get(ctx context.Context, token, path string, out any) error {
	return a.http.GetWith(ctx, a.baseURL+path, "GET "+a.baseURL+path, func(r *http.Request) error {
		r.Header.Set("Authorization", "Bearer "+token)
		return nil
	}, func(r io.Reader) error { return json.NewDecoder(r).Decode(out) })
}

func (a *Adapter) servers(ctx context.Context, token string) ([]server, error) {
	return httpx.Pages(ctx, func(ctx context.Context, n int) ([]server, int, error) {
		var out struct {
			Servers []server `json:"servers"`
			Paging  struct {
				Size  int `json:"pageSize"`
				Total int `json:"total"`
			} `json:"paging"`
		}
		if err := a.get(ctx, token, fmt.Sprintf("/api/servers?limit=%d&page=%d", perPage, n), &out); err != nil {
			return nil, 0, err
		}
		if err := httpx.Listed(out.Servers); err != nil {
			return nil, 0, err
		}
		size := out.Paging.Size // the panel may allow less than what was asked
		if size <= 0 {
			size = perPage
		}
		return out.Servers, (out.Paging.Total + size - 1) / size, nil
	})
}

// access: GET /api/servers/{id}/user. Empty for a server deleted since the
// list was read.
func (a *Adapter) access(ctx context.Context, token, id string) ([]access, error) {
	var out []access
	err := a.get(ctx, token, "/api/servers/"+url.PathEscape(id)+"/user", &out)
	if se := (*httpx.StatusError)(nil); errors.As(err, &se) && se.Code == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("people of server %q: %w", id, err)
	}
	return out, nil
}
