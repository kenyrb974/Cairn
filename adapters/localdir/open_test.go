package localdir

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestOpenBackup(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "backups")
	for name, body := range map[string]string{"backups/a/b.tar.gz": "0123456789", "secret": "no"} {
		p := filepath.Join(outer, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(body), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	linked := os.Symlink(filepath.Join(outer, "secret"), filepath.Join(root, "link.tar.gz")) == nil
	a := New("d", root, "", 0)
	for _, c := range []struct {
		from, to int64
		want     string
	}{{0, 0, "0123456789"}, {0, 4, "0123"}, {4, 7, "456"}, {8, 0, "89"}} {
		p, err := a.OpenBackup(t.Context(), "a/b.tar.gz", c.from, c.to)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(p.Body)
		p.Body.Close()
		if string(got) != c.want || p.Size != 10 || p.Mark == "" {
			t.Errorf("%d..%d: %q, %+v", c.from, c.to, got, p)
		}
	}
	if _, err := a.OpenBackup(t.Context(), "a/gone.tar.gz", 0, 0); !errors.Is(err, core.ErrBackupGone) {
		t.Errorf("deleted: %v", err)
	}
	for _, id := range []string{"../secret", "a", "", filepath.Join(outer, "secret"), "link.tar.gz"} {
		if id == "link.tar.gz" && !linked {
			continue
		}
		if p, err := a.OpenBackup(t.Context(), id, 0, 0); err == nil {
			p.Body.Close()
			t.Errorf("%q was opened", id)
		}
	}
}
