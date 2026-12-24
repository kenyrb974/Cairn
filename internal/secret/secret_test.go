package secret

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSealOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cairn.key")
	b := &Box{Path: path}
	if _, err := b.Open("v1:AAAA", "cf"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("open without key: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("opening must not create a key")
	}
	sealed, err := b.Seal("s3cret-token", "cf")
	if err != nil || strings.Contains(sealed, "s3cret") {
		t.Fatalf("seal = %q, %v", sealed, err)
	}
	if got, err := (&Box{Path: path}).Open(sealed, "cf"); err != nil || got != "s3cret-token" {
		t.Fatalf("open after restart = %q, %v", got, err)
	}
	if _, err := b.Open(sealed, "other"); !errors.Is(err, ErrOpen) {
		t.Errorf("another owner: %v", err)
	}
	if _, err := (&Box{Env: strings.Repeat("k", 32)}).Open(sealed, "cf"); !errors.Is(err, ErrOpen) {
		t.Errorf("another key: %v", err)
	}
	if again, _ := b.Seal("s3cret-token", "cf"); again == sealed {
		t.Error("two seals must differ")
	}
}

func TestEnvKey(t *testing.T) {
	if _, err := (&Box{Env: "short"}).Seal("x", ""); err == nil {
		t.Error("short key accepted")
	}
	b := &Box{Env: strings.Repeat("k", 32), Path: "/nonexistent/cairn.key"}
	s, err := b.Seal("x", "")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.Open(s, ""); err != nil || got != "x" {
		t.Fatalf("%q, %v", got, err)
	}
}

func TestKeyFileNotWritable(t *testing.T) {
	_, err := (&Box{Path: filepath.Join(t.TempDir(), "missing", "cairn.key")}).Seal("x", "")
	if err == nil || !strings.Contains(err.Error(), KeyEnv) {
		t.Fatalf("the error must name %s: %v", KeyEnv, err)
	}
}
