package httpx

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fast(h map[string]string) *Client {
	c := New(h)
	c.Backoff = time.Millisecond
	return c
}

// WHMCS puts its credentials in the form body and other systems in custom
// headers: neither may follow a redirect to another address.
func TestCredentialsNeverFollowARedirect(t *testing.T) {
	var leaked atomic.Value
	leaked.Store("")
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		leaked.Store(leaked.Load().(string) + string(b) + r.Header.Get("Authorization") + r.Header.Get("X-Key"))
		w.Write([]byte(`{}`))
	}))
	defer other.Close()
	src := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer src.Close()
	c := fast(map[string]string{"Authorization": "Bearer s3cret", "X-Key": "s3cret"})
	ctx := context.Background()
	var out any
	for name, err := range map[string]error{
		"read":  c.PostFormRead(ctx, src.URL, "read", url.Values{"secret": {"s3cret"}}, &out),
		"write": c.PostFormWrite(ctx, src.URL, "write", url.Values{"secret": {"s3cret"}}, &out),
		"get":   c.GetJSON(ctx, src.URL, &out),
		"post":  c.Post(ctx, src.URL, map[string]string{"k": "s3cret"}, nil),
	} {
		if err == nil {
			t.Errorf("%s: a redirect to another address must be an error", name)
		}
	}
	if got := leaked.Load().(string); strings.Contains(got, "s3cret") {
		t.Fatalf("secret sent to another address: %q", got)
	}
}

// A 302 turns a POST into a GET: the write would look done without being done.
func TestWriteDoesNotFollowRedirects(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /suspend", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/login", http.StatusFound) })
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if err := fast(nil).Post(context.Background(), srv.URL+"/suspend", nil, nil); err == nil {
		t.Fatal("a redirected write was reported as a success")
	}
}

func TestReadFollowsSameHostRedirect(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /a", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/a/", http.StatusMovedPermanently) })
	mux.HandleFunc("GET /a/", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"ok":true}`)) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	var out struct{ OK bool }
	if err := fast(nil).GetJSON(context.Background(), srv.URL+"/a", &out); err != nil || !out.OK {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestRetries(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2: // connection cut: a read is safe to try again
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()
	var out struct{ OK bool }
	if err := fast(nil).GetJSON(context.Background(), srv.URL, &out); err != nil || !out.OK {
		t.Fatalf("after %d tries: %v", n.Load(), err)
	}
	n.Store(0)
	if err := fast(nil).Post(context.Background(), srv.URL, nil, nil); err == nil || n.Load() != 1 {
		t.Fatalf("a write is never retried: %d tries, err %v", n.Load(), err)
	}
}

// Waiting longer than the time left is pointless: say so at once.
func TestRetryAfterBeyondDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "50")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err := fast(nil).GetJSON(ctx, srv.URL, nil)
	if err == nil || !strings.Contains(err.Error(), "429") || time.Since(start) > 2*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
}

// The answer of another system must not write its own lines in the log.
func TestStatusErrorOnOneLine(t *testing.T) {
	err := &StatusError{Code: 403, URL: "GET http://a.test", Body: "{\n  \"message\": \"no\"\r\n}\n2027-01-01 fake line"}
	if got, want := err.Error(), `GET http://a.test: HTTP 403: { "message": "no" } 2027-01-01 fake line`; got != want {
		t.Errorf("%q", got)
	}
}
