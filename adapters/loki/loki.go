// Package loki searches logs in Grafana Loki (HTTP API v1, Loki 2.9 and
// later). Read-only: GET requests on /loki/api/v1/labels, label values and
// query_range.
//
// Loki has no sign-in of its own. On another machine it sits behind a
// reverse proxy that asks for a password (Basic) or a token (Bearer).
package loki

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/logs"
)

type Options struct {
	Name, URL               string
	User, Token             string // both empty: no sign-in; User empty: bearer token
	Tenant                  string // X-Scope-OrgID
	HostLabel, ServiceLabel string // empty: the first known name that Loki has
	CA                      string
}

type Adapter struct {
	o    Options
	base string
	http *httpx.Client
}

var _ logs.Searcher = (*Adapter)(nil)

// Names used by the common collectors (Alloy, Promtail, Fluent Bit, Vector,
// the Docker driver), most precise first.
var (
	hostLabels    = []string{"host", "hostname", "node_name", "nodename", "node", "machine", "host_name", "instance"}
	serviceLabels = []string{"unit", "systemd_unit", "container", "container_name", "app", "service", "service_name", "job"}
)

func New(o Options) (*Adapter, error) {
	h := map[string]string{"Accept": "application/json"}
	switch {
	case o.User != "":
		h["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(o.User+":"+o.Token))
	case o.Token != "":
		h["Authorization"] = "Bearer " + o.Token
	}
	if o.Tenant != "" {
		h["X-Scope-OrgID"] = o.Tenant
	}
	c := httpx.New(h)
	c.MaxRetries = 1 // someone waits for the page
	if o.CA != "" {
		if err := c.WithCAFile(o.CA); err != nil {
			return nil, fmt.Errorf("loki %q: %w", o.Name, err)
		}
	}
	return &Adapter{o: o, base: strings.TrimRight(o.URL, "/") + "/loki/api/v1", http: c}, nil
}

func (a *Adapter) Name() string    { return a.o.Name }
func (a *Adapter) System() string  { return "loki" }
func (a *Adapter) Kind() core.Kind { return core.KindLogs }

// Collect only checks that Loki answers: no log enters the inventory.
func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	now := time.Now()
	found, err := a.list(ctx, "/labels", now.Add(-24*time.Hour), now, "")
	if err != nil {
		return nil, err
	}
	p := &core.Partial{}
	if len(found) == 0 {
		p.Warnings = append(p.Warnings, "aucun log reçu par Loki depuis 24 heures")
	}
	return p, nil
}

// get reads one address. What is searched may hold personal data, so the
// address never shows in an error.
func (a *Adapter) get(ctx context.Context, path string, q url.Values, out any) error {
	label := "loki " + path
	err := a.http.GetWith(ctx, a.base+path+"?"+q.Encode(), label, nil, func(r io.Reader) error {
		return json.NewDecoder(r).Decode(out)
	})
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", label, ue.Err)
	}
	var st *httpx.StatusError
	if errors.As(err, &st) && (st.Code == 400 || st.Code == 422) {
		return fmt.Errorf("%w: %w", logs.ErrRefused, err)
	}
	return err
}

func period(from, to time.Time) url.Values {
	return url.Values{"start": {strconv.FormatInt(from.UnixNano(), 10)}, "end": {strconv.FormatInt(to.UnixNano(), 10)}}
}

func (a *Adapter) list(ctx context.Context, path string, from, to time.Time, selector string) ([]string, error) {
	q := period(from, to)
	if selector != "" {
		q.Set("query", selector)
	}
	var resp struct {
		Status string   `json:"status"`
		Data   []string `json:"data"`
	}
	if err := a.get(ctx, path, q, &resp); err != nil {
		return nil, err
	}
	if resp.Status != "success" {
		return nil, &httpx.StatusError{Code: 404, URL: "loki " + path, Body: "not an answer of Loki"}
	}
	return resp.Data, nil
}

// labels finds which labels hold the machine and the service. any is a
// label every search can use when neither exists.
func (a *Adapter) labels(ctx context.Context, from, to time.Time) (host, service, any string, err error) {
	host, service = a.o.HostLabel, a.o.ServiceLabel
	if host != "" && service != "" {
		return host, service, host, nil
	}
	have, err := a.list(ctx, "/labels", from, to, "")
	if err != nil {
		return "", "", "", err
	}
	first := func(known []string) string {
		i := slices.IndexFunc(known, func(l string) bool { return slices.Contains(have, l) })
		if i < 0 {
			return ""
		}
		return known[i]
	}
	host, service = cmp.Or(host, first(hostLabels)), cmp.Or(service, first(serviceLabels))
	for _, l := range have {
		if any == "" && !strings.HasPrefix(l, "__") {
			any = l
		}
	}
	if any = cmp.Or(host, service, any); any == "" {
		return "", "", "", logs.ErrNoLabels
	}
	return host, service, any, nil
}

func (a *Adapter) Places(ctx context.Context, machine string, from, to time.Time) (logs.Places, error) {
	var p logs.Places
	host, service, _, err := a.labels(ctx, from, to)
	if err != nil {
		return p, err
	}
	if host != "" {
		if p.Machines, err = a.list(ctx, "/label/"+url.PathEscape(host)+"/values", from, to, ""); err != nil {
			return p, err
		}
	}
	if service != "" {
		sel := ""
		if machine != "" && host != "" {
			sel = "{" + host + "=" + strconv.Quote(machine) + "}"
		}
		p.Services, err = a.list(ctx, "/label/"+url.PathEscape(service)+"/values", from, to, sel)
	}
	return p, err
}

// logQL writes the query. Everything typed goes through strconv.Quote and,
// in a regular expression, regexp.QuoteMeta.
func logQL(q logs.Query, host, service, any string) string {
	var sel []string
	if q.Machine != "" && host != "" {
		sel = append(sel, host+"="+strconv.Quote(q.Machine))
	}
	if q.Service != "" && service != "" {
		sel = append(sel, service+"="+strconv.Quote(q.Service))
	}
	if len(sel) == 0 { // Loki wants at least one label
		sel = append(sel, any+`=~".+"`)
	}
	b := "{" + strings.Join(sel, ", ") + "}"
	for _, t := range q.Terms {
		b += " |~ " + strconv.Quote("(?i)"+regexp.QuoteMeta(t))
	}
	if words := logs.LevelWords(q.Level); words != nil {
		b += " |~ " + strconv.Quote(`(?i)(^|[^a-z])(`+strings.Join(words, "|")+`)s?([^a-z]|$)`)
	}
	return b
}

func (a *Adapter) Search(ctx context.Context, q logs.Query) ([]logs.Line, error) {
	host, service, any, err := a.labels(ctx, q.From, q.To)
	if err != nil {
		return nil, err
	}
	// A filter Loki cannot apply must not widen the search in silence.
	if q.Machine != "" && host == "" || q.Service != "" && service == "" {
		return nil, logs.ErrNoLabels
	}
	v := period(q.From, q.To)
	v.Set("query", logQL(q, host, service, any))
	v.Set("limit", strconv.Itoa(q.Limit))
	v.Set("direction", "backward")
	var resp struct {
		Data struct {
			Type   string `json:"resultType"`
			Result []struct {
				Stream map[string]string   `json:"stream"`
				Values [][]json.RawMessage `json:"values"` // [time, line] or [time, line, metadata]
			} `json:"result"`
		} `json:"data"`
	}
	if err := a.get(ctx, "/query_range", v, &resp); err != nil {
		return nil, err
	}
	if resp.Data.Type != "streams" {
		return nil, &httpx.StatusError{Code: 404, URL: "loki /query_range", Body: "not an answer of Loki"}
	}
	var out []logs.Line
	for _, st := range resp.Data.Result {
		for _, pair := range st.Values {
			var at, text string
			if len(pair) < 2 || json.Unmarshal(pair[0], &at) != nil || json.Unmarshal(pair[1], &text) != nil {
				return nil, errors.New("loki /query_range: unexpected line")
			}
			ns, err := strconv.ParseInt(at, 10, 64)
			if err != nil {
				return nil, errors.New("loki /query_range: unexpected time")
			}
			out = append(out, logs.Line{At: time.Unix(0, ns).UTC(), Machine: st.Stream[host], Service: st.Stream[service], Text: text})
		}
	}
	// Loki sorts each stream, not all of them together.
	slices.SortStableFunc(out, func(x, y logs.Line) int {
		return cmp.Or(y.At.Compare(x.At), strings.Compare(x.Machine, y.Machine), strings.Compare(x.Service, y.Service), strings.Compare(x.Text, y.Text))
	})
	return out, nil
}
