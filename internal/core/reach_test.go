package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/httpx"
)

func TestUnreachable(t *testing.T) {
	code := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
	defer srv.Close()
	secure := httptest.NewTLSServer(http.NotFoundHandler())
	defer secure.Close()
	c := httpx.New(nil)
	c.Backoff = time.Millisecond
	read := func(url string) error {
		if err := c.GetJSON(context.Background(), url, nil); err != nil {
			return fmt.Errorf("servers: %w", err) // as the adapters do
		}
		return nil
	}
	for want, codes := range map[bool][]int{true: {500, 502, 503}, false: {200, 401, 403, 404, 422}} {
		for _, code = range codes {
			if got := unreachable(read(srv.URL)); got != want {
				t.Errorf("HTTP %d: %v", code, got)
			}
		}
	}
	if !unreachable(read("http://127.0.0.1:1")) {
		t.Error("connection refused is an outage")
	}
	if unreachable(read(secure.URL)) {
		t.Error("an untrusted certificate is not an outage")
	}
	if !unreachable(context.DeadlineExceeded) || unreachable(context.Canceled) || unreachable(errors.New("invalid data")) {
		t.Error("timeout, cancel, bad data")
	}
}
