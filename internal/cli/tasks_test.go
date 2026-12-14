package cli

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestTasksOverdueEndToEnd(t *testing.T) {
	w := &fakeWorld{serviceStatus: "active", expiresAt: time.Now().AddDate(0, 0, -12).UTC().Format(time.RFC3339)}
	srv := httptest.NewServer(w.handler(t))
	defer srv.Close()
	cfg := worldConfig(t, srv.URL)
	dir := t.TempDir()
	tasksFile := filepath.Join(dir, "tasks.json")
	writeTasks := func(mode string) {
		os.WriteFile(tasksFile, []byte(`{"reports_dir": "`+filepath.ToSlash(filepath.Join(dir, "reports"))+`",
			"overdue": {"schedule": "daily 09:00", "mode": "`+mode+`", "grace_days": 7, "panel_fallback": true}}`), 0o600)
	}
	mem := memory.New()
	env := func(out *bytes.Buffer) Env {
		return Env{
			In: strings.NewReader(""), Out: out, Err: out,
			Getenv:    func(k string) string { return map[string]string{"T": "t", "M": "mongodb://unused"}[k] },
			OpenStore: func(context.Context, *config.Config) (store.Store, error) { return mem, nil },
		}
	}
	run := func(args ...string) string {
		var out bytes.Buffer
		if err := Run(append([]string{"tasks"}, append(args, "-config", cfg, "-tasks", tasksFile, "-settle", "0")...), env(&out)); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		return out.String()
	}

	// Apply in the file, but -simulate wins.
	writeTasks("apply")
	if out := run("run", "-name", "overdue", "-simulate"); !strings.Contains(out, "simulation : 1 à suspendre") || len(w.writes) != 0 {
		t.Fatalf("simulate: writes=%v\n%s", w.writes, out)
	}
	reports, _ := filepath.Glob(filepath.Join(dir, "reports", "overdue-*.txt"))
	if len(reports) != 1 {
		t.Fatalf("reports: %v", reports)
	}
	raw, _ := os.ReadFile(reports[0])
	if !strings.Contains(string(raw), "clientxcms:main:1234") {
		t.Fatalf("report:\n%s", raw)
	}

	out := run("run", "-name", "overdue")
	if !strings.Contains(out, "réel : 1 suspendu(s)") || len(w.writes) != 2 || w.serviceStatus != "suspended" || !w.serverSusp {
		t.Fatalf("apply: writes=%v\n%s", w.writes, out)
	}
	ev, _ := mem.ListAudit(context.Background(), store.AuditFilter{})
	actions := map[string]int{}
	for _, e := range ev {
		actions[e.Action]++
	}
	// 2 task runs; overdue intent+done; billing and panel intent+done.
	if actions["task.overdue"] != 2 || actions["overdue.run"] != 2 || actions["suspend"] != 4 {
		t.Fatalf("audit: %v", actions)
	}

	// Second pass: already suspended, nothing to do.
	w.writes = nil
	if out := run("run", "-name", "overdue"); len(w.writes) != 0 || !strings.Contains(out, "0 suspendu(s)") {
		t.Fatalf("second pass: writes=%v\n%s", w.writes, out)
	}

	if out := run("list"); !strings.Contains(out, "overdue") || !strings.Contains(out, "mode apply") {
		t.Fatalf("list:\n%s", out)
	}
}
