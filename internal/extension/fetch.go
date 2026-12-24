package extension

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

// An extension has no network of its own: Cairn makes its HTTP requests,
// to approved addresses only. Two ways to approve one:
//   - the permission network:HOST, for HTTPS to a public address;
//   - a setting of type url, filled by an administrator, for that exact
//     origin, which may be on the local network.

const (
	fetchTimeout = 20 * time.Second
	maxFetchBody = 512 << 10
)

var fetchMethods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}

// Headers that change where a request goes or how it is framed.
var fetchRefused = []string{"host", "connection", "proxy-authorization", "proxy-connection", "transfer-encoding", "content-length", "te", "trailer", "upgrade", "keep-alive"}

var errAddress = errors.New("address not allowed")

// allowed says how an address was approved.
func (ses *session) allowed(raw string) (local, ok bool) {
	o, err := origin(raw)
	if err != nil {
		return false, false
	}
	for _, f := range ses.m.Config {
		if f.Type == "url" && ses.config[f.Key] != "" {
			if c, err := origin(ses.config[f.Key]); err == nil && c == o {
				return true, true
			}
		}
	}
	host, isTLS := strings.CutPrefix(o, "https://")
	host, std := strings.CutSuffix(host, ":443")
	return false, isTLS && std && ses.can(netPrefix+host)
}

// Shared address space and other ranges netip does not call private.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"),
}

// checkAddr runs on the address really dialled, after name resolution, so
// that a public name cannot lead inside.
func checkAddr(ip netip.Addr, local bool) error {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() { // link-local: cloud metadata
		return errAddress
	}
	if local {
		return nil
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() ||
		slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(ip) }) {
		return errAddress
	}
	return nil
}

func fetchClient(local bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return errAddress
		}
		return checkAddr(ap.Addr().WithZone(""), local)
	}}
	return &http.Client{
		Timeout: fetchTimeout,
		// No Proxy: a proxy would resolve the name itself, past checkAddr.
		Transport: &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true, TLSHandshakeTimeout: 10 * time.Second,
			MaxResponseHeaderBytes: 64 << 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // the extension decides, and is checked again
	}
}

func (ses *session) fetch(ctx context.Context, p protocol.FetchParams) (any, *protocol.Error) {
	if p.Method == "" {
		p.Method = "GET"
	}
	if !slices.Contains(fetchMethods, p.Method) {
		return nil, fail(protocol.CodeInvalidParams, "method: one of "+strings.Join(fetchMethods, ", "))
	}
	u, err := url.Parse(p.URL)
	if err != nil || len(p.URL) > 8192 {
		return nil, fail(protocol.CodeInvalidParams, "url: invalid")
	}
	local, ok := ses.allowed(p.URL)
	if !ok {
		return nil, ses.forbidden(netPrefix + cut(u.Host, 100))
	}
	req, err := http.NewRequestWithContext(ctx, p.Method, p.URL, strings.NewReader(p.Body))
	if err != nil {
		return nil, fail(protocol.CodeInvalidParams, "url: invalid")
	}
	req.Header.Set("User-Agent", "cairn-extension")
	for k, v := range p.Headers {
		if slices.Contains(fetchRefused, strings.ToLower(strings.TrimSpace(k))) {
			return nil, fail(protocol.CodeInvalidParams, "header not allowed: "+cut(k, 60))
		}
		req.Header.Set(k, v)
	}
	note := func(what string) { // never the path nor the headers: they may hold a secret
		ses.r.log.add(ses.r.s.Now(), "cairn", fmt.Sprintf("requête %s %s : %s", p.Method, u.Host, what))
	}
	res, err := fetchClient(local).Do(req)
	if err != nil {
		if errors.Is(err, errAddress) {
			note("refusée, adresse interne")
			return nil, fail(protocol.CodeForbidden, "this name leads to an internal address")
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		note(err.Error())
		return nil, fail(protocol.CodeUnavailable, "request failed: "+cut(err.Error(), 200))
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxFetchBody+1))
	if err != nil {
		return nil, fail(protocol.CodeUnavailable, "request failed while reading the answer")
	}
	if len(body) > maxFetchBody {
		return nil, fail(protocol.CodeQuota, "answer larger than 512 KiB")
	}
	if !utf8.Valid(body) {
		return nil, fail(protocol.CodeUnavailable, "answer is not UTF-8 text")
	}
	note(res.Status)
	out := protocol.FetchResult{Status: res.StatusCode, Headers: map[string]string{}, Body: string(body)}
	for k := range res.Header {
		if k != "Set-Cookie" {
			out.Headers[strings.ToLower(k)] = res.Header.Get(k)
		}
	}
	return out, nil
}
