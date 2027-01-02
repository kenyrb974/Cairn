// Package cloudflare reads zones, DNS records (A, AAAA, CNAME, SRV) and
// tunnels with their public hostnames from the Cloudflare API v4. Its only
// write is SetRecord: where one existing record leads.
//
// Minimal token permissions: Zone > Zone Read, Zone > DNS Read, and
// Account > Cloudflare Tunnel Read for the tunnels. SetRecord also needs
// Zone > DNS Edit.
package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const DefaultBaseURL = "https://api.cloudflare.com/client/v4"

type Adapter struct {
	name    string
	baseURL string
	account string
	http    *httpx.Client
}

// New builds the adapter. account may be empty: the accounts that own the
// zones are used, and a refused tunnel list is then only a warning.
func New(name, baseURL, token, account string) *Adapter {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Adapter{
		name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		account: account,
		http: httpx.New(map[string]string{
			"Authorization": "Bearer " + token,
			"Accept":        "application/json",
		}),
	}
}

func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }
func (a *Adapter) Name() string                        { return a.name }
func (a *Adapter) System() string                      { return "cloudflare" }
func (a *Adapter) Kind() core.Kind                     { return core.KindNetwork }

type envelope[T any] struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result     []T `json:"result"`
	ResultInfo struct {
		Page       int `json:"page"`
		TotalPages int `json:"total_pages"` // not for the tunnels
		TotalCount int `json:"total_count"`
	} `json:"result_info"`
}

type zone struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	// Account owns the zone; it is part of every zone the API returns.
	Account struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"account"`
}

type record struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
	Data    struct {
		Port   int    `json:"port"`
		Target string `json:"target"`
	} `json:"data"` // SRV
}

type tunnel struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	ConfigSrc string `json:"config_src"` // cloudflare, local
}

type tunnelConfig struct {
	Success bool `json:"success"`
	Result  struct {
		Source string `json:"source"`
		Config *struct {
			Ingress []struct {
				Hostname string `json:"hostname"`
				Path     string `json:"path"`
				Service  string `json:"service"`
			} `json:"ingress"`
		} `json:"config"`
	} `json:"result"`
}

func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	p := &core.Partial{}
	zones, err := fetchAll[zone](ctx, a, "/zones", 50, nil)
	if err != nil {
		return nil, fmt.Errorf("zones: %w", err)
	}
	if len(zones) == 0 {
		// A token without the right gets this too, with no error.
		p.Warnings = append(p.Warnings, "aucun domaine visible : compte vide, ou il manque au jeton le droit Zone Read")
	}
	for _, z := range zones {
		p.Zones = append(p.Zones, core.Zone{Ref: a.ref(z.ID), Name: z.Name, Status: z.Status})
		for _, typ := range []string{"A", "AAAA", "CNAME", "SRV"} {
			recs, err := a.records(ctx, z, typ)
			if err != nil {
				return nil, err
			}
			for _, r := range recs {
				a.addRecord(p, z, r)
			}
		}
	}
	if a.account != "" {
		if err := a.tunnels(ctx, p, a.account); err != nil {
			return nil, err
		}
		return p, nil
	}
	for _, acc := range accountsOf(zones) {
		err := a.tunnels(ctx, p, acc.ID)
		if refused(err) {
			p.Warnings = append(p.Warnings, TunnelsRefused)
			continue
		}
		if err != nil {
			return nil, err
		}
	}
	return p, nil
}

// TunnelsRefused is the warning of a token that cannot read the tunnels.
const TunnelsRefused = "tunnels non lus : il manque au jeton le droit Cloudflare Tunnel Read"

func (a *Adapter) records(ctx context.Context, z zone, typ string) ([]record, error) {
	recs, err := fetchAll[record](ctx, a, "/zones/"+url.PathEscape(z.ID)+"/dns_records", 100, url.Values{"type": {typ}})
	if err != nil {
		return nil, fmt.Errorf("zone %s %s records: %w", z.Name, typ, err)
	}
	return recs, nil
}

func (a *Adapter) addRecord(p *core.Partial, z zone, r record) {
	switch r.Type {
	case "A", "AAAA":
		ip, err := netip.ParseAddr(r.Content)
		if err != nil {
			return
		}
		p.IPs = append(p.IPs, core.IPRecord{
			Ref: a.ref(r.ID), Addr: ip, Assigned: true, Label: r.Name, Zone: z.Name, Proxied: r.Proxied,
		})
	case "CNAME":
		p.Records = append(p.Records, core.DNSRecord{Ref: a.ref(r.ID), Type: r.Type, Name: r.Name, Target: r.Content, Zone: z.Name, Proxied: r.Proxied})
	case "SRV":
		if r.Data.Port < 1 || r.Data.Port > 65535 || r.Data.Target == "" {
			return
		}
		p.Records = append(p.Records, core.DNSRecord{Ref: a.ref(r.ID), Type: r.Type, Name: r.Name, Target: r.Data.Target, Port: uint16(r.Data.Port), Zone: z.Name})
	}
}

// tunnels lists the tunnels of one account and the hostnames they serve.
func (a *Adapter) tunnels(ctx context.Context, p *core.Partial, account string) error {
	base := "/accounts/" + url.PathEscape(account) + "/cfd_tunnel"
	list, err := fetchAll[tunnel](ctx, a, base, 100, url.Values{"is_deleted": {"false"}})
	if err != nil {
		return fmt.Errorf("tunnels: %w", err)
	}
	for _, t := range list {
		out := core.Tunnel{Ref: a.ref(t.ID), Name: t.Name, Status: t.Status, Local: t.ConfigSrc == "local"}
		var cfg tunnelConfig
		err := a.http.GetJSON(ctx, a.baseURL+base+"/"+url.PathEscape(t.ID)+"/configurations", &cfg)
		var se *httpx.StatusError
		switch {
		case errors.As(err, &se) && se.Code < 500 && se.Code != http.StatusTooManyRequests:
			// The tunnel itself is known: only its routes are missing.
			if !out.Local {
				p.Warnings = append(p.Warnings, fmt.Sprintf("routes du tunnel %s non lues : HTTP %d", t.Name, se.Code))
			}
		case err != nil:
			return fmt.Errorf("tunnel %s configuration: %w", t.Name, err)
		case cfg.Success:
			out.Local = out.Local || cfg.Result.Source == "local"
			out.RoutesRead = !out.Local
			if cfg.Result.Config != nil {
				for _, in := range cfg.Result.Config.Ingress {
					if in.Hostname != "" { // the last rule is the catch-all
						out.Routes = append(out.Routes, core.TunnelRoute{Hostname: in.Hostname, Path: in.Path, Service: in.Service})
					}
				}
			}
		}
		p.Tunnels = append(p.Tunnels, out)
	}
	return nil
}

type account struct{ ID, Name string }

func accountsOf(zones []zone) []account {
	var out []account
	for _, z := range zones {
		acc := account{z.Account.ID, z.Account.Name}
		if acc.ID != "" && !slices.Contains(out, acc) {
			out = append(out, acc)
		}
	}
	return out
}

func refused(err error) bool {
	var se *httpx.StatusError
	return errors.As(err, &se) && (se.Code == http.StatusForbidden || se.Code == http.StatusUnauthorized)
}

// Access is what a token can read.
type Access struct {
	Zones    []string
	Accounts []string
	Tunnels  bool
}

// Errors of Check that the console explains.
var (
	ErrToken  = errors.New("token refused")
	ErrNoZone = errors.New("the token sees no zone")
	ErrDNS    = errors.New("the token cannot read DNS records")
)

// Check tells what the token can read, before it is kept.
func (a *Adapter) Check(ctx context.Context) (Access, error) {
	var acc Access
	zones, err := fetchAll[zone](ctx, a, "/zones", 50, nil)
	var se *httpx.StatusError
	if errors.As(err, &se) && se.Code >= 400 && se.Code < 500 && se.Code != http.StatusTooManyRequests {
		return acc, ErrToken // a malformed token gets a 400
	}
	if err != nil {
		return acc, err
	}
	if len(zones) == 0 {
		return acc, ErrNoZone
	}
	for _, z := range zones {
		acc.Zones = append(acc.Zones, z.Name)
	}
	if _, err := a.records(ctx, zones[0], "CNAME"); refused(err) {
		return acc, ErrDNS
	} else if err != nil {
		return acc, err
	}
	acc.Tunnels = true
	for _, ac := range accountsOf(zones) {
		acc.Accounts = append(acc.Accounts, ac.Name)
		_, err := fetchAll[tunnel](ctx, a, "/accounts/"+url.PathEscape(ac.ID)+"/cfd_tunnel", 100, url.Values{"is_deleted": {"false"}})
		if refused(err) {
			acc.Tunnels = false
		} else if err != nil {
			return acc, err
		}
	}
	return acc, nil
}

func (a *Adapter) ref(id string) core.SourceRef {
	return core.SourceRef{System: "cloudflare", Instance: a.name, ID: id}
}

func fetchAll[T any](ctx context.Context, a *Adapter, path string, perPage int, q url.Values) ([]T, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", strconv.Itoa(perPage))
	var out []T
	for page := 1; ; page++ {
		q.Set("page", strconv.Itoa(page))
		var env envelope[T]
		if err := a.http.GetJSON(ctx, a.baseURL+path+"?"+q.Encode(), &env); err != nil {
			return nil, err
		}
		if !env.Success {
			msg := "unknown error"
			if len(env.Errors) > 0 {
				msg = fmt.Sprintf("%d %s", env.Errors[0].Code, env.Errors[0].Message)
			}
			return nil, fmt.Errorf("%s: %s", path, msg)
		}
		out = append(out, env.Result...)
		more := env.ResultInfo.TotalPages > page || env.ResultInfo.TotalPages == 0 && env.ResultInfo.TotalCount > len(out)
		if !more || len(env.Result) == 0 {
			break
		}
		if page > 10000 {
			return nil, fmt.Errorf("%s: too many pages", path)
		}
	}
	return out, nil
}
