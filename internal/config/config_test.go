package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cairn.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadResolvesTokenFromEnv(t *testing.T) {
	p := write(t, `{"sources":[{"name":"eu","type":"pterodactyl","url":"https://panel.example.com","token_env":"T"}]}`)
	c, err := Load(p, env(map[string]string{"T": "secret"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Sources[0].Token != "secret" {
		t.Fatalf("token not resolved")
	}
}

func TestLoadRejects(t *testing.T) {
	cases := map[string]string{
		"plain http":    `{"sources":[{"name":"a","type":"pterodactyl","url":"http://panel.example.com","token_env":"T"}]}`,
		"missing env":   `{"sources":[{"name":"a","type":"pterodactyl","url":"https://p.example.com","token_env":"NOPE"}]}`,
		"inline secret": `{"sources":[{"name":"a","type":"pterodactyl","url":"https://p.example.com","token":"x","token_env":"T"}]}`,
		"duplicate":     `{"sources":[{"name":"a","type":"pterodactyl","url":"https://p.example.com","token_env":"T"},{"name":"a","type":"pterodactyl","url":"https://p.example.com","token_env":"T"}]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(write(t, body), env(map[string]string{"T": "x"})); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestLocalhostHTTPAllowed(t *testing.T) {
	p := write(t, `{"sources":[{"name":"a","type":"pterodactyl","url":"http://localhost:8080","token_env":"T"}]}`)
	if _, err := Load(p, env(map[string]string{"T": "x"})); err != nil && !strings.Contains(err.Error(), "token") {
		t.Fatal(err)
	}
}

func TestStoreURIFromEnv(t *testing.T) {
	p := write(t, `{"sources":[],"store":{"type":"mongo","uri_env":"M","database":"cairn","inventory_ttl":"720h"}}`)
	c, err := Load(p, env(map[string]string{"M": "mongodb://localhost:27017"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Store.URI != "mongodb://localhost:27017" || c.Store.TTL.Hours() != 720 {
		t.Fatalf("store = %+v", c.Store)
	}
	if _, err := Load(p, env(nil)); err == nil {
		t.Fatal("expected error for empty uri env")
	}
}
