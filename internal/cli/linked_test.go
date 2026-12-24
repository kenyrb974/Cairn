package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// A saved inventory must cover the accounts linked in the console: one
// that cannot be read shows as a source in error, it does not vanish.
func TestSavedInventoryReadsLinkedAccounts(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "cairn.json")
	os.WriteFile(cfg, []byte(`{"sources":[],"store":{"type":"mongo","uri_env":"M","database":"cairn"}}`), 0o600)
	mem := memory.New()
	ctx := context.Background()
	mem.AddCloudflareAccount(ctx, store.CloudflareAccount{Name: "boutique", SealedToken: "v1:AAAA"})
	var out, errOut bytes.Buffer
	err := Run([]string{"inventory", "-save", "-config", cfg}, Env{
		Out: &out, Err: &errOut,
		Getenv:    func(k string) string { return map[string]string{"M": "x"}[k] },
		OpenStore: func(context.Context, *config.Config) (store.Store, error) { return mem, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := mem.LatestInventory(ctx)
	if err != nil || len(inv.Errors) != 1 || inv.Errors[0].Source != "boutique" || !strings.Contains(inv.Errors[0].Err, "cairn.key") {
		t.Fatalf("inventory = %+v, %v", inv, err)
	}
}
