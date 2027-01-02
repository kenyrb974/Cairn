package expiry

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/httpx"
)

// Why a date could not be read. A refused connection, silence and a server
// that does not speak TLS are one reason on purpose: the page must not tell
// which ports of the local network are open.
const (
	ReasonNoHTTPS   = "no_https"
	ReasonNoDNS     = "no_dns"
	ReasonPrivate   = "private"    // found in the DNS, but not on the public Internet
	ReasonOtherName = "other_name" // the certificate is for another name

	ReasonNoRegistry = "no_registry" // this ending publishes no RDAP service
	ReasonNotFound   = "not_found"   // unknown to the registry
	ReasonNoDate     = "no_date"     // the registry answers without a date
	ReasonIDN        = "idn"
	ReasonLimited    = "limited" // too many questions: later
	ReasonRefused    = "refused" // for a while, or for good from this address
	ReasonRegistry   = "registry"
	ReasonList       = "registry_list" // the list of the registries (IANA)
)

// Remarks on a reading that worked.
const (
	// FlagLost: the name expired and is in its redemption period, or about
	// to be deleted, whatever date the registry shows.
	FlagLost = "lost"
	// FlagAutoRenew: the registry extended the name by itself. It takes the
	// extension back when the registrar was not paid.
	FlagAutoRenew = "auto_renew"
	// FlagOtherName: a typed host presents a certificate for another name.
	FlagOtherName = "other_name"
)

// ProbeError carries one of the reasons.
type ProbeError struct {
	Reason string
	Err    error
}

func (e *ProbeError) Error() string {
	if e.Err == nil {
		return e.Reason
	}
	return e.Reason + ": " + e.Err.Error()
}
func (e *ProbeError) Unwrap() error { return e.Err }

func reasonOf(err error) string {
	var p *ProbeError
	if errors.As(err, &p) {
		return p.Reason
	}
	return ReasonRegistry
}

// Reading is what a probe found.
type Reading struct {
	Expires time.Time
	From    time.Time // certificates
	Flag    string
}

// Prober reads the dates. Prober{} asks the real registries and servers.
type Prober interface {
	// Domain asks the registry of a domain name.
	Domain(ctx context.Context, name string) (Reading, error)
	// Certificate reads the certificate a server presents. Unless asked, a
	// name that leads to a private address is not contacted.
	Certificate(ctx context.Context, name string, port int, asked bool) (Reading, error)
}

// Net is the Prober that uses the network.
type Net struct {
	List   string        // of the registries; default IANA's
	Client *http.Client  // default: public addresses only, HTTPS only
	Pause  time.Duration // between two questions to the registries; default 1s, <0: none
	Now    func() time.Time

	// dial replaces the network of Certificate (tests).
	dial func(ctx context.Context, network, address string) (net.Conn, error)

	mu       sync.Mutex // one question at a time
	last     time.Time
	servers  map[string]string // ending -> address
	readAt   time.Time
	blocked  map[string]time.Time // registries that asked to wait
	fallback *http.Client
}

const (
	registryList = "https://data.iana.org/rdap/dns.json"
	listAge      = 24 * time.Hour
	maxAnswer    = 4 << 20
	probeTimeout = 8 * time.Second
	askTimeout   = 15 * time.Second
	userAgent    = "Cairn"
)

func (n *Net) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return time.Now()
}

func httpsRedirects(req *http.Request, via []*http.Request) error {
	if len(via) > 3 {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != "https" {
		return errors.New("redirected outside HTTPS")
	}
	return nil
}

// client never goes through a proxy: the check of the address would then
// be made on the proxy's.
func (n *Net) client() *http.Client {
	if n.Client != nil {
		return n.Client
	}
	if n.fallback == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy, tr.DialContext = nil, httpx.PublicDialer(10*time.Second).DialContext
		n.fallback = &http.Client{Transport: tr, CheckRedirect: httpsRedirects}
	}
	return n.fallback
}

// get reads a JSON document. The status is 0 when there was no answer.
func (n *Net) get(ctx context.Context, address string, out any) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/rdap+json, application/json")
	req.Header.Set("User-Agent", userAgent)
	res, err := n.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return res, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return res, json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(out)
}

// unlisted are registries that give the dates but are not in IANA's list,
// each checked by hand. The list wins as soon as it names them.
var unlisted = map[string]string{
	"ac": "https://rdap.identitydigital.services/rdap/",
	"io": "https://rdap.identitydigital.services/rdap/",
	"me": "https://rdap.identitydigital.services/rdap/",
	"sh": "https://rdap.identitydigital.services/rdap/",
	"us": "https://rdap.nic.us/",
}

// loadList reads IANA's list of registries, once a day (RFC 9224).
func (n *Net) loadList(ctx context.Context) error {
	if n.servers != nil && n.now().Sub(n.readAt) < listAge {
		return nil
	}
	list := n.List
	if list == "" {
		list = registryList
	}
	var doc struct {
		Services [][][]string `json:"services"` // [[endings], [addresses]]
	}
	_, err := n.get(ctx, list, &doc)
	if err == nil && len(doc.Services) == 0 {
		err = errors.New("empty list")
	}
	if err != nil {
		if n.servers != nil { // yesterday's list is good enough
			return nil
		}
		return &ProbeError{ReasonList, err}
	}
	servers := map[string]string{}
	for _, s := range doc.Services {
		if len(s) != 2 {
			continue
		}
		i := slices.IndexFunc(s[1], func(u string) bool { return strings.HasPrefix(u, "https://") })
		if i < 0 {
			continue
		}
		for _, ending := range s[0] {
			servers[strings.ToLower(ending)] = strings.TrimSuffix(s[1][i], "/") + "/"
		}
	}
	n.servers, n.readAt = servers, n.now()
	return nil
}

func (n *Net) wait(ctx context.Context) error {
	pause := n.Pause
	if pause == 0 {
		pause = time.Second
	}
	if left := pause - time.Since(n.last); left > 0 {
		select {
		case <-time.After(left):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	n.last = time.Now()
	return nil
}

func (n *Net) Domain(ctx context.Context, name string) (Reading, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !validDomain(name) {
		return Reading{}, &ProbeError{Reason: ReasonIDN}
	}
	if err := n.loadList(ctx); err != nil {
		return Reading{}, err
	}
	base := ""
	for rest, ok := name, true; ok && base == ""; {
		if _, rest, ok = strings.Cut(rest, "."); ok {
			base = cmp.Or(n.servers[rest], unlisted[rest])
		}
	}
	if base == "" {
		return Reading{}, &ProbeError{Reason: ReasonNoRegistry}
	}
	if n.now().Before(n.blocked[base]) {
		return Reading{}, &ProbeError{Reason: ReasonLimited}
	}
	if err := n.wait(ctx); err != nil {
		return Reading{}, err
	}
	var doc struct {
		LDHName string   `json:"ldhName"`
		Status  []string `json:"status"`
		Events  []struct {
			Action string `json:"eventAction"`
			Date   string `json:"eventDate"`
		} `json:"events"`
	}
	res, err := n.get(ctx, base+"domain/"+url.PathEscape(name), &doc)
	if err != nil {
		code := 0
		if res != nil {
			code = res.StatusCode
		}
		switch code {
		case http.StatusNotFound:
			return Reading{}, &ProbeError{ReasonNotFound, err}
		case http.StatusForbidden:
			return Reading{}, &ProbeError{ReasonRefused, err}
		case http.StatusTooManyRequests, http.StatusServiceUnavailable:
			if n.blocked == nil {
				n.blocked = map[string]time.Time{}
			}
			n.blocked[base] = n.now().Add(retryAfter(res))
			return Reading{}, &ProbeError{ReasonLimited, err}
		}
		return Reading{}, &ProbeError{ReasonRegistry, err}
	}
	if !strings.EqualFold(strings.TrimSuffix(doc.LDHName, "."), name) {
		return Reading{}, &ProbeError{ReasonRegistry, errors.New("the answer is about another name")}
	}
	var r Reading
	for _, st := range doc.Status {
		switch strings.ToLower(st) {
		case "redemption period", "pending delete", "pending restore":
			r.Flag = FlagLost
		case "auto renew period":
			if r.Flag == "" {
				r.Flag = FlagAutoRenew
			}
		}
	}
	for _, e := range doc.Events {
		if !strings.EqualFold(e.Action, "expiration") {
			continue
		}
		at, err := time.Parse(time.RFC3339, e.Date)
		if err != nil {
			return Reading{}, &ProbeError{ReasonNoDate, errors.New("unreadable date")}
		}
		r.Expires = at.UTC()
		return r, nil
	}
	return Reading{}, &ProbeError{Reason: ReasonNoDate}
}

func retryAfter(res *http.Response) time.Duration {
	if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
		return min(time.Duration(s)*time.Second, 24*time.Hour)
	}
	return time.Hour
}

// Certificate opens a TLS connection only to look at what is presented: it
// accepts any certificate, since an expired one is what it is looking for,
// and sends nothing.
func (n *Net) Certificate(ctx context.Context, name string, port int, asked bool) (Reading, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	dial := n.dial
	if dial == nil {
		d := httpx.PublicDialer(probeTimeout)
		if asked {
			d = httpx.Dialer(probeTimeout)
		}
		dial = d.DialContext
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(name, strconv.Itoa(port)))
	if err != nil {
		var dns *net.DNSError
		switch {
		case errors.Is(err, httpx.ErrNotPublic):
			return Reading{}, &ProbeError{ReasonPrivate, err}
		case errors.As(err, &dns):
			return Reading{}, &ProbeError{ReasonNoDNS, err}
		}
		return Reading{}, &ProbeError{ReasonNoHTTPS, err}
	}
	defer conn.Close()
	var leaf *x509.Certificate
	c := tls.Client(conn, &tls.Config{
		ServerName:         name,
		InsecureSkipVerify: true,             // see above
		MinVersion:         tls.VersionTLS10, // old equipment has certificates too
		// Kept from here, so that a server which then asks for a client
		// certificate is read as well.
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) > 0 {
				leaf, _ = x509.ParseCertificate(raw[0])
			}
			return nil
		},
	})
	err = c.HandshakeContext(ctx)
	if leaf == nil {
		return Reading{}, &ProbeError{ReasonNoHTTPS, err}
	}
	r := Reading{Expires: leaf.NotAfter.UTC(), From: leaf.NotBefore.UTC()}
	if leaf.VerifyHostname(name) != nil {
		if !asked {
			return Reading{}, &ProbeError{Reason: ReasonOtherName}
		}
		r.Flag = FlagOtherName
	}
	return r, nil
}
