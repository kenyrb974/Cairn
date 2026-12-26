package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupsFromAFolder(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "dump"), 0o755)
	old := filepath.Join(dir, "dump", "vzdump-qemu-100-2026_12_01-03_00_00.vma.zst")
	os.WriteFile(old, make([]byte, 2048), 0o600)
	os.Chtimes(old, time.Now(), time.Now().Add(-10*24*time.Hour))
	site := filepath.Join(dir, "site.sql.gz")
	os.WriteFile(site, []byte("x"), 0o600)
	os.Chtimes(site, time.Now(), time.Now().Add(-5*24*time.Hour))

	cfg := filepath.Join(t.TempDir(), "cairn.json")
	js, _ := json.Marshal(map[string]any{"sources": []map[string]string{{"name": "nas", "type": "dir", "path": dir, "max_age": "2d"}}})
	os.WriteFile(cfg, js, 0o600)
	getenv := func(string) string { return "" }

	var out bytes.Buffer
	if err := Run([]string{"backups", "-config", cfg}, Env{Out: &out, Err: &out, Getenv: getenv}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"site.sql.gz", "vzdump-qemu-100", "2,0 Ko", "nas"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q:\n%s", want, out.String())
		}
	}
	if strings.Index(out.String(), "site.sql.gz") > strings.Index(out.String(), "vzdump") {
		t.Errorf("newest first expected:\n%s", out.String())
	}

	out.Reset()
	if err := Run([]string{"drift", "-config", cfg}, Env{Out: &out, Err: &out, Getenv: getenv}); err != nil {
		t.Fatalf("drift: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "D13") || !strings.Contains(out.String(), "newest backup is 5d old (max 2d)") {
		t.Errorf("drift output:\n%s", out.String())
	}
}

// A script that reads the JSON list is told when a source is missing.
func TestBackupsJSONTellsFailures(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "cairn.json")
	js, _ := json.Marshal(map[string]any{"sources": []map[string]string{{"name": "nas", "type": "dir", "path": filepath.Join(t.TempDir(), "absent")}}})
	os.WriteFile(cfg, js, 0o600)
	for _, args := range [][]string{{"backups", "-json", "-config", cfg}, {"backups", "-coverage", "-json", "-config", cfg}} {
		var out, errs bytes.Buffer
		if err := Run(args, Env{Out: &out, Err: &errs, Getenv: func(string) string { return "" }}); err != nil {
			t.Fatal(err)
		}
		if !json.Valid(out.Bytes()) || !strings.Contains(errs.String(), "nas") {
			t.Errorf("%v: out %q, err %q", args, out.String(), errs.String())
		}
	}
}
