package probe

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kenyrb974/cairn/internal/httpx"
)

const (
	timeout  = 10 * time.Second
	maxPage  = 1 << 20
	maxHops  = 5
	agentTag = "Cairn"
)

// witnesses are public servers known to answer. They are only contacted
// when every check of the Internet fails at once.
var witnesses = []string{"1.1.1.1:443", "8.8.8.8:443", "9.9.9.9:443"}

var dnsPort = "53" // changed by the tests

// Net is the Prober that uses the network.
type Net struct {
	Witnesses []string // default: witnesses
}

// wsaRefused is what Windows says instead of ECONNREFUSED.
const wsaRefused = syscall.Errno(10061)

var errHops = errors.New("too many redirects")

func (n *Net) Probe(ctx context.Context, c Check) Reading {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	var r Reading
	switch c.Kind {
	case KindHTTP:
		r = page(ctx, c)
	case KindTCP:
		conn, err := httpx.Dialer(timeout).DialContext(ctx, "tcp", c.Target)
		if err == nil {
			conn.Close()
		}
		r = reading(err)
	case KindDNS:
		r = name(ctx, c)
	default:
		return Reading{Reason: ReasonOther}
	}
	r.Took = time.Since(start)
	return r
}

func reading(err error) Reading { return Reading{OK: err == nil, Reason: reasonOf(err)} }

func reasonOf(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var ne net.Error
	switch {
	case err == nil:
		return ""
	case errors.Is(err, httpx.ErrForbiddenAddress):
		return ReasonAddress
	case errors.Is(err, errHops):
		return ReasonRedirect
	case errors.As(err, &dns):
		return ReasonDNS
	case errors.As(err, &cert), errors.As(err, &record), errors.As(err, &alert), errors.Is(err, http.ErrSchemeMismatch):
		return ReasonTLS
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, wsaRefused):
		return ReasonRefused
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return ReasonTimeout
	}
	return ReasonOther
}

// page asks for a web page, on a new connection each time: a customer has
// none open.
func page(ctx context.Context, c Check) Reading {
	tr := httpx.Transport()
	tr.Proxy, tr.DisableKeepAlives = nil, true
	client := &http.Client{Transport: tr, CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if c.Status >= 300 && c.Status < 400 {
			return http.ErrUseLastResponse // the redirection is what is expected
		}
		if len(via) > maxHops {
			return errHops
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Target, nil)
	if err != nil {
		return reading(err)
	}
	req.Header.Set("User-Agent", agentTag)
	res, err := client.Do(req)
	if err != nil {
		return reading(err)
	}
	defer res.Body.Close()
	r := Reading{Code: res.StatusCode}
	if c.Status != 0 && res.StatusCode != c.Status || c.Status == 0 && res.StatusCode >= 400 {
		r.Reason = ReasonStatus
		return r
	}
	if c.Contains != "" {
		body, err := io.ReadAll(io.LimitReader(res.Body, maxPage))
		if !bytes.Contains(body, []byte(c.Contains)) {
			if r.Reason = ReasonContent; err != nil {
				r.Reason = reasonOf(err)
			}
			return r
		}
	}
	r.OK = true
	return r
}

func resolver(address string) *net.Resolver {
	if address == "" {
		return net.DefaultResolver
	}
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return httpx.Dialer(timeout).DialContext(ctx, network, net.JoinHostPort(address, dnsPort))
	}}
}

func name(ctx context.Context, c Check) Reading {
	// The final dot keeps the search domains of the machine out of it.
	got, err := lookup(ctx, resolver(c.Resolver), strings.TrimSuffix(c.Target, ".")+".", c.Record)
	if err == nil && len(got) == 0 {
		return Reading{Reason: ReasonDNS}
	}
	if err != nil {
		return reading(err)
	}
	if c.Answer != "" && !answered(c, got) {
		return Reading{Reason: ReasonAnswer}
	}
	return Reading{OK: true}
}

func answered(c Check, got []string) bool {
	if want, err := netip.ParseAddr(c.Answer); err == nil {
		return slices.ContainsFunc(got, func(g string) bool { a, err := netip.ParseAddr(g); return err == nil && a.Unmap() == want.Unmap() })
	}
	if c.Record == "TXT" {
		return slices.Contains(got, c.Answer)
	}
	return slices.ContainsFunc(got, func(g string) bool {
		return strings.EqualFold(strings.TrimSuffix(g, "."), strings.TrimSuffix(c.Answer, "."))
	})
}

func lookup(ctx context.Context, r *net.Resolver, name, record string) ([]string, error) {
	var out []string
	switch record {
	case "MX":
		list, err := r.LookupMX(ctx, name)
		for _, x := range list {
			out = append(out, x.Host)
		}
		return out, err
	case "TXT":
		return r.LookupTXT(ctx, name)
	case "NS":
		list, err := r.LookupNS(ctx, name)
		for _, x := range list {
			out = append(out, x.Host)
		}
		return out, err
	}
	network := "ip4"
	if record == "AAAA" {
		network = "ip6"
	}
	list, err := r.LookupNetIP(ctx, network, name)
	for _, a := range list {
		out = append(out, a.Unmap().String())
	}
	return out, err
}

func (n *Net) Online(ctx context.Context) bool {
	list := n.Witnesses
	if list == nil {
		list = witnesses
	}
	ctx, cancel := context.WithTimeout(ctx, timeout/2)
	defer cancel()
	ok := make(chan bool, len(list))
	for _, w := range list {
		go func() {
			conn, err := httpx.Dialer(timeout).DialContext(ctx, "tcp", w)
			if err == nil {
				conn.Close()
			}
			ok <- err == nil
		}()
	}
	for range list {
		if <-ok {
			return true
		}
	}
	return false
}

func (n *Net) Outside(ctx context.Context, c Check) bool {
	host := ""
	switch c.Kind {
	case KindHTTP:
		if u, err := url.Parse(c.Target); err == nil {
			host = u.Hostname()
		}
	case KindTCP:
		host, _, _ = SplitTarget(c.Target)
	case KindDNS:
		if c.Resolver == "" {
			return true
		}
		host = c.Resolver
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return httpx.Public(a)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	list, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	return err != nil || slices.ContainsFunc(list, httpx.Public)
}
