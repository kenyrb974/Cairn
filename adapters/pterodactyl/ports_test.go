package pterodactyl

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestPortsOfABigNode: the servers tell which ports are taken, so that the
// thousands of others are not read; without their allocations, all are.
func TestPortsOfABigNode(t *testing.T) {
	for name, c := range map[string]struct {
		relationships, total string
		calls, used          int
	}{
		"told by the servers":   {`{"allocations":{"data":[{"attributes":{"id":1,"ip":"203.0.113.1","port":1,"assigned":true}},{"attributes":{"id":2,"ip":"203.0.113.1","port":2,"assigned":true}}]}}`, "3", 1, 2},
		"key without the right": {`{}`, "3", 3, 3},
		"no total":              {`{"allocations":{"data":[{"attributes":{"id":1,"ip":"203.0.113.1","port":1}}]}}`, "0", 4, 3},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32 // pages are read together
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/servers"):
					fmt.Fprintf(w, `{"data":[{"attributes":{"id":5,"node":1,"allocation":1,"status":"installing","relationships":%s}}]}`, c.relationships)
				case strings.HasSuffix(r.URL.Path, "/nodes"):
					fmt.Fprint(w, `{"data":[{"attributes":{"id":1,"name":"n"}}]}`)
				default:
					calls.Add(1)
					fmt.Fprintf(w, `{"data":[{"attributes":{"id":%s,"assigned":true,"ip":"192.168.10.2","port":25565}}],"meta":{"pagination":{"total":%s,"total_pages":3}}}`, r.URL.Query().Get("page"), c.total)
				}
			}))
			defer srv.Close()
			p, err := newTestAdapter(t, "pterodactyl", srv.URL).Collect(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			s := p.Servers[0]
			if s.Installation != "installing" {
				t.Errorf("installation = %q", s.Installation)
			}
			if name == "key without the right" && (len(s.Endpoints) != 1 || s.Endpoints[0].String() != "192.168.10.2:25565") {
				t.Errorf("expected only the assigned primary allocation, got %v", s.Endpoints)
			}
			if n := p.Nodes[0]; n.AllocationsTotal != 3 || n.AllocationsUsed != c.used || int(calls.Load()) != c.calls {
				t.Errorf("%d of %d ports, %d calls", n.AllocationsUsed, n.AllocationsTotal, calls.Load())
			}
		})
	}
}
