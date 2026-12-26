// Package httpx is a small JSON client with timeouts. Reads are retried a
// few times on 429, 5xx and cut connections; writes (Post, PostFormWrite)
// are sent once. Credentials never follow a redirect to another address.
package httpx

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	neturl "net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	HTTP       *http.Client
	Headers    map[string]string
	MaxRetries int
	Backoff    time.Duration
}

func New(headers map[string]string) *Client {
	return &Client{
		HTTP:       &http.Client{Timeout: 30 * time.Second, Transport: sharedTransport, CheckRedirect: checkRedirect},
		Headers:    headers,
		MaxRetries: 3,
		Backoff:    500 * time.Millisecond,
	}
}

// checkRedirect follows a redirect only for a GET that stays on the same
// address. Headers and forms carry credentials, and a redirected POST may
// become a GET: the write would look done without being done.
func checkRedirect(req *http.Request, via []*http.Request) error {
	first := via[0]
	if first.Method != http.MethodGet || req.URL.Scheme != first.URL.Scheme || req.URL.Host != first.URL.Host {
		return http.ErrUseLastResponse // reported by do as a StatusError
	}
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	return nil
}

// StatusError is returned for non-2xx responses. The body is truncated and
// never contains request headers, so tokens do not leak into logs.
type StatusError struct {
	Code int
	URL  string
	Body string
}

func (e *StatusError) Error() string {
	// On one line: a page of JSON would fill the log, and could imitate it.
	return fmt.Sprintf("%s: HTTP %d: %s", e.URL, e.Code, strings.Join(strings.Fields(e.Body), " "))
}

// GetJSON performs a GET and decodes the JSON body into out.
func (c *Client) GetJSON(ctx context.Context, url string, out any) error {
	return c.read(ctx, "GET "+url, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	}, out)
}

// GetWith performs a GET whose request is prepared on each attempt
// (signature, short-lived bearer token) and whose body is decoded by
// decode (XML...). label replaces the URL in errors.
func (c *Client) GetWith(ctx context.Context, url, label string, prepare func(*http.Request) error, decode func(io.Reader) error) error {
	return c.retry(ctx, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		c.setHeaders(req)
		if prepare != nil {
			if err := prepare(req); err != nil {
				return err
			}
		}
		return c.do(req, label, decode)
	})
}

// PostFormRead sends a form POST for an API that uses POST for reads
// (WHMCS). It is retried like a GET, so it must only be used for actions
// that do not change anything. label is used in errors instead of the
// body, which contains credentials.
func (c *Client) PostFormRead(ctx context.Context, url, label string, form neturl.Values, out any) error {
	enc := form.Encode()
	return c.read(ctx, "POST "+url+" "+label, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(enc))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		return req, err
	}, out)
}

// PostFormWrite sends a form POST that changes something. Never retried.
func (c *Client) PostFormWrite(ctx context.Context, url, label string, form neturl.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.write(req, "POST "+url+" "+label, out)
}

func (c *Client) read(ctx context.Context, label string, newReq func() (*http.Request, error), out any) error {
	return c.retry(ctx, func() error {
		req, err := newReq()
		if err != nil {
			return err
		}
		return c.once(req, label, out)
	})
}

func (c *Client) retry(ctx context.Context, attemptFn func() error) error {
	var lastErr error
	for attempt := 0; attempt <= c.MaxRetries; attempt++ {
		if attempt > 0 {
			wait := c.Backoff * time.Duration(1<<(attempt-1))
			wait += rand.N(wait/4 + 1) // sources do not retry in step
			if ra, ok := lastErr.(*retryAfter); ok && ra.d > 0 {
				wait = ra.d
			}
			// Waiting past the deadline would only hide the reason.
			if end, ok := ctx.Deadline(); wait > maxWait || ok && time.Until(end) <= wait {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		err := attemptFn()
		if err == nil {
			return nil
		}
		lastErr = err
		if ra, ok := err.(*retryAfter); ok {
			lastErr = ra
			continue
		}
		return err
	}
	if ra, ok := lastErr.(*retryAfter); ok {
		return ra.err
	}
	return lastErr
}

// maxWait is the longest Retry-After that is honoured.
const maxWait = time.Minute

// retryAfter marks an error worth another try, after d when it is set.
type retryAfter struct {
	err error
	d   time.Duration
}

func (r *retryAfter) Error() string { return r.err.Error() }

func (c *Client) setHeaders(req *http.Request) {
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
}

func (c *Client) once(req *http.Request, label string, out any) error {
	c.setHeaders(req)
	var decode func(io.Reader) error
	if out != nil {
		decode = func(r io.Reader) error { return json.NewDecoder(r).Decode(out) }
	}
	return c.do(req, label, decode)
}

func (c *Client) do(req *http.Request, label string, decode func(io.Reader) error) error {
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if transient(req.Context(), err) {
			return &retryAfter{err: err}
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		var d time.Duration
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 && s <= 86400 {
			d = time.Duration(s) * time.Second
		}
		return &retryAfter{err: &StatusError{resp.StatusCode, label, string(body)}, d: d}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if to, err := resp.Location(); err == nil {
			return &StatusError{resp.StatusCode, label, "redirected to " + to.Scheme + "://" + to.Host + ", not followed: check the url of this source"}
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &StatusError{resp.StatusCode, label, string(body)}
	}
	if decode == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := decode(io.LimitReader(resp.Body, maxBody)); err != nil {
		return fmt.Errorf("%s: decode: %w", label, err)
	}
	return nil
}

// transient reports a connection that was refused or cut. A timeout is not
// retried: it already took its share of the caller's time.
func transient(ctx context.Context, err error) bool {
	var ue *neturl.Error
	var ce *tls.CertificateVerificationError
	return ctx.Err() == nil && errors.As(err, &ue) && !ue.Timeout() && !errors.As(err, &ce)
}

// maxBody bounds a decoded response (64 MiB).
const maxBody = 64 << 20

// Post sends a POST with an optional JSON body. Writes are never retried:
// a timeout may hide a request that did reach the server, and the caller
// verifies the result by reading the object again.
func (c *Client) Post(ctx context.Context, url string, body any, out any) error {
	return c.send(ctx, http.MethodPost, url, body, out)
}

// Put is like Post.
func (c *Client) Put(ctx context.Context, url string, body any, out any) error {
	return c.send(ctx, http.MethodPut, url, body, out)
}

// Patch is like Post.
func (c *Client) Patch(ctx context.Context, url string, body any, out any) error {
	return c.send(ctx, http.MethodPatch, url, body, out)
}

// Delete is like Post, without a body.
func (c *Client) Delete(ctx context.Context, url string) error {
	return c.send(ctx, http.MethodDelete, url, nil, nil)
}

func (c *Client) send(ctx context.Context, method, url string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.write(req, method+" "+url, out)
}

// write sends a request once.
func (c *Client) write(req *http.Request, label string, out any) error {
	err := c.once(req, label, out)
	if ra, ok := err.(*retryAfter); ok {
		return ra.err
	}
	return err
}

// WithCAFile trusts an extra PEM certificate authority on top of the
// system pool (Proxmox self-signed certificates). TLS verification is
// never disabled. path may also be the PEM text itself, for a certificate
// pasted in the console.
func (c *Client) WithCAFile(path string) error {
	pem := []byte(path)
	if IsPEM(path) {
		path = "(console)"
	} else {
		var err error
		if pem, err = os.ReadFile(path); err != nil {
			return fmt.Errorf("read ca_file: %w", err)
		}
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return fmt.Errorf("ca_file %s: no PEM certificate found", path)
	}
	tr := Transport()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	c.HTTP.Transport = tr
	return nil
}

// IsPEM tells a pasted certificate from a path.
func IsPEM(s string) bool { return strings.HasPrefix(strings.TrimSpace(s), "-----BEGIN ") }
