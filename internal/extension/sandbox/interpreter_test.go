package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFindInterpreter(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("made of shell scripts")
	}
	put := func(name, script string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	names := []string{"python3", "python"}
	store := put("python3", "echo 'Python was not found; run without arguments to install from the Microsoft Store'; exit 1")
	storeQuiet := put("python3", "exit 0")
	real := put("python", "echo Python 3.13.1")
	node := put("node", "echo v22.1.0")

	if got, err := findInterpreter(names, []string{store, "", ".", real}, nil); err != nil || got != filepath.Join(real, "python") {
		t.Errorf("behind the shortcut: %q %v", got, err)
	}
	if got, err := findInterpreter([]string{"node"}, []string{node}, nil); err != nil || got != filepath.Join(node, "node") {
		t.Errorf("node: %q %v", got, err)
	}
	for _, dir := range []string{store, storeQuiet} {
		if _, err := findInterpreter(names, []string{dir}, nil); err == nil || !strings.Contains(err.Error(), "python3 n'est pas installé") || !strings.Contains(err.Error(), dir) {
			t.Errorf("only the shortcut: %v", err)
		}
	}
	if _, err := findInterpreter(names, []string{node}, nil); err == nil || !strings.Contains(err.Error(), "python3 n'est pas installé") {
		t.Errorf("nothing: %v", err)
	}
}
