package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/store/mongostore"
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

type reachStore struct {
	*memory.Store
	r   mongostore.Reach
	err error
}

func (s reachStore) PortalReach(context.Context) (mongostore.Reach, error) { return s.r, s.err }

func TestPortalSafety(t *testing.T) {
	good := map[string]string{config.PortalURIEnv: "narrow"}
	with := func(k, v string) map[string]string { return map[string]string{config.PortalURIEnv: "narrow", k: v} }
	for name, tc := range map[string]struct {
		env   map[string]string
		reach mongostore.Reach
		err   error
		key   bool // cairn.key next to cairn.json
		want  string
	}{
		"as documented":      {env: good},
		"older account":      {env: good, reach: mongostore.Reach{Inventories: true}},
		"key of the console": {env: with(secret.KeyEnv, "s3cret-value"), want: secret.KeyEnv},
		"readable key file":  {env: good, key: true, want: "cairn.key"},
		"console account":    {env: with(config.MongoEnv, "s3cret-value"), want: config.MongoEnv},
		"no password":        {env: good, reach: mongostore.Reach{Open: true}, want: "does not enforce"},
		"too many rights":    {env: good, reach: mongostore.Reach{Extra: []string{"find on ledger"}}, want: "find on ledger"},
		"rights unknown":     {env: good, err: errors.New("no such command"), want: "no such command"},
	} {
		cfg := portalConfig(t)
		if tc.key {
			if err := os.WriteFile(filepath.Join(filepath.Dir(cfg), "cairn.key"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		run := func(strict bool) (error, string) {
			var log strings.Builder
			err := portalSafety(Env{Getenv: func(k string) string { return tc.env[k] }}, cfg, reachStore{memory.New(), tc.reach, tc.err}, strict,
				func(f string, a ...any) { fmt.Fprintf(&log, f+"\n", a...) })
			return err, log.String()
		}
		err, _ := run(true)
		if (err != nil) != (tc.want != "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "s3cret-value") {
			t.Errorf("%s: the message gives a secret away", name)
		}
		if err, log := run(false); err != nil || !strings.Contains(log, tc.want) {
			t.Errorf("%s, on this machine: %v, %q", name, err, log)
		}
	}
}

// The network is never served like that, this machine is.
func TestPortalRefusesTheNetwork(t *testing.T) {
	cfg := portalConfig(t)
	for name, tc := range map[string]struct {
		args   []string
		refuse bool
	}{
		"behind a proxy": {[]string{"-tls-proxy"}, true},
		"on the network": {[]string{"-listen", "0.0.0.0:0", "-tls-proxy"}, true},
		"repair":         {[]string{"-tls-proxy", "-allow-unsafe"}, false},
		"trial":          {nil, false},
	} {
		out := &strings.Builder{}
		// No such port: what passes the check stops there.
		err := Run(append([]string{"portal", "-config", cfg, "-tz", "Europe/Paris", "-listen", "127.0.0.1:99999"}, tc.args...), Env{In: strings.NewReader(""), Out: out, Err: out,
			Getenv: func(k string) string { return map[string]string{config.PortalURIEnv: "narrow"}[k] },
			OpenStore: func(context.Context, *config.Config) (store.Store, error) {
				return reachStore{memory.New(), mongostore.Reach{Open: true}, nil}, nil
			}})
		if refused := err != nil && strings.Contains(err.Error(), "does not start on the network"); refused != tc.refuse || err == nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
