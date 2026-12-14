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

func TestTokenLifecycle(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "cairn.json")
	os.WriteFile(cfg, []byte(`{"sources":[],"store":{"type":"mongo","uri_env":"M","database":"cairn"}}`), 0o600)
	mem := memory.New()
	run := func(args ...string) (string, string, error) {
		var out, errOut bytes.Buffer
		err := Run(args, Env{
			In: strings.NewReader(""), Out: &out, Err: &errOut,
			Getenv:    func(k string) string { return map[string]string{"M": "x", "USER": "keny"}[k] },
			OpenStore: func(context.Context, *config.Config) (store.Store, error) { return mem, nil },
		})
		return out.String(), errOut.String(), err
	}

	if _, _, err := run("token", "create", "-config", cfg, "-name", "x", "-scopes", "root"); err == nil {
		t.Fatal("unknown scope accepted")
	}
	secret, msg, err := run("token", "create", "-config", cfg, "-name", "grafana", "-scopes", "billing,infra", "-days", "30")
	if err != nil {
		t.Fatal(err, msg)
	}
	secret = strings.TrimSpace(secret)
	id, plain, ok := store.ParseToken(secret)
	if !ok {
		t.Fatalf("token %q has the wrong format", secret)
	}
	tok, err := mem.TokenByID(context.Background(), id)
	if err != nil || !tok.Matches(plain) || tok.Has("audit") || !tok.Has("billing") || tok.ExpiresAt == nil {
		t.Fatalf("stored token: %+v %v", tok, err)
	}
	if strings.Contains(tok.Hash, plain) {
		t.Fatal("secret stored in clear")
	}

	list, _, err := run("token", "list", "-config", cfg)
	if err != nil || !strings.Contains(list, id) || !strings.Contains(list, "grafana") || strings.Contains(list, plain) {
		t.Fatalf("list:\n%s", list)
	}
	if _, _, err := run("token", "revoke", "-config", cfg, "-id", "deadbeef"); err == nil {
		t.Fatal("revoking an unknown token should fail")
	}
	if _, _, err := run("token", "revoke", "-config", cfg, "-id", id); err != nil {
		t.Fatal(err)
	}
	tok, _ = mem.TokenByID(context.Background(), id)
	if tok.RevokedAt == nil {
		t.Fatal("not revoked")
	}
	events, _ := mem.ListAudit(context.Background(), store.AuditFilter{Target: "token:" + id})
	if len(events) != 4 {
		t.Fatalf("want 4 audit events (intent+done for create and revoke), got %d", len(events))
	}
	for _, e := range events {
		if strings.Contains(e.Detail, plain) {
			t.Fatal("secret in the audit log")
		}
	}
}
