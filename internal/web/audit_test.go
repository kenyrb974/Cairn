package web

import (
	"context"
	"fmt"
	"html"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

// A long history is read to its first line, page after page.
func TestAuditIsReadToTheEnd(t *testing.T) {
	_, st, _, h := liveServer(t)
	ceo := loginAs(t, st, h, "boss", store.RoleCEO)
	first := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	const n = 2300
	for i := range n {
		step := store.StepDone
		if i == 7 {
			step = store.StepFailed
		}
		// Several events share an instant.
		if err := st.AppendAudit(context.Background(), store.AuditEvent{Time: first.Add(time.Duration(i/3) * time.Minute), Actor: "a", Action: "test", Target: fmt.Sprintf("t:%d:", i), Step: step}); err != nil {
			t.Fatal(err)
		}
	}
	target := regexp.MustCompile(`t:\d+:`)
	next := regexp.MustCompile(`href="([^"]*page=\d+[^"]*)"[^>]*rel="next"|rel="next"[^>]*href="([^"]*)"`)
	older := regexp.MustCompile(`href="([^"]+)">Voir les actions plus anciennes`)
	seen := map[string]bool{}
	path, steps := "/systeme/journal", 0
	for path != "" {
		if steps++; steps > 40 {
			t.Fatal("the pages never end")
		}
		_, body := ceo.get(path)
		for _, x := range target.FindAllString(body, -1) {
			seen[x] = true
		}
		here := path
		path = ""
		if m := next.FindStringSubmatch(body); m != nil {
			path = html.UnescapeString(m[1] + m[2])
		} else if m := older.FindStringSubmatch(body); m != nil {
			path = html.UnescapeString(m[1])
		}
		if path == here {
			t.Fatal("the page leads to itself:", path)
		}
	}
	if len(seen) != n {
		t.Errorf("%d events seen of %d, in %d pages", len(seen), n, steps)
	}

	// The step is looked for in the whole history, not in its last lines.
	if _, body := ceo.get("/systeme/journal?step=failed"); !strings.Contains(body, "t:7:") {
		t.Error("an old failure is not found")
	}
	// A day is read to its end, in the time zone of the console.
	if _, body := ceo.get("/systeme/journal?until=2026-03-01"); !strings.Contains(body, `value="2026-03-01"`) || !strings.Contains(body, "t:1979:") || strings.Contains(body, "t:1980:") {
		t.Error("wrong end of day")
	}
	if res, _ := ceo.get("/systeme/journal?until=demain"); res.StatusCode != 200 {
		t.Error("a wrong date breaks the page")
	}
}
