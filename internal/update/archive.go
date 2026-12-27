package update

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// The program is some 40 MB, the rest a few pages of text.
const (
	maxArchive = 512 << 20
	maxProgram = 512 << 20
	maxOther   = 1 << 20
)

// unpacked is the folder, in deploy, of an archive whose version is not known yet.
const unpacked = "next"

// Unpack writes the program of a release and its deploy folder in dir,
// once the whole archive has the expected sum. An empty sum is not checked:
// the caller says so.
func Unpack(r io.Reader, sum, dir string) (program string, err error) {
	f, err := os.CreateTemp(dir, ".archive-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, maxArchive+1))
	if err != nil {
		return "", err
	}
	if n > maxArchive {
		return "", errors.New("archive trop grosse")
	}
	if got := hex.EncodeToString(h.Sum(nil)); sum != "" && !strings.EqualFold(got, sum) {
		return "", fmt.Errorf("archive abîmée ou remplacée : son empreinte est %s, il fallait %s", got, sum)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	z, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("archive illisible : %w", err)
	}
	deploy := filepath.Join(dir, "deploy", unpacked)
	if err := os.RemoveAll(deploy); err != nil {
		return "", err
	}
	t := tar.NewReader(z)
	for {
		x, err := t.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("archive illisible : %w", err)
		}
		// Everything is in one folder, named after the version.
		_, name, _ := strings.Cut(strings.TrimPrefix(x.Name, "./"), "/")
		if x.Typeflag != tar.TypeReg || name != path.Clean(name) || strings.Contains(name, "..") || strings.Contains(name, `\`) {
			continue
		}
		switch {
		case name == "cairn" && program == "":
			program = filepath.Join(dir, "next")
			err = write(t, program, 0o755, maxProgram)
		case strings.HasPrefix(name, "deploy/"):
			to := filepath.Join(deploy, filepath.FromSlash(strings.TrimPrefix(name, "deploy/")))
			if err = os.MkdirAll(filepath.Dir(to), 0o755); err == nil {
				err = write(t, to, 0o644, maxOther)
			}
		}
		if err != nil {
			return "", err
		}
	}
	if program == "" {
		return "", errors.New("pas de programme « cairn » dans cette archive")
	}
	return program, nil
}

func write(r io.Reader, to string, mode os.FileMode, max int64) error {
	l := &io.LimitedReader{R: r, N: max + 1}
	if err := place(l, to, mode); err != nil {
		return err
	}
	if l.N == 0 {
		_ = os.Remove(to)
		return fmt.Errorf("%s : trop gros", filepath.Base(to))
	}
	return nil
}
