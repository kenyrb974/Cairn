package mongostore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/selfbackup"
)

var _ selfbackup.Target = (*Store)(nil)

// TestCollectionsAreListed: a collection missing from the list would be
// left out of the backups without a word.
func TestCollectionsAreListed(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	found := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, re := range []string{`Collection\("([a-z_]+)"\)`, `(?m)^\s*"([a-z_]+)":\s+\{`} { // calls, and the tables of indexes
			for _, m := range regexp.MustCompile(re).FindAllStringSubmatch(string(raw), -1) {
				found[m[1]] = true
			}
		}
	}
	for name := range found {
		if name != "meta" && name != "admin" && !slices.Contains(collections, name) && !slices.Contains(notSaved, name) {
			t.Errorf("%q is not in collections", name)
		}
	}
	for _, name := range collections {
		if !found[name] {
			t.Errorf("%q is listed but no longer used", name)
		}
	}
}

func TestDumpKeepsOneInventoryPerDay(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_dump_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.db.Drop(ctx); _ = s.Close(ctx) }()
	// Every collection that exists after opening must be a listed one.
	names, err := s.db.ListCollectionNames(ctx, bson.D{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if n != "meta" && !slices.Contains(collections, n) && !slices.Contains(notSaved, n) {
			t.Errorf("%q exists but is not listed", n)
		}
	}
	newest := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for h := 0; h < 40*24; h += 6 {
		if err := s.SaveInventory(ctx, &core.Inventory{CollectedAt: newest.Add(-time.Duration(h) * time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(full bool) (n int) {
		if err := s.Dump(ctx, "inventories", full, func([]byte) error { n++; return nil }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(true); n != 160 {
		t.Errorf("full: %d", n)
	}
	if n := count(false); n != 32 {
		t.Errorf("one per day: %d", n)
	}
}
