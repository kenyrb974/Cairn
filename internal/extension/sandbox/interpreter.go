package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// findInterpreter returns the first program of dirs, under one of names,
// that really answers --version. A name being there is not enough: without
// Python, Windows puts a "python3" that only offers to open its store, and
// that one may come before the real Python.
func findInterpreter(names, dirs, env []string) (string, error) {
	hollow := ""
	for _, name := range names {
		for _, dir := range dirs {
			if !filepath.IsAbs(dir) {
				continue // never the current folder
			}
			path, err := exec.LookPath(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			if answers(path, dir, env) {
				return path, nil
			}
			hollow = path
		}
	}
	if hollow != "" {
		return "", fmt.Errorf("%s n'est pas installé sur cette machine : %s existe mais ne marche pas (sous Windows, c'est souvent le raccourci du Microsoft Store)", names[0], hollow)
	}
	return "", fmt.Errorf("%s n'est pas installé sur cette machine", names[0])
}

func answers(path, dir string, env []string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, env, time.Second
	out, err := cmd.Output()
	v := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(string(out)), "Python "), "v")
	return err == nil && v != "" && v[0] >= '0' && v[0] <= '9'
}
