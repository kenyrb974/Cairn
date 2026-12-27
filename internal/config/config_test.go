package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestBackupSources(t *testing.T) {
	p := write(t, `{"sources":[
		{"name":"pve","type":"proxmox","url":"https://pve.example.com:8006","token_env":"T"},
		{"name":"b2","type":"s3","url":"https://s3.eu-central-003.backblazeb2.com","bucket":"sauv","identifier_env":"K","token_env":"T","link":"pve","max_age":"8d"},
		{"name":"drive","type":"gdrive","folder":"1AbC","token_env":"T"},
		{"name":"nas","type":"dir","path":"Z:\\sauvegardes"}
	]}`)
	c, err := Load(p, env(map[string]string{"T": "x", "K": "id"}))
	if err != nil {
		t.Fatal(err)
	}
	b2, drive := c.Sources[1], c.Sources[2]
	if b2.MaxAge != 8*24*time.Hour || b2.Region != "us-east-1" || b2.Identifier != "id" {
		t.Errorf("s3 = %+v", b2)
	}
	if drive.URL != GoogleAPI {
		t.Errorf("gdrive url = %q", drive.URL)
	}
}

func TestBackupSourcesRejected(t *testing.T) {
	cases := map[string]string{
		"s3 without bucket":  `{"sources":[{"name":"a","type":"s3","url":"https://s3.example.com","identifier_env":"T","token_env":"T"}]}`,
		"s3 without key id":  `{"sources":[{"name":"a","type":"s3","url":"https://s3.example.com","bucket":"b","token_env":"T"}]}`,
		"gdrive no folder":   `{"sources":[{"name":"a","type":"gdrive","token_env":"T"}]}`,
		"dir no path":        `{"sources":[{"name":"a","type":"dir"}]}`,
		"bad max_age":        `{"sources":[{"name":"a","type":"dir","path":"x","max_age":"10m"}]}`,
		"unknown link":       `{"sources":[{"name":"a","type":"dir","path":"x","link":"nope"}]}`,
		"max_age on a panel": `{"sources":[{"name":"a","type":"pterodactyl","url":"https://p.example.com","token_env":"T","max_age":"2d"}]}`,
		"bad addressing":     `{"sources":[{"name":"a","type":"s3","url":"https://s3.example.com","bucket":"b","identifier_env":"T","token_env":"T","addressing":"x"}]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(write(t, body), env(map[string]string{"T": "x"})); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestClientToken(t *testing.T) {
	load := func(typ, name string) (*Config, error) {
		body := fmt.Sprintf(`{"sources":[{"name":"a","type":%q,"url":"https://p.example.com","token_env":"T","client_token_env":%q}]}`, typ, name)
		return Load(write(t, body), env(map[string]string{"T": "x", "C": "client"}))
	}
	if c, err := load("pelican", "C"); err != nil || c.Sources[0].ClientToken != "client" {
		t.Errorf("client token: %v", err)
	}
	if _, err := load("pelican", "NOPE"); err == nil {
		t.Error("an empty variable must be refused")
	}
	if _, err := load("clientxcms", "C"); err == nil {
		t.Error("client_token_env must be refused outside a panel")
	}
}

// Without cairn.json, what the file would place next to it is in the
// current folder.
func TestDefaultPlaces(t *testing.T) {
	c, err := Default(func(k string) string { return map[string]string{MongoEnv: "mongodb://127.0.0.1/"}[k] })
	if err != nil || c.KeyFile != "cairn.key" || c.Extensions.Dir != "extensions" {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestDiscordSource(t *testing.T) {
	env := func(string) string { return "token" }
	for _, c := range []struct {
		guild, channels string
		ok              bool
	}{
		{"100000000000000001", "110000000000000001, 110000000000000002", true},
		{"100000000000000001", "", false},
		{"mon-serveur", "110000000000000001", false},
		{"100000000000000001", "110000000000000001,../users", false},
	} {
		s := Source{Name: "d", Type: "discord", TokenEnv: "T", Guild: c.guild, Channels: c.channels}
		if err := s.Resolve(env); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
		if s.URL != DiscordAPI {
			t.Errorf("url = %q", s.URL)
		}
	}
}

func TestOVHSource(t *testing.T) {
	env := func(k string) string { return map[string]string{"A": "app", "S": "secret", "C": "consumer"}[k] }
	for _, c := range []struct {
		app, secret, consumer string
		ok                    bool
	}{{"A", "S", "C", true}, {"", "S", "C", false}, {"A", "S", "", false}, {"A", "S", "EMPTY", false}} {
		s := Source{Name: "d", Type: "ovh", URL: "https://api.example.com/1.0", IdentifierEnv: c.app, TokenEnv: c.secret, ClientTokenEnv: c.consumer}
		if err := s.Resolve(env); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
