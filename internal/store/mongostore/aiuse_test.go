package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

// Like TestMongoStore: skipped unless CAIRN_TEST_MONGO_URI is set.
func TestAIUsage(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_aiuse_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.Drop(context.WithoutCancel(ctx))
		_ = s.Close(ctx)
	}()
	month := time.Now().UTC().Truncate(24 * time.Hour)
	for i, account := range []string{"keny", "keny", "bob", "old"} {
		u := store.AIUse{ID: fmt.Sprint("u", i), At: month.Add(time.Duration(i) * time.Minute), Account: account, Provider: "mistral", Model: "m", State: store.AIRunning, In: 100, Guessed: true}
		if account == "old" {
			u.At = month.Add(-time.Second)
		}
		if err := s.AddAIUse(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.EndAIUse(ctx, "u0", store.AIDone, 120, 30, false); err != nil {
		t.Fatal(err)
	}
	if err := s.EndAIUse(ctx, "u9", store.AIDone, 1, 1, false); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown request: %v", err)
	}
	got, err := s.AITotals(ctx, month, month.Add(time.Hour))
	if err != nil || len(got) != 2 ||
		got[0] != (store.AITotal{Account: "bob", Provider: "mistral", Model: "m", Requests: 1, In: 100, Guessed: 1}) ||
		got[1] != (store.AITotal{Account: "keny", Provider: "mistral", Model: "m", Requests: 2, In: 220, Out: 30, Guessed: 1}) {
		t.Errorf("totals: %+v %v", got, err)
	}
	if l, err := s.AIUses(ctx, 2); err != nil || len(l) != 2 || l[0].ID != "u2" || l[1].ID != "u1" {
		t.Errorf("last ones: %+v %v", l, err)
	}
}
