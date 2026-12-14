// Package cloudflare reads zones, DNS A/AAAA records and tunnels from the
// Cloudflare API v4. It never writes (DNS writes are out of v1 scope).
//
// Minimal token permissions: Zone > Zone Read, Zone > DNS Read, and
// Account > Cloudflare Tunnel Read when an account id is configured.
package cloudflare

import (
	"context"
	"fmt"
	"net/netip"
	"net/url"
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

// New builds the adapter. account may be empty: tunnels are then skipped.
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
		TotalPages int `json:"total_pages"`
	} `json:"result_info"`
}

type zone struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type record struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
}

type tunnel struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	p := &core.Partial{}
	zones, err := fetchAll[zone](ctx, a, "/zones", 50, nil)
	if err != nil {
		return nil, fmt.Errorf("zones: %w", err)
	}
	for _, z := range zones {
		p.Zones = append(p.Zones, core.Zone{Ref: a.ref(z.ID), Name: z.Name, Status: z.Status})
		for _, typ := range []string{"A", "AAAA"} {
			recs, err := fetchAll[record](ctx, a, "/zones/"+url.PathEscape(z.ID)+"/dns_records", 100, url.Values{"type": {typ}})
			if err != nil {
				return nil, fmt.Errorf("zone %s %s records: %w", z.Name, typ, err)
			}
			for _, r := range recs {
				ip, err := netip.ParseAddr(r.Content)
				if err != nil {
					continue
				}
				p.IPs = append(p.IPs, core.IPRecord{
					Ref: a.ref(r.ID), Addr: ip, Assigned: true, Label: r.Name, Zone: z.Name, Proxied: r.Proxied,
				})
			}
		}
	}
	if a.account != "" {
		tunnels, err := fetchAll[tunnel](ctx, a, "/accounts/"+url.PathEscape(a.account)+"/cfd_tunnel", 100, url.Values{"is_deleted": {"false"}})
		if err != nil {
			return nil, fmt.Errorf("tunnels: %w", err)
		}
		for _, t := range tunnels {
			p.Tunnels = append(p.Tunnels, core.Tunnel{Ref: a.ref(t.ID), Name: t.Name, Status: t.Status})
		}
	}
	return p, nil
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
		if env.ResultInfo.TotalPages <= page || len(env.Result) == 0 {
			break
		}
		if page > 10000 {
			return nil, fmt.Errorf("%s: too many pages", path)
		}
	}
	return out, nil
}
