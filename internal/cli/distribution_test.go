package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/distribution"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestDistributionCommands(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mine")
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := Run(args, Env{Out: &out, Err: &out, Getenv: func(string) string { return "" }})
		return out.String(), err
	}
	if _, err := run("distribution", "init", dir); err == nil {
		t.Error("init without a name")
	}
	if out, err := run("distribution", "init", dir, "-name", "Démo Cloud", "-color", "#e4572e"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if out, err := run("distribution", "check", dir); err != nil || !strings.Contains(out, "Démo Cloud 1.0.0 : distribution valide") {
		t.Errorf("%v %s", err, out)
	}
	if _, err := run("distribution", "init", dir, "-name", "Autre"); err == nil {
		t.Error("init over an existing folder")
	}
	os.WriteFile(filepath.Join(dir, distribution.File), []byte("{"), 0o644)
	if _, err := run("distribution", "check", dir); err == nil {
		t.Error("a broken file passes")
	}
}

// A broken distribution stops Cairn at once, with its path; a valid one
// gives its tasks, below those of tasks.json.
func TestDistributionInSession(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) { os.WriteFile(filepath.Join(dir, distribution.File), []byte(body), 0o644) }
	cfg := filepath.Join(dir, "cairn.json")
	os.WriteFile(cfg, []byte(`{"sources":[],"store":{"type":"mongo","uri_env":"M","database":"cairn"}}`), 0o600)
	env := Env{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, OpenStore: func(context.Context, *config.Config) (store.Store, error) { return memory.New(), nil },
		Getenv: func(n string) string {
			if n == distribution.Env {
				return dir
			}
			return "x"
		}}
	f := collectFlags{config: cfg}
	write(`{"distribution_version":1}`)
	if _, err := f.open(env); err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("broken: %v", err)
	}
	write(`{"distribution_version":1,"id":"demo","name":"Démo","version":"1.0.0","defaults":{"tasks":{"weekly_report":{"schedule":"weekly mon 08:00"}}}}`)
	s, err := f.open(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.attach(context.Background(), memory.New(), env, settingsFiles{}); err != nil {
		t.Fatal(err)
	}
	if s.settings.State().Tasks.WeeklyReport == nil || s.brand.Name() != "Démo" {
		t.Errorf("tasks %+v, name %s", s.settings.State().Tasks, s.brand.Name())
	}
	err = Run([]string{"tasks", "serve", "-config", cfg}, env)
	if err != errDistributionTasks {
		t.Errorf("tasks serve would run the tasks of cairn web a second time: %v", err)
	}
}
