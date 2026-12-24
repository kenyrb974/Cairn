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

func TestCheckListen(t *testing.T) {
	for _, tc := range []struct {
		addr     string
		tls      bool
		accounts bool
		wantErr  string
	}{
		{"127.0.0.1:8080", false, false, ""},
		{"localhost:8080", false, false, ""},
		{"[::1]:8080", false, false, ""},
		{":8080", false, true, "-tls-cert"},
		{"0.0.0.0:8080", true, false, "cairn user add"},
		{"0.0.0.0:8080", false, false, "-tls-cert/-tls-key and an account"},
		{"192.0.2.10:8443", true, true, ""},
		{"nonsense", false, false, "-listen"},
	} {
		err := checkListen(tc.addr, tc.tls, tc.accounts)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.addr, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: error %v, want %q", tc.addr, err, tc.wantErr)
		}
	}
}

func TestUserLifecycle(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "cairn.json")
	os.WriteFile(cfg, []byte(`{"sources":[],"store":{"type":"mongo","uri_env":"M","database":"cairn"}}`), 0o600)
	mem := memory.New()
	run := func(stdin string, args ...string) (string, string, error) {
		var out, errOut bytes.Buffer
		err := Run(args, Env{
			In: strings.NewReader(stdin), Out: &out, Err: &errOut,
			Getenv:    func(k string) string { return map[string]string{"M": "x", "USER": "keny"}[k] },
			OpenStore: func(context.Context, *config.Config) (store.Store, error) { return mem, nil },
		})
		return out.String(), errOut.String(), err
	}
	ctx := context.Background()

	if _, _, err := run("", "user", "add", "-config", cfg, "-name", "keny", "-roles", "root"); err == nil {
		t.Fatal("unknown role accepted")
	}
	pw, msg, err := run("", "user", "add", "-config", cfg, "-name", "keny", "-roles", "admin")
	if err != nil {
		t.Fatal(err, msg)
	}
	pw = strings.TrimSpace(pw)
	u, err := mem.UserByName(ctx, "keny")
	if err != nil || !store.CheckPassword(u.PasswordHash, pw) || !u.Can(store.RoleNetwork) {
		t.Fatalf("stored account %+v, %v", u, err)
	}
	if strings.Contains(u.PasswordHash, pw) {
		t.Fatal("password stored in clear")
	}
	if _, _, err := run("", "user", "add", "-config", cfg, "-name", "keny", "-roles", "billing"); err == nil {
		t.Fatal("duplicate account accepted")
	}

	// Scripts give the password on stdin; nothing is printed.
	out, _, err := run("un mot de passe assez long\n", "user", "add", "-config", cfg, "-name", "compta", "-roles", "billing", "-password-stdin")
	if err != nil || out != "" {
		t.Fatalf("stdin add: %q %v", out, err)
	}
	c, _ := mem.UserByName(ctx, "compta")
	if !store.CheckPassword(c.PasswordHash, "un mot de passe assez long") || c.Can(store.RoleInfra) {
		t.Fatalf("compta: %+v", c)
	}
	if _, _, err := run("court\n", "user", "passwd", "-config", cfg, "-name", "compta", "-password-stdin"); err == nil {
		t.Fatal("short password accepted")
	}
	pw2, _, err := run("", "user", "passwd", "-config", cfg, "-name", "compta")
	if err != nil {
		t.Fatal(err)
	}
	c, _ = mem.UserByName(ctx, "compta")
	if !store.CheckPassword(c.PasswordHash, strings.TrimSpace(pw2)) {
		t.Fatal("passwd did not change the hash")
	}

	list, _, err := run("", "user", "list", "-config", cfg)
	if err != nil || !strings.Contains(list, "keny") || !strings.Contains(list, "compta") || strings.Contains(list, "pbkdf2") {
		t.Fatalf("list:\n%s", list)
	}
	if _, _, err := run("", "user", "roles", "-config", cfg, "-name", "compta", "-roles", "accountant"); err != nil {
		t.Fatal(err)
	}
	if c, _ := mem.UserByName(ctx, "compta"); !c.Can(store.PermFinance) || c.Can(store.Write(store.PermCustomers)) {
		t.Fatalf("roles not changed: %v", c.Roles)
	}
	if _, _, err := run("", "user", "roles", "-config", cfg, "-name", "keny", "-roles", "ceo"); err == nil {
		t.Fatal("the only administrator lost the role")
	}
	if _, _, err := run("", "user", "disable", "-config", cfg, "-name", "compta"); err != nil {
		t.Fatal(err)
	}
	if c, _ := mem.UserByName(ctx, "compta"); c.DisabledAt == nil || c.Can(store.RoleBilling) {
		t.Fatal("not disabled")
	}
	ev, _ := mem.ListAudit(ctx, store.AuditFilter{})
	actions := map[string]int{}
	for _, e := range ev {
		if e.Actor != "keny" {
			t.Errorf("audit actor %q", e.Actor)
		}
		actions[e.Action+" "+string(e.Step)]++
	}
	for _, want := range []string{"user.create done", "user.password done", "user.disable done", "user.roles done", "user.create intent"} {
		if actions[want] == 0 {
			t.Errorf("no %q in the audit log: %v", want, actions)
		}
	}
}
