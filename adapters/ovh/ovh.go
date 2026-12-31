// Package ovh reads the DNS zones of an OVHcloud account, by its API
// (version 1.0).
package ovh

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const (
	system = "ovh"
	// reads at once: each record is one request.
	reads = 8
)

var (
	_ core.Collector    = (*Adapter)(nil)
	_ core.RecordEditor = (*Adapter)(nil)
)

type Adapter struct {
	name string
	base string
	http *httpx.Client
	sign *signer
}

// New builds the adapter. OVHcloud gives three values: the key and the secret
// of an application, and the consumer key that lets it into an account.
func New(name, baseURL, appKey, appSecret, consumerKey string) *Adapter {
	a := &Adapter{name: name, base: strings.TrimRight(baseURL, "/")}
	a.sign = &signer{key: appKey, secret: appSecret, consumer: consumerKey, now: time.Now}
	return a.WithClient(httpx.New(map[string]string{"Accept": "application/json"}))
}

func (a *Adapter) WithClient(c *httpx.Client) *Adapter {
	hc := *c.HTTP
	a.sign.next = hc.Transport
	hc.Transport = a.sign
	signed := *c
	signed.HTTP = &hc
	a.http = &signed
	return a
}
func (a *Adapter) Name() string    { return a.name }
func (a *Adapter) System() string  { return system }
func (a *Adapter) Kind() core.Kind { return core.KindNetwork }

// signer signs each request, again when it is retried: a signature holds the
// time.
type signer struct {
	key, secret, consumer string
	next                  http.RoundTripper
	now                   func() time.Time

	mu    sync.Mutex
	known bool
	late  time.Duration // of our clock on theirs
}

func (s *signer) RoundTrip(req *http.Request) (*http.Response, error) {
	next := s.next
	if next == nil {
		next = http.DefaultTransport
	}
	if strings.HasSuffix(req.URL.Path, "/auth/time") {
		return next.RoundTrip(req)
	}
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	at := strconv.FormatInt(s.now().Add(s.late).Unix(), 10)
	s.mu.Unlock()
	out := req.Clone(req.Context()) // a transport must not change what it was given
	if req.Body != nil {
		out.Body = io.NopCloser(bytes.NewReader(body))
	}
	sum := sha1.Sum([]byte(strings.Join([]string{s.secret, s.consumer, req.Method, req.URL.String(), string(body), at}, "+")))
	out.Header.Set("X-Ovh-Application", s.key)
	out.Header.Set("X-Ovh-Consumer", s.consumer)
	out.Header.Set("X-Ovh-Timestamp", at)
	out.Header.Set("X-Ovh-Signature", fmt.Sprintf("$1$%x", sum))
	return next.RoundTrip(out)
}

// setClock reads their time, unless it is known: a signature too old is refused.
func (a *Adapter) setClock(ctx context.Context) error {
	a.sign.mu.Lock()
	known := a.sign.known
	a.sign.mu.Unlock()
	if known {
		return nil
	}
	var at int64
	if err := a.http.GetJSON(ctx, a.base+"/auth/time", &at); err != nil {
		return fmt.Errorf("time: %w", err)
	}
	a.sign.mu.Lock()
	defer a.sign.mu.Unlock()
	a.sign.late, a.sign.known = time.Unix(at, 0).Sub(a.sign.now()).Truncate(time.Second), true
	return nil
}

type record struct {
	ID     int64  `json:"id"`
	Type   string `json:"fieldType"`
	Sub    string `json:"subDomain"`
	Target string `json:"target"`
	TTL    int    `json:"ttl"`
}

func (a *Adapter) zoneURL(zone string) string { return a.base + "/domain/zone/" + url.PathEscape(zone) }

func (a *Adapter) recordURL(zone string, id int64) string {
	return a.zoneURL(zone) + "/record/" + strconv.FormatInt(id, 10)
}

func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	// Read again each time: the clock of this machine may have been corrected.
	a.sign.mu.Lock()
	a.sign.known = false
	a.sign.mu.Unlock()
	if err := a.setClock(ctx); err != nil {
		return nil, err
	}
	var zones []string
	if err := a.http.GetJSON(ctx, a.base+"/domain/zone", &zones); err != nil {
		return nil, fmt.Errorf("zones: %w", err)
	}
	p := &core.Partial{}
	for _, z := range zones {
		p.Zones = append(p.Zones, core.Zone{Ref: a.ref(z), Name: core.CleanHost(z)})
		var ids []int64
		for _, typ := range []string{"A", "AAAA", "CNAME", "SRV"} {
			var some []int64
			if err := a.http.GetJSON(ctx, a.zoneURL(z)+"/record?fieldType="+typ, &some); err != nil {
				return nil, fmt.Errorf("zone %s %s records: %w", z, typ, err)
			}
			ids = append(ids, some...)
		}
		list, err := a.records(ctx, z, ids)
		if err != nil {
			return nil, fmt.Errorf("zone %s: %w", z, err)
		}
		for _, r := range list {
			a.add(p, z, r)
		}
	}
	return p, nil
}

// records reads them a few at a time. The first error stops the others.
func (a *Adapter) records(ctx context.Context, zone string, ids []int64) ([]record, error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	out := make([]record, len(ids))
	turn := make(chan struct{}, reads)
	var wg sync.WaitGroup
	for i, id := range ids {
		turn <- struct{}{}
		if ctx.Err() != nil {
			<-turn
			break
		}
		wg.Go(func() {
			defer func() { <-turn }()
			err := a.http.GetJSON(ctx, a.recordURL(zone, id), &out[i])
			var gone *httpx.StatusError
			if errors.As(err, &gone) && gone.Code == http.StatusNotFound {
				return // deleted since the list
			}
			if err != nil {
				stop(fmt.Errorf("record %d: %w", id, err))
			}
		})
	}
	wg.Wait()
	return out, context.Cause(ctx)
}

func (a *Adapter) add(p *core.Partial, zone string, r record) {
	if r.ID == 0 {
		return
	}
	name, base := core.CleanHost(zone), core.CleanHost(zone)
	if r.Sub != "" {
		name = core.CleanHost(r.Sub) + "." + base
	}
	ref := a.ref(strconv.FormatInt(r.ID, 10))
	switch r.Type {
	case "A", "AAAA":
		if ip, err := netip.ParseAddr(strings.TrimSpace(r.Target)); err == nil {
			p.IPs = append(p.IPs, core.IPRecord{Ref: ref, Addr: ip, Assigned: true, Label: name, Zone: base})
		}
	case "CNAME":
		p.Records = append(p.Records, core.DNSRecord{Ref: ref, Type: r.Type, Name: name, Target: whole(r.Target, base), Zone: base})
	case "SRV":
		if v, ok := core.ParseSRV(r.Target); ok {
			p.Records = append(p.Records, core.DNSRecord{Ref: ref, Type: r.Type, Name: name, Target: srvTarget(r.Target, base), Port: v.Port, Zone: base})
		}
	}
}

// whole: as in a zone file, a name without a final dot is inside the zone.
func whole(name, zone string) string {
	if name = strings.TrimSpace(name); strings.HasSuffix(name, ".") {
		return core.CleanHost(name)
	}
	return core.CleanHost(name) + "." + zone
}

func srvTarget(content, zone string) string {
	f := strings.Fields(content)
	return whole(f[len(f)-1], zone)
}

func (a *Adapter) ref(id string) core.SourceRef {
	return core.SourceRef{System: system, Instance: a.name, ID: id}
}

func (r record) value(zone string) (core.DNSValue, error) {
	switch r.Type {
	case "A", "AAAA":
		ip, err := netip.ParseAddr(strings.TrimSpace(r.Target))
		return core.DNSValue{Target: ip.String()}, err
	case "SRV":
		v, ok := core.ParseSRV(r.Target)
		if !ok {
			return core.DNSValue{}, errors.New("ovh: unreadable SRV record")
		}
		return core.DNSValue{Target: srvTarget(r.Target, core.CleanHost(zone)), Port: v.Port}, nil
	}
	return core.DNSValue{}, fmt.Errorf("ovh: a record of type %q is not changed", r.Type)
}

// SetRecord changes where a record leads, then asks for the zone to be
// published: before that, OVHcloud keeps the change to itself.
func (a *Adapter) SetRecord(ctx context.Context, zone, id string, from, to core.DNSValue) error {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return errors.New("ovh: invalid record")
	}
	if err := a.setClock(ctx); err != nil {
		return err
	}
	at := a.recordURL(zone, n)
	read := func() (record, core.DNSValue, error) {
		var r record
		if err := a.http.GetJSON(ctx, at, &r); err != nil {
			return r, core.DNSValue{}, err
		}
		v, err := r.value(zone)
		return r, v, err
	}
	live, now, err := read()
	switch {
	case err != nil:
		return err
	case now == to: // already done, but maybe not published
		return a.publish(ctx, zone)
	case now != from:
		return core.ErrRecordChanged
	}
	target := to.Target
	if live.Type == "SRV" {
		s, _ := core.ParseSRV(live.Target)
		s.DNSValue = to
		target = s.String()
	}
	err = a.http.Put(ctx, at, map[string]any{"subDomain": live.Sub, "target": target, "ttl": live.TTL}, nil)
	var refused *httpx.StatusError
	if errors.As(err, &refused) && refused.Code < http.StatusInternalServerError {
		return err // surely not written
	}
	if _, now, rerr := read(); rerr != nil {
		return fmt.Errorf("ovh: nobody knows whether the record changed: %v, %v", err, rerr) // not wrapped: it is not a refusal
	} else if now != to {
		return errors.Join(fmt.Errorf("ovh: the record leads to %s", now), err)
	}
	return a.publish(ctx, zone)
}

func (a *Adapter) publish(ctx context.Context, zone string) error {
	if err := a.http.Post(ctx, a.zoneURL(zone)+"/refresh", nil, nil); err != nil {
		// Not wrapped: a refusal here does not mean that nothing was written.
		return fmt.Errorf("ovh: the record is changed, but the zone was not published: %v", err)
	}
	return nil
}
