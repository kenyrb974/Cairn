package whmcs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/kenyrb974/cairn/internal/httpx"
)

// TestRoutineReading also covers an installation that gives fewer objects
// than asked.
func TestRoutineReading(t *testing.T) {
	const most = 100
	first, last, owner := 1, 230, 1
	lists, counts := 0, 0
	var mu sync.Mutex // pages are asked together
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		start, _ := strconv.Atoi(r.PostFormValue("limitstart"))
		num, _ := strconv.Atoi(r.PostFormValue("limitnum"))
		if r.PostFormValue("action") == "GetClientsProducts" {
			fmt.Fprintf(w, `{"result":"success","totalresults":"1","products":{"product":[{"id":"9","clientid":"%d","status":"Active"}]}}`, owner)
			return
		}
		if num == 1 {
			counts++
		} else {
			lists++
		}
		var list []any
		for id := first + start; id <= last && len(list) < min(num, most); id++ {
			list = append(list, map[string]any{"id": id, "email": fmt.Sprintf("c%d@example.net", id)})
		}
		json.NewEncoder(w).Encode(map[string]any{"result": "success", "totalresults": last - first + 1, "clients": map[string]any{"client": list}})
	}))
	defer srv.Close()
	a := New("old", srv.URL, "id", "sec", "")
	read := func(ctx context.Context, wantLists, wantCounts int) {
		t.Helper()
		lists, counts = 0, 0
		p, err := a.Collect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Customers) != 230 || p.Services[0].CustomerEmail != fmt.Sprintf("c%d@example.net", owner) {
			t.Errorf("%d customers, service of %q", len(p.Customers), p.Services[0].CustomerEmail)
		}
		if lists != wantLists || counts != wantCounts {
			t.Errorf("%d lists and %d counts, want %d and %d", lists, counts, wantLists, wantCounts)
		}
	}
	routine := httpx.Routine(t.Context())
	read(routine, 3, 0)
	read(routine, 0, 1)
	read(t.Context(), 3, 0)
	first, last, owner = 2, 231, 231 // one gone, one new
	read(routine, 3, 1)
}
