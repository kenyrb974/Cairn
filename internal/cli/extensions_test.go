package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// TestExtensionCommands goes through the whole life of an extension from the
// command line. `cairn web` is not there: starting is tested in
// internal/extension.
func TestExtensionCommands(t *testing.T) {
	old := followFor
	followFor = 0
	defer func() { followFor = old }()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "cairn.json")
	if err := os.WriteFile(cfg, []byte(`{"sources":[],"store":{"type":"mongo","uri_env":"M","database":"cairn"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mem := memory.New()
	run := func(in string, args ...string) (string, error) {
		var out bytes.Buffer
		if !strings.Contains("validate pack sign keygen", args[0]) {
			args = append(args, "-config", cfg, "-actor", "keny")
		}
		err := Run(append([]string{"extensions"}, args...), Env{In: strings.NewReader(in), Out: &out, Err: &out,
			Getenv: func(k string) string {
				return map[string]string{"M": "mongodb://unused", "CAIRN_SECRET_KEY": strings.Repeat("k", 40)}[k]
			},
			OpenStore: func(context.Context, *config.Config) (store.Store, error) { return mem, nil }})
		return out.String(), err
	}
	ok := func(want, in string, args ...string) string {
		t.Helper()
		out, err := run(in, args...)
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("%v: %v, expected %q in\n%s", args, err, want, out)
		}
		return out
	}
	no := func(want, in string, args ...string) {
		t.Helper()
		if out, err := run(in, args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, expected %q\n%s", args, err, want, out)
		}
	}
	const id = "com.example.demo"
	key := filepath.Join(dir, "key")
	source := func(version, perms string) string {
		src := filepath.Join(dir, "src")
		os.MkdirAll(src, 0o755)
		os.WriteFile(filepath.Join(src, "prog"), []byte("x"+version), 0o755)
		os.WriteFile(filepath.Join(src, extension.ManifestFile), []byte(`{"manifest_version":1,"id":"`+id+`","name":"Demo","description":"d","version":"`+version+`","author":"A",
			"license":"MIT","compatibility":{"api_version":"v1"},"runtime":{"type":"process","protocol":"jsonrpc-stdio","commands":{"`+runtime.GOOS+"/"+runtime.GOARCH+`":"prog"}},
			"permissions":[`+perms+`],"config":[{"key":"name","label":"Name","type":"string"},{"key":"token","label":"Token","type":"secret"}]}`), 0o644)
		return src
	}
	pack := func(version, perms string) string {
		out := filepath.Join(dir, version+".tar.gz")
		ok("Signature", "", "pack", source(version, perms), "-key", key, "-o", out)
		return out
	}

	ok("Empreinte à publier", "", "keygen", key)
	ok("Valide : Demo 1.0.0", "", "validate", source("1.0.0", `"inventory:infra"`))
	no("inventory:everything", "", "validate", source("1.0.0", `"inventory:everything"`))
	v1 := pack("1.0.0", `"inventory:infra"`)
	ok("Valide", "", "validate", v1)

	// Built without a key, then signed elsewhere: the archive does not change.
	bare, other := filepath.Join(dir, "bare.tar.gz"), filepath.Join(dir, "bare2.tar.gz")
	ok("bare.tar.gz", "", "pack", source("1.0.0", ``), "-o", bare)
	ok("bare2.tar.gz", "", "pack", source("1.0.1", ``), "-o", other)
	before, _ := os.ReadFile(bare)
	no("-key is missing", "", "sign", bare)
	os.WriteFile(filepath.Join(dir, "junk.tar.gz"), []byte("junk"), 0o644)
	no("junk.tar.gz", "", "sign", bare, filepath.Join(dir, "junk.tar.gz"), "-key", key)
	if _, err := os.Stat(bare + ".sig"); err == nil {
		t.Error("signed although another archive was refused")
	}
	ok(id+" 1.0.1", "", "sign", filepath.Join(dir, "bare*.tar.gz"), "-key", key)
	for _, a := range []string{bare, other} {
		raw, _ := os.ReadFile(a)
		sig, err := os.ReadFile(a + ".sig")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := extension.VerifySignature(sig, fmt.Sprintf("%x", sha256.Sum256(raw))); err != nil {
			t.Error(err)
		}
	}
	// For a system that is not this one.
	src, elsewhere := source("1.0.2", ``), "windows/arm64"
	if runtime.GOOS == "windows" {
		elsewhere = "linux/amd64"
	}
	manifest, _ := os.ReadFile(filepath.Join(src, extension.ManifestFile))
	manifest = bytes.Replace(manifest, []byte(runtime.GOOS+"/"+runtime.GOARCH), []byte(elsewhere), 1)
	os.WriteFile(filepath.Join(src, extension.ManifestFile), manifest, 0o644)
	foreign := filepath.Join(dir, "foreign.tar.gz")
	ok("foreign.tar.gz", "", "pack", src, "-o", foreign)
	ok("Empreinte de la clé", "", "sign", foreign, "-key", key)
	if after, _ := os.ReadFile(bare); !bytes.Equal(before, after) {
		t.Error("sign changed the archive")
	}

	ok("Aucune extension", "", "list")
	no("argument is missing", "", "info")
	no("non installée", "", "info", id)

	no("somme de contrôle", "", "install", v1, "-sha256", strings.Repeat("0", 64))
	ok("Elle ne tourne pas encore", "", "install", v1)
	ok("inventory:infra", "", "permissions", id)
	ok("Installée", "", "info", id)
	no("rien n'a été fait", "yes\n", "enable", id)
	ok("Elle démarrera dès que cairn web tournera", id+"\n", "enable", id)
	ok("Attend cairn web", "", "list")

	ok("Réglages enregistrés", "", "config", id, "name=value")
	no("est un secret", "", "config", id, "token=hunter22")
	ok("Réglages enregistrés", "hunter22\n", "config", id, "-secret", "token")
	if out := ok("(enregistré)", "", "config", id); strings.Contains(out, "hunter22") || !strings.Contains(out, "value") {
		t.Errorf("settings:\n%s", out)
	}
	if out := ok(id, "", "info", id, "-json"); strings.Contains(out, "hunter22") || !json.Valid([]byte(out)) {
		t.Errorf("JSON:\n%s", out)
	}

	ok("1.1.0 installée", "", "update", id, pack("1.1.0", `"inventory:infra"`))
	ok("reste en service jusqu'à ton accord", "", "update", id, pack("1.2.0", `"inventory:infra","inventory:customers"`))
	ok("[NOUVELLE]", "nope\n", "permissions", id)
	ok("1.2.0 attend ton accord", "", "list")
	ok("[NOUVELLE]", id+"\n", "enable", id)
	ok("Retour à la version 1.1.0", "", "rollback", id)
	ok("Redémarrage", "", "restart", id)
	ok("stable", "", "channel", id)
	no("canal inconnu", "", "channel", id, "nightly")
	ok("Canal beta", "", "channel", id, "beta")
	ok("beta", "", "channel", id)
	ok("Canal stable", "", "channel", id, "stable")
	ok("Journal vide", "", "logs", id)
	now := time.Now()
	if err := errors.Join(mem.QueueEvents(t.Context(), []store.ExtensionEvent{{Key: store.EventKey(id, "e1"), Extension: id, ID: "e1", Type: "server.created", State: store.EventWaiting}}),
		mem.EndEvent(t.Context(), store.EventKey(id, "e1"), store.EventFailed, "no room", now)); err != nil {
		t.Fatal(err)
	}
	ok("no room", "", "events", id)
	no("aucun événement", "", "events", id, "-retry", "-event", "e2")
	ok("à renvoyer : 1", "", "events", id, "-retry")
	ok("En attente : 1. Mis de côté : 0", "", "events", id)
	no("aucun événement", "", "events", id, "-drop")
	no("aucun dépôt GitHub", "", "update", id)
	ok("aucun dépôt GitHub", "", "updates")
	ok("Accès révoqué", "", "revoke", id)
	ok("Désactivée", "", "disable", id)
	no("rien n'a été fait", "\n", "uninstall", id)
	ok("Désinstallée", id+"\n", "uninstall", id)
	ok("Aucune extension", "", "list")

	ev, err := mem.ListAudit(t.Context(), store.AuditFilter{Target: "extension:" + id, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range ev {
		if e.Actor != "keny" || time.Since(e.Time) > time.Hour {
			t.Errorf("audit: %+v", e)
		}
		if b, _ := json.Marshal(e); bytes.Contains(b, []byte("hunter22")) {
			t.Error("the secret is in the audit log")
		}
		seen[e.Action] = true
	}
	for _, a := range []string{"install", "enable", "configure", "update", "rollback", "restart", "revoke", "disable", "uninstall"} {
		if !seen["extension."+a] {
			t.Errorf("audit log without extension.%s", a)
		}
	}
}
