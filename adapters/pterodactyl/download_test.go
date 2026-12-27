package pterodactyl

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/httpx"
)

// A node, or a store, that cuts the backup again and again: it arrives whole.
func TestDownloadGoesOn(t *testing.T) {
	want := make([]byte, 3<<20)
	_, _ = rand.Read(want)
	for name, c := range map[string]struct {
		ranges bool // as S3 does, unlike a node
		cuts   int  // answers that end early
		quiet  bool // they do not end: nothing comes any more
		change bool // another backup answers the second time
		gone   bool // no longer there the second time
		err    error
	}{
		"whole":          {},
		"node":           {cuts: 3},
		"store":          {ranges: true, cuts: 3},
		"silent node":    {cuts: 2, quiet: true},
		"another backup": {cuts: 1, change: true, err: errBackupChanged},
		"gone":           {cuts: 1, gone: true, err: &httpx.StatusError{}},
		"never comes":    {cuts: 1000, err: io.ErrUnexpectedEOF},
	} {
		t.Run(name, func(t *testing.T) {
			n := 0
			var srv *httptest.Server
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/client/servers/u/backups/b/download", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"attributes":{"url":"%s/file?token=secret%d"}}`, srv.URL, n)
			})
			mux.HandleFunc("GET /file", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("token") != "secret"+strconv.Itoa(n) {
					t.Error("an address used twice")
				}
				n++
				all, from := want, 0
				if n > 1 && c.change {
					all = want[1:]
				}
				if n > 1 && c.gone {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if h := r.Header.Get("Range"); h != "" && c.ranges {
					from, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(h, "bytes="), "-"))
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(all)-1, len(all)))
				}
				w.Header().Set("Content-Length", strconv.Itoa(len(all)-from))
				if from > 0 {
					w.WriteHeader(http.StatusPartialContent)
				}
				end := len(all)
				if n <= c.cuts {
					end = min(len(all), (len(all)*n)/(c.cuts+1)+1)
					if c.err == io.ErrUnexpectedEOF {
						end = 1000
					}
				}
				if from < end {
					_, _ = w.Write(all[from:end])
				}
				if end < len(all) {
					w.(http.Flusher).Flush()
					if c.quiet {
						<-r.Context().Done()
					}
					panic(http.ErrAbortHandler)
				}
			})
			srv = httptest.NewServer(mux)
			defer srv.Close()
			p := fakePlace(srv.URL)
			d := &download{p: p, ctx: t.Context(), id: "b", size: -1, stall: 200 * time.Millisecond}
			if err := d.open(); err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			got, err := io.ReadAll(d)
			var se *httpx.StatusError
			switch {
			case c.err == nil:
				if err != nil || !bytes.Equal(got, want) || n != c.cuts+1 {
					t.Fatalf("%d of %d bytes, %d answers, %v", len(got), len(want), n, err)
				}
			case errors.As(c.err, &se):
				if !errors.As(err, &se) || se.Code != 404 {
					t.Fatal(err)
				}
			case !errors.Is(err, c.err):
				t.Fatal(err)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Errorf("the token is in %v", err)
			}
		})
	}
}
