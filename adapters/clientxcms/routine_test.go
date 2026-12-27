package clientxcms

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

// TestRoutineReading: customers are read again only when they moved, and
// what services say of their customer is always the latest.
func TestRoutineReading(t *testing.T) {
	type person map[string]any
	people := []person{}
	for id := 1; id <= 250; id++ {
		people = append(people, person{"id": id, "email": fmt.Sprintf("c%d@example.net", id), "firstname": "C", "lastname": strconv.Itoa(id)})
	}
	owner := 1 // of the only service
	calls := map[string]int{}
	var mu sync.Mutex // pages are asked together
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		list := []person{}
		for _, p := range people {
			if p["id"] == owner {
				list = append(list, person{"id": 7, "customer_id": owner, "status": "active", "customer": p})
			}
		}
		if r.URL.Path == "/api/application/customers" {
			list = people
			if per > 1 {
				calls["pages"]++
			} else {
				calls["count"]++
			}
		}
		from, to := min((page-1)*per, len(list)), min(page*per, len(list))
		json.NewEncoder(w).Encode(map[string]any{"data": list[from:to], "meta": map[string]any{"current_page": page, "last_page": (len(list) + per - 1) / per, "total": len(list)}})
	}))
	defer srv.Close()
	a := New("main", srv.URL, "t")
	read := func(ctx context.Context, pages, count int) map[string]string {
		t.Helper()
		clear(calls)
		p, err := a.Collect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if calls["pages"] != pages || calls["count"] != count {
			t.Errorf("%d pages and %d counts, want %d and %d", calls["pages"], calls["count"], pages, count)
		}
		out := map[string]string{"service": p.Services[0].CustomerEmail}
		for _, c := range p.Customers {
			out[c.Ref.ID] = c.Email
		}
		if len(p.Customers) != len(people) {
			t.Errorf("%d customers of %d", len(p.Customers), len(people))
		}
		return out
	}
	routine := httpx.Routine(t.Context())
	read(routine, 3, 0)
	read(routine, 0, 1)
	read(t.Context(), 3, 0) // a person asked

	people[0]["email"] = "new@example.net"
	if got := read(routine, 0, 1); got["1"] != "new@example.net" || got["service"] != "new@example.net" {
		t.Errorf("old address of a customer with a service: %v", got["1"])
	}
	// One leaves, one comes: the same number, but a service gives it away.
	people = append(people[1:], person{"id": 999, "email": "last@example.net"})
	owner = 999
	if got := read(routine, 3, 1); got["999"] != "last@example.net" || got["1"] != "" {
		t.Errorf("the new customer is missing: %v", got["999"])
	}
}
