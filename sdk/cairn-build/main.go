// Command cairn-build compiles an extension written in Go for every platform
// of its manifest. From the folder of the extension:
//
//	go run github.com/kenyrb974/cairn/sdk/cairn-build
//	cairn extensions pack dist
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "cairn-build:", err)
		os.Exit(1)
	}
}

func run() error {
	const manifest = "cairn-extension.json"
	raw, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	var m struct {
		Runtime struct {
			Commands map[string]string `json:"commands"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	if err := os.RemoveAll("dist"); err != nil {
		return err
	}
	for platform, program := range m.Runtime.Commands {
		goos, arch, _ := strings.Cut(platform, "/")
		out := filepath.Join("dist", filepath.FromSlash(program))
		fmt.Println(platform, out)
		cmd := exec.Command("go", "build", "-trimpath", "-ldflags", "-s -w", "-o", out, ".")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+arch, "CGO_ENABLED=0")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join("dist", manifest), raw, 0o644)
}
