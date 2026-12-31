// Package expiry warns before a domain name or a TLS certificate expires.
//
// The dates of domain names come from the registries (RDAP), those of
// certificates from the servers that present them. A date that cannot be
// read is never guessed: the item says why, and an administrator may type
// the date of a domain name whose registry publishes nothing.
package expiry

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// Options is what an administrator sets. The zero value watches what the
// inventory holds, with the default delays.
type Options struct {
	DomainDays      int `json:"domain_days,omitempty"`      // warn this long before; default 30
	CertificateDays int `json:"certificate_days,omitempty"` // default 14
	// TypedOnly: only what is typed below, nothing from the inventory.
	TypedOnly bool `json:"typed_only,omitempty"`
	// Domains to watch as well: "example.com", or "example.gg 2027-03-01"
	// with the date to use when the registry does not give it.
	Domains []string `json:"domains,omitempty"`
	// Hosts whose certificate is watched as well: "name" or "name:port".
	// These may be on the local network.
	Hosts []string `json:"hosts,omitempty"`
	// Ignore these names; "*.example.com" ignores all those below it.
	Ignore []string `json:"ignore,omitempty"`
}

const (
	DefaultDomainDays      = 30
	DefaultCertificateDays = 14
	maxTyped               = 200
	httpsPort              = 443
)

var (
	ErrDays  = errors.New("the delays go from 1 to 365 days")
	ErrMany  = errors.New("at most 200 names in each list")
	ErrEntry = errors.New("unreadable entry")
)

// EntryError names the line that was refused.
type EntryError struct{ Entry string }

func (e *EntryError) Error() string { return fmt.Sprintf("%v: %q", ErrEntry, e.Entry) }
func (e *EntryError) Unwrap() error { return ErrEntry }

// Defaults fills what is not set.
func (o *Options) Defaults() {
	if o.DomainDays == 0 {
		o.DomainDays = DefaultDomainDays
	}
	if o.CertificateDays == 0 {
		o.CertificateDays = DefaultCertificateDays
	}
}

// Validate checks the options; call Defaults first.
func (o *Options) Validate() error {
	for _, d := range []int{o.DomainDays, o.CertificateDays} {
		if d < 1 || d > 365 {
			return ErrDays
		}
	}
	if len(o.Domains) > maxTyped || len(o.Hosts) > maxTyped || len(o.Ignore) > maxTyped {
		return ErrMany
	}
	for _, l := range o.Domains {
		if _, _, err := parseDomain(l); err != nil {
			return err
		}
	}
	for _, l := range o.Hosts {
		if _, _, err := parseHost(l); err != nil {
			return err
		}
	}
	for _, l := range o.Ignore {
		if !validName(strings.TrimPrefix(core.CleanHost(l), "*.")) {
			return &EntryError{l}
		}
	}
	return nil
}

var labelRe = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?$`)

func validName(s string) bool {
	if len(s) > 253 {
		return false
	}
	return !slices.ContainsFunc(strings.Split(s, "."), func(l string) bool { return !labelRe.MatchString(l) })
}

// validDomain: what may be asked to a registry.
func validDomain(s string) bool { return validName(s) && strings.Contains(s, ".") }

// parseDomain reads "example.gg" or "example.gg 2027-03-01". The date is
// the last day: it ends with it.
func parseDomain(line string) (string, time.Time, error) {
	f := strings.Fields(line)
	if len(f) == 0 || len(f) > 2 {
		return "", time.Time{}, &EntryError{line}
	}
	name := core.CleanHost(f[0])
	if _, err := netip.ParseAddr(name); err == nil || !validDomain(name) {
		return "", time.Time{}, &EntryError{line}
	}
	if len(f) == 1 {
		return name, time.Time{}, nil
	}
	day, err := time.Parse("2006-01-02", f[1])
	if err != nil {
		if day, err = time.Parse("02/01/2006", f[1]); err != nil {
			return "", time.Time{}, &EntryError{line}
		}
	}
	return name, day.Add(24*time.Hour - time.Second), nil
}

// parseHost reads "name", "name:port", an address or "[v6]:port".
func parseHost(line string) (string, int, error) {
	s, port := core.CleanHost(line), httpsPort
	if _, err := netip.ParseAddr(s); err != nil {
		if h, p, err := net.SplitHostPort(s); err == nil {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return "", 0, &EntryError{line}
			}
			s, port = core.CleanHost(h), n
		}
	}
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		return a.String(), port, nil
	}
	if !validName(s) {
		return "", 0, &EntryError{line}
	}
	return s, port, nil
}

func (o *Options) ignored(name string) bool {
	return slices.ContainsFunc(o.Ignore, func(l string) bool {
		l = core.CleanHost(l)
		if below, ok := strings.CutPrefix(l, "*"); ok { // ".example.com"
			return strings.HasSuffix(name, below)
		}
		return l == name
	})
}

func domainKey(name string) string { return store.ExpiryDomain + ":" + name }

func certificateKey(name string, port int) string {
	return store.ExpiryCertificate + ":" + net.JoinHostPort(name, strconv.Itoa(port))
}

// Targets lists what to watch, sorted by key: the zones, the hostnames of
// the DNS that may answer in HTTPS, the panel nodes, and what was typed.
// Names only an extension gives are left out: looking them up would let it
// send what it reads to whoever holds the domain.
func Targets(inv *core.Inventory, o Options) []store.Expiry {
	found := map[string]store.Expiry{}
	add := func(e store.Expiry) {
		if old, ok := found[e.Key]; ok { // the same name, known twice
			e.Asked, e.Expected, e.Edge = e.Asked || old.Asked, e.Expected || old.Expected, e.Edge || old.Edge
		}
		found[e.Key] = e
	}
	if inv != nil && !o.TypedOnly {
		for _, z := range inv.Zones {
			if n := core.CleanHost(z.Name); n != "" && z.Ref.System != core.SystemExtension && !o.ignored(n) {
				add(store.Expiry{Key: domainKey(n), Kind: store.ExpiryDomain, Name: n, Expected: true})
			}
		}
		for _, h := range core.ResolveHosts(inv, nil) {
			web := slices.ContainsFunc(h.Records, func(r core.HostRecord) bool { return r.Type != "SRV" && r.Ref.System != core.SystemExtension })
			if !web || !validDomain(h.Name) || o.ignored(h.Name) { // wildcards are not valid names
				continue
			}
			add(store.Expiry{Key: certificateKey(h.Name, httpsPort), Kind: store.ExpiryCertificate, Name: h.Name, Port: httpsPort,
				Edge: h.Via == core.ViaProxy || h.Via == core.ViaTunnel})
		}
		for _, n := range inv.Nodes {
			name := core.CleanHost(n.FQDN)
			if _, err := netip.ParseAddr(name); err == nil {
				continue // certificates are for names
			}
			if n.TLSPort < 1 || n.TLSPort > 65535 || !validDomain(name) || o.ignored(name) {
				continue
			}
			add(store.Expiry{Key: certificateKey(name, n.TLSPort), Kind: store.ExpiryCertificate, Name: name, Port: n.TLSPort, Expected: true})
		}
	}
	for _, l := range o.Domains {
		if n, day, err := parseDomain(l); err == nil && !o.ignored(n) {
			add(store.Expiry{Key: domainKey(n), Kind: store.ExpiryDomain, Name: n, Asked: true, Expected: true, Typed: day})
		}
	}
	for _, l := range o.Hosts {
		if n, port, err := parseHost(l); err == nil && !o.ignored(n) {
			add(store.Expiry{Key: certificateKey(n, port), Kind: store.ExpiryCertificate, Name: n, Port: port, Asked: true, Expected: true})
		}
	}
	out := make([]store.Expiry, 0, len(found))
	for _, e := range found {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// State of an item, from the most to the least urgent.
type State string

const (
	Expired State = "expired"
	Soon    State = "soon"
	Unknown State = "unknown" // no date, although one is expected
	OK      State = "ok"
	None    State = "none" // nothing to watch: this name does not serve HTTPS
)

var States = []State{Expired, Soon, Unknown, OK, None}

// Date is the date to trust: the last one read, unless reading fails and
// an administrator typed one.
func Date(e store.Expiry) (at time.Time, typed bool) {
	// Being asked to wait is no failure: the date read is still the best one.
	if !e.Typed.IsZero() && (e.Expires.IsZero() || e.Reason != "" && e.Reason != ReasonLimited) {
		return e.Typed, true
	}
	return e.Expires, false
}

// window is how long before the end to warn. Short-lived certificates are
// renewed late by design: they get a quarter of their life at most.
func window(e store.Expiry, o Options) time.Duration {
	if e.Kind == store.ExpiryDomain {
		return time.Duration(o.DomainDays) * 24 * time.Hour
	}
	w := time.Duration(o.CertificateDays) * 24 * time.Hour
	if life := e.Expires.Sub(e.From); !e.From.IsZero() && life > 0 {
		w = min(w, life/4)
	}
	return w
}

// StateOf judges an item; o has its defaults.
func StateOf(e store.Expiry, o Options, now time.Time) State {
	at, _ := Date(e)
	switch {
	case e.Flag == FlagLost:
		return Expired
	case at.IsZero() && !e.Expected:
		return None
	case at.IsZero():
		return Unknown
	case !at.After(now):
		return Expired
	case at.Sub(now) <= window(e, o):
		return Soon
	}
	return OK
}

// Days left, rounded down; negative once expired.
func Days(at, now time.Time) int {
	d := at.Sub(now)
	if d < 0 {
		return -int(-d/(24*time.Hour)) - 1
	}
	return int(d / (24 * time.Hour))
}

// steps are the days before the end when a reminder is sent, besides the
// start of the window. Then one goes each week.
var steps = []int{0, 1, 3, 7, 14}

// level names the reminder due now for an item that needs one: it changes
// when the next one has to go, and when the date changes.
func level(e store.Expiry, now time.Time) string {
	at, _ := Date(e)
	days := Days(at, now)
	step := "first"
	switch {
	case !at.After(now):
		step = fmt.Sprintf("late-%d", (-days-1)/7)
	default:
		for _, s := range steps {
			if days <= s {
				step = strconv.Itoa(s)
				break
			}
		}
	}
	if e.Flag == FlagLost {
		step = "lost"
	}
	return at.UTC().Format(time.RFC3339) + "/" + step
}

// HostPort is the name as people write it: without the usual port.
func HostPort(e store.Expiry) string {
	if e.Port == 0 || e.Port == httpsPort {
		return e.Name
	}
	return net.JoinHostPort(e.Name, strconv.Itoa(e.Port))
}
