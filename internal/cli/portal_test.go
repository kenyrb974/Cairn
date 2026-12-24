package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func portalConfig(t *testing.T) string {
	cfg := filepath.Join(t.TempDir(), "cairn.json")
	// A source whose token is not there: the portal does not ask for it.
	if err := os.WriteFile(cfg, []byte(`{"sources":[{"name":"eu","type":"pterodactyl","url":"https://p.example","token_env":"PTERO"}],
		"store":{"type":"mongo","uri_env":"M","database":"cairn"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestPortalRefusals(t *testing.T) {
	cfg := portalConfig(t)
	env := map[string]string{"M": "mongodb://x"}
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"network without TLS": {[]string{"-listen", "0.0.0.0:8081"}, "reachable from the network"},
		"half a certificate":  {[]string{"-tls-cert", "x"}, "go together"},
		"both TLS":            {[]string{"-tls-cert", "x", "-tls-key", "y", "-tls-proxy"}, "-tls-proxy"},
		"language":            {[]string{"-lang", "de"}, "fr or en"},
		"no file":             {[]string{"-config", cfg + ".none"}, "read config"},
	} {
		out := &strings.Builder{}
		err := Run(append([]string{"portal", "-config", cfg}, tc.args...), Env{In: strings.NewReader(""), Out: out, Err: out, Getenv: func(k string) string { return env[k] },
			OpenStore: func(context.Context, *config.Config) (store.Store, error) { return memory.New(), nil }})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPortalStoreConfig(t *testing.T) {
	cfg := portalConfig(t)
	load := func(env map[string]string) (string, error) {
		sc, err := config.LoadStore(cfg, func(k string) string { return env[k] })
		if err != nil {
			return "", err
		}
		return sc.URI, nil
	}
	if uri, err := load(map[string]string{"M": "console", config.PortalURIEnv: "narrow"}); err != nil || uri != "narrow" {
		t.Errorf("own account: %q, %v", uri, err)
	}
	if uri, err := load(map[string]string{"M": "console"}); err != nil || uri != "console" {
		t.Errorf("fallback: %q, %v", uri, err)
	}
	if _, err := load(nil); err == nil {
		t.Error("no address accepted")
	}
}

// Without cairn.json, an address is enough, as for the console.
func TestPortalWithoutConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, tc := range map[string]struct {
		env  map[string]string
		want string // address given to the store
	}{
		"portal account":  {map[string]string{config.PortalURIEnv: "narrow", config.MongoEnv: "console"}, "narrow"},
		"console account": {map[string]string{config.MongoEnv: "console"}, "console"},
		"nothing":         {nil, ""},
	} {
		got, out := "", &strings.Builder{}
		stop := errors.New("stop here")
		err := Run([]string{"portal"}, Env{In: strings.NewReader(""), Out: out, Err: out, Getenv: func(k string) string { return tc.env[k] },
			OpenStore: func(_ context.Context, c *config.Config) (store.Store, error) {
				got = c.Store.URI + "/" + c.Store.Database
				return nil, stop
			}})
		if tc.want == "" {
			if err == nil || !strings.Contains(err.Error(), "read config") {
				t.Errorf("%s: %v", name, err)
			}
		} else if !errors.Is(err, stop) || got != tc.want+"/cairn" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}
