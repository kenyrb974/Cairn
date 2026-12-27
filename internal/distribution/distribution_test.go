package distribution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/tasks"
)

const logo = `<svg xmlns="http://www.w3.org/2000/svg"><rect/></svg>`

func write(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	for n, body := range files {
		p := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoad(t *testing.T) {
	dir := write(t, t.TempDir(), map[string]string{"logo.svg": logo, File: `{"distribution_version":1,"id":"demo","name":"Démo Cloud","version":"1.2.0",
		"cairn":">=0.3.0, <0.4.0","brand":{"color":"#E4572E","logo":"logo.svg"},
		"defaults":{"lang":"en","time_zone":"Europe/Brussels","portal":{"theme":"arcade","mode":"dark","links":[{"label":" Boutique ","url":"https://shop.example.com"}]},"catalogues":[" https://example.net/a.json ","https://example.net/a.json"],"tasks":{"inventory":{"schedule":"every 10m"},"overdue":{"schedule":"daily 09:00"}}}}`})
	d, err := Load(dir, "v0.3.4")
	if err != nil {
		t.Fatal(err)
	}
	if b := d.Look(); b.Name != "Démo Cloud" || b.Color != "#e4572e" || b.Logo == nil {
		t.Errorf("look %+v", b)
	}
	if d.Lang("fr") != "en" || d.TimeZone("x") != "Europe/Brussels" {
		t.Error("defaults")
	}
	if got := d.Catalogues(); len(got) != 1 || got[0] != "https://example.net/a.json" {
		t.Errorf("catalogues %q", got)
	}
	if p := d.Portal(); p.Theme != "arcade" || p.Mode != "dark" || len(p.Links) != 1 || p.Links[0].Label != "Boutique" {
		t.Errorf("portal %+v", p)
	}
	c := d.Tasks()
	if c == nil || c.Inventory == nil || c.Overdue.Mode != tasks.ModeSimulation || !c.NoFiles {
		t.Errorf("tasks %+v", c)
	}
	c.Inventory = nil
	if d.Tasks().Inventory == nil {
		t.Error("Tasks gives its own copy away")
	}
	if _, err := Load(dir, "dev"); err != nil {
		t.Errorf("a development build has no version to compare: %v", err)
	}
	if _, err := Load(dir, "v0.4.0"); !errors.Is(err, ErrIncompatible) {
		t.Errorf("0.4.0: %v", err)
	}
	var none *Distribution
	if none.Look().Name != "" || none.Tasks() != nil || none.Lang("fr") != "fr" || none.TimeZone("x") != "x" || none.Portal().Links != nil {
		t.Error("no distribution must change nothing")
	}
}

func TestFonts(t *testing.T) {
	const font = "wOF2 not a real one"
	load := func(fonts string) (*Distribution, error) {
		return Load(write(t, t.TempDir(), map[string]string{"logo.svg": logo, "fonts/a.woff2": font, "fonts/big.woff2": "wOF2" + strings.Repeat("x", brand.MaxFont),
			File: `{"distribution_version":1,"id":"demo","name":"Démo","version":"1.0.0","brand":{"fonts":` + fonts + `}}`}), "dev")
	}
	d, err := load(`{"title":[{"file":"fonts/a.woff2","weight":"300 900"}],"mono":[{"file":"fonts/a.woff2"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	f := d.Look().Fonts
	if len(f.Title) != 1 || f.Title[0].Weight != "300 900" || string(f.Title[0].Data) != font || len(f.Text) != 0 || len(f.Mono) != 1 || f.Mono[0].Weight != "400" {
		t.Errorf("fonts %+v", f)
	}
	// Downloaded from the console, a distribution keeps them.
	files, err := Scaffold(d.Look(), Defaults{}, "dev")
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{}
	for n, b := range files {
		texts[n] = string(b)
	}
	if again, err := Load(write(t, t.TempDir(), texts), "dev"); err != nil || len(again.Look().Fonts.Title) != 1 || again.Look().Fonts.Title[0].Weight != "300 900" {
		t.Errorf("scaffold: %v", err)
	}
	for name, fonts := range map[string]string{
		"not a font":    `{"text":[{"file":"logo.svg"}]}`,
		"too large":     `{"text":[{"file":"fonts/big.woff2"}]}`,
		"missing":       `{"text":[{"file":"fonts/none.woff2"}]}`,
		"leaves folder": `{"text":[{"file":"../a.woff2"}]}`,
		"weight":        `{"text":[{"file":"fonts/a.woff2","weight":"bold}"}]}`,
		"upside down":   `{"text":[{"file":"fonts/a.woff2","weight":"900 300"}]}`,
		"unknown place": `{"serif":[{"file":"fonts/a.woff2"}]}`,
		"too many":      `{"text":[` + strings.Repeat(`{"file":"fonts/a.woff2"},`, brand.MaxFonts) + `{"file":"fonts/a.woff2"}]}`,
	} {
		if _, err := load(fonts); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLoadRefuses(t *testing.T) {
	outside := write(t, t.TempDir(), map[string]string{"logo.svg": logo})
	for name, extra := range map[string]string{
		"unknown field":   `"tokens":{}`,
		"leaves folder":   `"brand":{"logo":"../logo.svg"}`,
		"absolute path":   fmt.Sprintf(`"brand":{"logo":%q}`, filepath.Join(outside, "logo.svg")),
		"link outside":    `"brand":{"logo":"link.svg"}`,
		"missing logo":    `"brand":{"logo":"none.svg"}`,
		"dark alone":      `"brand":{"logo_dark":"logo.svg"}`,
		"color":           `"brand":{"color":"red"}`,
		"lang":            `"defaults":{"lang":"de"}`,
		"zone":            `"defaults":{"time_zone":"Mars/Base"}`,
		"real suspension": `"defaults":{"tasks":{"overdue":{"schedule":"daily 09:00","mode":"apply"}}}`,
		"no sum":          `"extensions":[{"id":"org.demo.x","archive":"logo.svg"}]`,
		"no archive":      `"extensions":[{"id":"org.demo.x","archive":"x.tar.gz","sha256":"` + strings.Repeat("a", 64) + `"}]`,
	} {
		dir := write(t, t.TempDir(), map[string]string{"logo.svg": logo, File: `{"distribution_version":1,"id":"demo","name":"Démo","version":"1.0.0",` + extra + `}`})
		if err := os.Symlink(filepath.Join(outside, "logo.svg"), filepath.Join(dir, "link.svg")); err != nil && name == "link outside" {
			continue // Windows without the right to make links
		}
		if _, err := Load(dir, "dev"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, body := range map[string]string{
		"format": `{"distribution_version":2,"id":"demo","name":"D","version":"1.0.0"}`,
		"no id":  `{"distribution_version":1,"name":"D","version":"1.0.0"}`,
		"twice":  `{"distribution_version":1,"id":"demo","name":"D","version":"1.0.0"}{}`,
	} {
		if _, err := Load(write(t, t.TempDir(), map[string]string{File: body}), "dev"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Load(t.TempDir(), "dev"); err == nil {
		t.Error("empty folder accepted")
	}
}

func TestScaffoldLoads(t *testing.T) {
	look := brand.Brand{Name: "Mon Hébergeur !", Color: "#e4572e", Logo: &brand.Image{Type: brand.SVG, Data: []byte(logo)}}
	raw, err := DefaultTasks(&tasks.Config{TimeZone: "Europe/Paris", ReportsDir: "/srv/reports", Inventory: &tasks.Spec{Schedule: "every 15m"},
		Overdue: &tasks.OverdueSpec{Spec: tasks.Spec{Schedule: "daily 09:00"}, Mode: tasks.ModeApply}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "overdue") || strings.Contains(string(raw), "/srv") {
		t.Errorf("tasks of this installation leak: %s", raw)
	}
	for version, want := range map[string]string{"v0.3.4": "ARG CAIRN_IMAGE=ghcr.io/kenyrb974/cairn:0.3.4\n", "dev": "ARG CAIRN_IMAGE=cairn:dev\n"} {
		files, err := Scaffold(look, Defaults{Lang: "fr", Tasks: raw}, version)
		if err != nil {
			t.Fatal(err)
		}
		text := map[string]string{}
		for n, b := range files {
			text[n] = string(b)
		}
		d, err := Load(write(t, t.TempDir(), text), version)
		if err != nil {
			t.Fatalf("%s: %v\n%s", version, err, files[File])
		}
		if d.ID != "mon-hebergeur" || d.Look().Color != "#e4572e" || d.Look().Logo == nil || d.Tasks().Inventory == nil {
			t.Errorf("%s: %+v", version, d)
		}
		if !strings.Contains(text["Dockerfile"], want) {
			t.Errorf("Dockerfile of %s:\n%s", version, files["Dockerfile"])
		}
	}
	for name, want := range map[string]string{"!!!": "cairn", "ÇA & là": "ca-la", strings.Repeat("ab ", 13): "ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab"} {
		if got := slug(name); got != want {
			t.Errorf("slug(%q) = %q", name, got)
		}
	}
}

// archive packs a small extension and returns its sum.
func archive(t *testing.T, dir, name, version string, perms ...string) string {
	t.Helper()
	m, _ := json.Marshal(map[string]any{"manifest_version": 1, "id": "org.demo.hello", "name": "Hello", "description": "Test", "version": version,
		"author": "Demo", "license": "Apache-2.0", "compatibility": map[string]string{"api_version": "v1"},
		"runtime":     map[string]any{"type": "process", "protocol": "jsonrpc-stdio", "interpreter": "python3", "commands": map[string]string{"any": "main.py"}},
		"permissions": perms})
	src := write(t, t.TempDir(), map[string]string{extension.ManifestFile: string(m), "main.py": "print()\n"})
	_, raw, sum, err := extension.Pack(src)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, map[string]string{name: string(raw)})
	return sum
}

func withExtension(t *testing.T, dir, file, sum string, unsigned bool) *Distribution {
	t.Helper()
	write(t, dir, map[string]string{File: fmt.Sprintf(`{"distribution_version":1,"id":"demo","name":"Démo","version":"1.0.0",
		"extensions":[{"id":"org.demo.hello","archive":%q,"sha256":%q,"allow_unsigned":%t}]}`, file, sum, unsigned)})
	d, err := Load(dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestCheckExtensions(t *testing.T) {
	dir := t.TempDir()
	sum := archive(t, dir, "ext/hello.tar.gz", "1.0.0")
	if list, err := withExtension(t, dir, "ext/hello.tar.gz", sum, true).Check("dev"); err != nil || len(list) != 1 {
		t.Fatalf("%v %v", list, err)
	}
	if _, err := withExtension(t, dir, "ext/hello.tar.gz", sum, false).Check("dev"); !errors.Is(err, extension.ErrUnsigned) {
		t.Errorf("unsigned: %v", err)
	}
	other := sha256.Sum256([]byte("x"))
	if _, err := withExtension(t, dir, "ext/hello.tar.gz", hex.EncodeToString(other[:]), true).Check("dev"); err == nil || !strings.Contains(err.Error(), sum) {
		t.Errorf("a wrong sum must give the right one: %v", err)
	}
	keyFile := filepath.Join(t.TempDir(), "key")
	if _, err := extension.NewKey(keyFile); err != nil {
		t.Fatal(err)
	}
	key, err := extension.ReadKey(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := extension.Sign(key, sum)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, map[string]string{"ext/hello.tar.gz.sig": string(sig)})
	if _, err := withExtension(t, dir, "ext/hello.tar.gz", sum, false).Check("dev"); err != nil {
		t.Errorf("signed: %v", err)
	}
}

func TestInstall(t *testing.T) {
	ctx := context.Background()
	st, dir := memory.New(), t.TempDir()
	admin := &extension.Admin{Store: st, Dir: filepath.Join(t.TempDir(), "extensions"), Version: "dev"}
	var logs []string
	run := func(d *Distribution) store.Extension {
		t.Helper()
		d.Install(ctx, admin, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
		e, err := st.ExtensionByID(ctx, "org.demo.hello")
		if err != nil {
			t.Fatalf("%v, logs %q", err, logs)
		}
		return e
	}
	v1 := withExtension(t, dir, "v1.tar.gz", archive(t, dir, "v1.tar.gz", "1.0.0", "inventory:infra"), true)
	e := run(v1)
	if e.Version != "1.0.0" || e.Enabled || !e.GrantedAt.IsZero() {
		t.Fatalf("a delivered extension must wait for an approval: %+v", e)
	}
	n := len(logs)
	if run(v1); len(logs) != n {
		t.Errorf("second start: %q", logs[n:])
	}
	if err := admin.Enable(ctx, "keny", e.ID, "1.0.0", []string{"inventory:infra"}); err != nil {
		t.Fatal(err)
	}
	v2 := withExtension(t, dir, "v2.tar.gz", archive(t, dir, "v2.tar.gz", "2.0.0", "inventory:infra", "inventory:customers"), true)
	if e = run(v2); e.Version != "1.0.0" || e.Pending != "2.0.0" {
		t.Errorf("new permissions must wait: %+v", e)
	}
	v3 := withExtension(t, dir, "v3.tar.gz", archive(t, dir, "v3.tar.gz", "3.0.0", "inventory:infra"), true)
	if e = run(v3); e.Version != "3.0.0" || !e.Enabled {
		t.Errorf("update: %+v %q", e, logs)
	}
	if err := admin.Rollback(ctx, "keny", e.ID, false); err != nil {
		t.Fatal(err)
	}
	if e = run(v3); e.Version != "1.0.0" {
		t.Errorf("a restart undid a rollback: %s", e.Version)
	}
	n = len(logs)
	if e = run(v1); e.Version != "1.0.0" || len(logs) != n {
		t.Errorf("%+v %q", e, logs[n:])
	}
}
