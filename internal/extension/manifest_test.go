package extension

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestManifestValid(t *testing.T) {
	m := probeManifest(func(m *Manifest) {
		m.Schema = "https://example.org/schema.json"
		m.Homepage, m.Repository = "https://example.org/x", "cairn/probe"
		m.Permissions = append(m.Permissions, PermEvents, PermTasks, PermWidget, "network:api.example.org")
		m.Events = []string{"server.created"}
		m.Dependencies = []Dependency{{ID: "org.cairn.other", Version: "^1.2.0"}, {ID: "org.cairn.maybe", Version: "^1.0.0", Optional: true}}
		m.Conflicts = []Conflict{{ID: "org.cairn.twin", Reason: "same page"}, {ID: "org.cairn.maybe", Version: "=1.3.0"}}
		m.Config = []ConfigField{{Key: "url", Label: "Address", Type: "url"}, {Key: "n", Label: "N", Type: "number", Default: "3"}}
		m.Tasks = []TaskDecl{{"tick", "5m"}}
		m.UI.Widget = "Probe"
	})
	if _, err := ParseManifest(manifestJSON(t, m)); err != nil {
		t.Fatal(err)
	}
}

func TestManifestRefused(t *testing.T) {
	for name, edit := range map[string]func(*Manifest){
		"id with a path":            id("../../etc"),
		"id with two parts":         id("cairn.probe"),
		"id in capitals":            id("org.Cairn.probe"),
		"no name":                   func(m *Manifest) { m.Name = " " },
		"terminal sequence":         func(m *Manifest) { m.Name = "a\x1b[31m" },
		"direction override":        func(m *Manifest) { m.Name = "a\u202eb" },
		"version":                   version("1.0"),
		"version with a path":       version("1.0.0/../.."),
		"build metadata":            version("1.0.0+a"),
		"admin permission":          perms("admin"),
		"write permission":          perms("inventory:write"),
		"secrets permission":        perms("secrets:read"),
		"finance permission":        perms("finance:read"),
		"permission twice":          perms(PermInfra, PermInfra),
		"any host":                  perms("network:*"),
		"ip host":                   perms("network:10.0.0.1"),
		"local host":                perms("network:localhost"),
		"host with a port":          perms("network:example.org:22"),
		"unknown event":             func(m *Manifest) { m.Permissions = append(m.Permissions, PermEvents); m.Events = []string{"x.y"} },
		"events without permission": func(m *Manifest) { m.Events = []string{"server.created"} },
		"event of nobody": func(m *Manifest) {
			m.Permissions = append(m.Permissions, PermEvents)
			m.Events = []string{"shop:order.paid"}
		},
		"event without a name": func(m *Manifest) {
			m.Permissions = append(m.Permissions, PermEvents)
			m.Events = []string{"org.cairn.other:"}
		},
		"event of its own": func(m *Manifest) {
			m.Permissions = append(m.Permissions, PermEvents)
			m.Events = []string{probeID + ":order.paid"}
		},
		"publishes without permission": func(m *Manifest) { m.Publishes = []string{"order.paid"} },
		"publishes an event of Cairn": func(m *Manifest) {
			m.Permissions = append(m.Permissions, PermPublish)
			m.Publishes = []string{probeID + ":order.paid"}
		},
		"webhook without permission": func(m *Manifest) { m.Webhooks = []HookDecl{{"shop", "Shop"}} },
		"webhook with a path": func(m *Manifest) {
			m.Permissions = append(m.Permissions, PermWebhook)
			m.Webhooks = []HookDecl{{"a/b", "Shop"}}
		},
		"tasks without permission":   func(m *Manifest) { m.Tasks = []TaskDecl{{"a", "5m"}} },
		"task too often":             func(m *Manifest) { m.Permissions = append(m.Permissions, PermTasks); m.Tasks = []TaskDecl{{"a", "1s"}} },
		"page without permission":    func(m *Manifest) { m.Permissions = nil },
		"depends on itself":          func(m *Manifest) { m.Dependencies = []Dependency{{ID: probeID, Version: "1.0.0"}} },
		"dependency without version": func(m *Manifest) { m.Dependencies = []Dependency{{ID: "org.cairn.other", Version: ""}} },
		"conflicts with itself":      func(m *Manifest) { m.Conflicts = []Conflict{{ID: probeID}} },
		"conflict twice": func(m *Manifest) {
			m.Conflicts = []Conflict{{ID: "org.cairn.other"}, {ID: "org.cairn.other", Version: "1.0.0"}}
		},
		"needs what it refuses": func(m *Manifest) {
			m.Dependencies, m.Conflicts = []Dependency{{ID: "org.cairn.other", Version: "1.0.0"}}, []Conflict{{ID: "org.cairn.other"}}
		},
		"command outside":         func(m *Manifest) { m.Runtime.Commands = map[string]string{"linux/amd64": "../../bin/sh"} },
		"absolute command":        func(m *Manifest) { m.Runtime.Commands = map[string]string{"linux/amd64": "/bin/sh"} },
		"no command":              func(m *Manifest) { m.Runtime.Commands = nil },
		"any without interpreter": func(m *Manifest) { m.Runtime.Commands = map[string]string{"any": "x"} },
		"interpreter":             func(m *Manifest) { m.Runtime.Interpreter = "bash" },
		"runtime":                 func(m *Manifest) { m.Runtime.Type = "docker" },
		"too much memory":         func(m *Manifest) { m.Runtime.Resources.MemoryMB = 9000 },
		"secret with a default":   func(m *Manifest) { m.Config = []ConfigField{{Key: "k", Label: "K", Type: "secret", Default: "x"}} },
		"address with a default": func(m *Manifest) {
			m.Config = []ConfigField{{Key: "k", Label: "K", Type: "url", Default: "http://127.0.0.1"}}
		},
		"javascript homepage": func(m *Manifest) { m.Homepage = "javascript:alert(1)" },
		"repository":          func(m *Manifest) { m.Repository = "a/../b" },
	} {
		if _, err := ParseManifest(manifestJSON(t, probeManifest(edit))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	good := string(manifestJSON(t, probeManifest()))
	for name, raw := range map[string]string{
		"empty":           ``,
		"not an object":   `[]`,
		"unknown field":   strings.Replace(good, `"id"`, `"permisions":["admin"],"id"`, 1),
		"field twice":     strings.Replace(good, `"id"`, `"permissions":[],"id"`, 1),
		"field twice, Id": strings.Replace(good, `"id"`, `"ID":"org.cairn.other","id"`, 1),
		"two objects":     good + `{}`,
		"too large":       good + strings.Repeat(" ", maxManifest),
	} {
		if _, err := ParseManifest([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ParseManifest([]byte(`{"manifest_version":2,"new":1}`)); !errors.Is(err, ErrIncompatible) {
		t.Errorf("newer manifest: %v", err)
	}
}

func TestCompatible(t *testing.T) {
	for name, c := range map[string]struct {
		edit  func(*Manifest)
		cairn string
		ok    bool
	}{
		"same":            {func(*Manifest) {}, "0.3.0", true},
		"cairn too old":   {func(m *Manifest) { m.Compatibility.Cairn = ">=0.4.0" }, "v0.3.0", false},
		"cairn ok":        {func(m *Manifest) { m.Compatibility.Cairn = ">=0.3.0, <1.0.0" }, "v0.3.0", true},
		"cairn dev":       {func(m *Manifest) { m.Compatibility.Cairn = ">=9.0.0" }, "dev", true},
		"protocol":        {func(m *Manifest) { m.Compatibility.APIVersion = "v2" }, "0.3.0", false},
		"not this system": {func(m *Manifest) { m.Runtime.Commands = map[string]string{"freebsd/arm64": "x"} }, "0.3.0", false},
	} {
		if err := probeManifest(c.edit).Compatible(c.cairn); (err == nil) != c.ok || err != nil && !errors.Is(err, ErrIncompatible) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSemver(t *testing.T) {
	order := []string{"0.9.0", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.2.0", "1.10.0", "2.0.0"}
	for i, a := range order {
		for j, b := range order {
			x, err1 := ParseSemver(a)
			y, err2 := ParseSemver(b)
			if err1 != nil || err2 != nil {
				t.Fatal(err1, err2)
			}
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := x.Compare(y); got != want {
				t.Errorf("%s vs %s = %d", a, b, got)
			}
		}
	}
	for c, vs := range map[string]string{
		"^1.2.0": "1.2.0 1.9.9 !2.0.0 !1.1.0", "^0.2.0": "0.2.5 !0.3.0", ">=1.0.0, <2.0.0": "1.5.0 !2.0.0 !0.9.0", "1.0.0": "1.0.0 !1.0.1", ">1.0.0": "1.0.1 !1.0.0", "<=1.0.0": "1.0.0 !1.0.1",
	} {
		k, err := ParseConstraint(c)
		if err != nil {
			t.Fatal(err)
		}
		for v := range strings.FieldsSeq(vs) {
			raw, no := strings.CutPrefix(v, "!")
			p, _ := ParseSemver(raw)
			if k.Allows(p) == no {
				t.Errorf("%s allows %s = %v", c, raw, !no)
			}
		}
	}
	for _, bad := range []string{"", "x", ">=1", "1.0.0,", "~1.0.0"} {
		if _, err := ParseConstraint(bad); err == nil {
			t.Errorf("constraint %q accepted", bad)
		}
	}
}

// TestSchemaFile keeps the published schema and the code together.
func TestSchemaFile(t *testing.T) {
	raw, err := os.ReadFile("../../docs/extension-manifest.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	type node struct {
		Properties           map[string]*node `json:"properties"`
		Items                *node            `json:"items"`
		Required             []string         `json:"required"`
		AdditionalProperties any              `json:"additionalProperties"`
		Enum                 []any            `json:"enum"`
	}
	var root node
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	var check func(path string, n *node, typ reflect.Type)
	check = func(path string, n *node, typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			if typ.Kind() == reflect.Slice {
				if n = n.Items; n == nil {
					t.Errorf("%s: no items", path)
					return
				}
			}
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct {
			return
		}
		if n.AdditionalProperties != false {
			t.Errorf("%s: unknown fields must be refused", path)
		}
		var names []string
		for f := range typ.Fields() {
			name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			names = append(names, name)
			p := n.Properties[name]
			if p == nil {
				t.Errorf("%s.%s: missing from the schema", path, name)
				continue
			}
			if required := opts == ""; required != slices.Contains(n.Required, name) {
				t.Errorf("%s.%s: required differs", path, name)
			}
			check(path+"."+name, p, f.Type)
		}
		for name := range n.Properties {
			if !slices.Contains(names, name) {
				t.Errorf("%s.%s: only in the schema", path, name)
			}
		}
	}
	check("manifest", &root, reflect.TypeFor[Manifest]())
}

func TestTranslations(t *testing.T) {
	with := func(tr map[string]map[string]string) func(*Manifest) {
		return func(m *Manifest) {
			m.UI.Pages = []PageDecl{{Path: "notes", Label: "Notes"}}
			m.Translations = tr
		}
	}
	m, err := ParseManifest(manifestJSON(t, probeManifest(with(map[string]map[string]string{"fr": {"Probe": "Sonde", "Notes": "Carnet"}}))))
	if err != nil {
		t.Fatal(err)
	}
	fr := m.In("fr")
	if fr.Name != "Sonde" || fr.UI.Menu != "Sonde" || fr.UI.Pages[0].Label != "Carnet" || fr.Description != m.Description || fr.ID != m.ID {
		t.Errorf("%+v %+v", fr, fr.UI)
	}
	if m.Name != "Probe" || m.UI.Menu != "Probe" || m.UI.Pages[0].Label != "Notes" || m.In("de") != m {
		t.Error("the original changed, or an unknown language did something")
	}
	for name, tr := range map[string]map[string]map[string]string{
		"typo":     {"fr": {"Prob": "Sonde"}},
		"too long": {"fr": {"Notes": strings.Repeat("a", 31)}},
		"empty":    {"fr": {"Probe": " "}},
		"language": {"../fr": {"Probe": "Sonde"}},
		"terminal": {"fr": {"Probe": "a\x1b[31m"}},
	} {
		if _, err := ParseManifest(manifestJSON(t, probeManifest(with(tr)))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
