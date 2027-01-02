package netguard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// The Internet, or the console, is gone for a day: the plan of before stays
// and is applied at each round, still blocking. Nothing removes the table.
func TestOutageKeepsTheSeparation(t *testing.T) {
	g, wrote := guard(t, Settings{Enforce: true})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"links":[{"from":"proxy","to":"lobby","port":25565}]}`))
	}))
	y, err := NewSyncer(srv.URL, "token", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	y.PlanFile, y.StatusFile = g.PlanFile, g.StatusFile
	if err := y.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(g.PlanFile)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()

	for h := range 25 {
		at := now.Add(time.Duration(h) * time.Hour)
		if h > 0 {
			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			err := y.Sync(ctx)
			cancel()
			if err == nil {
				t.Fatal("the console is down, and the exchange succeeded")
			}
		}
		write(t, g.SeenFile, seenOf(at)) // Docker is on the node: it still answers
		if r, err := g.Apply(t.Context(), at); err != nil || r != (Result{3, 3, 0}) {
			t.Fatalf("after %d h: %+v %v", h, r, err)
		}
	}
	if after, _ := os.ReadFile(g.PlanFile); string(after) != string(before) {
		t.Errorf("the plan changed: %s", after)
	}
	if !strings.Contains((*wrote)[0], "counter drop") {
		t.Errorf("does not block:\n%s", (*wrote)[0])
	}
	for _, script := range (*wrote)[1:] {
		if strings.Contains(script, "delete table") {
			t.Fatalf("the table was removed:\n%s", script)
		}
	}
}
