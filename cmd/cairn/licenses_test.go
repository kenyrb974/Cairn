package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const licensesFile = "../../THIRD-PARTY-LICENSES"

// Releases and the image contain other people's code: its licenses must
// follow. After a change of dependency:
//
//	CAIRN_UPDATE_LICENSES=1 go test ./cmd/cairn
func TestThirdPartyLicenses(t *testing.T) {
	var mods []string
	for _, target := range []string{"linux", "windows"} {
		cmd := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}\t{{.Dir}}{{end}}{{end}}", ".")
		cmd.Env = append(os.Environ(), "GOOS="+target, "GOARCH=amd64", "CGO_ENABLED=0")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal("go list:", err)
		}
		mods = append(mods, strings.FieldsFunc(string(out), func(r rune) bool { return r == '\n' || r == '\r' })...)
	}
	slices.Sort(mods)
	mods = slices.Compact(mods)
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal("go env:", err)
	}
	const fonts = "../../internal/web/assets/static/fonts/"

	var b strings.Builder
	b.WriteString("Cairn is under the Apache License 2.0, see LICENSE. Its binaries also contain\nthe works below, each under its own license.\n")
	add := func(name string, files ...string) {
		for _, f := range files {
			text, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "\n%s\n%s, %s\n\n%s\n", strings.Repeat("=", 78), name, filepath.Base(f), strings.TrimSpace(unix(text)))
		}
	}
	add("Go standard library", filepath.Join(strings.TrimSpace(string(root)), "LICENSE"))
	for _, m := range mods {
		name, dir, _ := strings.Cut(m, "\t")
		var files []string
		for _, pattern := range []string{"LICENSE*", "License*", "NOTICE*", "PATENTS*", "THIRD-PARTY-NOTICES*"} {
			found, _ := filepath.Glob(filepath.Join(dir, pattern))
			files = append(files, found...)
		}
		if len(files) == 0 {
			t.Errorf("%s has no license file: check whether Cairn may contain it", name)
		}
		add(name, files...)
	}
	add("Hanken Grotesk", fonts+"hanken-grotesk-OFL.txt")
	add("Martian Mono", fonts+"martian-mono-OFL.txt")

	if os.Getenv("CAIRN_UPDATE_LICENSES") != "" {
		if err := os.WriteFile(licensesFile, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	have, err := os.ReadFile(licensesFile)
	if err != nil {
		t.Fatal(err)
	}
	if unix(have) != b.String() {
		t.Error("THIRD-PARTY-LICENSES is out of date: CAIRN_UPDATE_LICENSES=1 go test ./cmd/cairn")
	}
}

// unix: git may give the files Windows line ends.
func unix(b []byte) string { return strings.ReplaceAll(string(b), "\r\n", "\n") }
