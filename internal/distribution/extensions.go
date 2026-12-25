package distribution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/store"
)

const maxSignature = 4 << 10

// Actor is who the audit log names for what a distribution installs.
func (d *Distribution) Actor() string { return "distribution:" + d.ID }

// Check opens each archive as an installation would, and returns the
// manifests in the order of the file.
func (d *Distribution) Check(cairn string) ([]*extension.Manifest, error) {
	root, err := os.OpenRoot(d.dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var out []*extension.Manifest
	var errs []error
	for _, x := range d.Extensions {
		m, err := x.check(root, d.dir, cairn)
		if err != nil {
			errs = append(errs, fmt.Errorf("extension %s : %w", x.ID, err))
			continue
		}
		out = append(out, m)
	}
	return out, errors.Join(errs...)
}

func (x Extension) check(root *os.Root, dir, cairn string) (*extension.Manifest, error) {
	f, err := root.Open(filepath.FromSlash(x.Archive))
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	_, err = io.Copy(h, io.LimitReader(f, extension.MaxArchive+1))
	f.Close()
	if err != nil {
		return nil, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if sum != x.SHA256 {
		return nil, fmt.Errorf("sha256 attendu %s, celui de %s est %s", x.SHA256, x.Archive, sum)
	}
	sig, err := x.signature(root)
	if err != nil {
		return nil, err
	}
	if sig != nil {
		if _, err := extension.VerifySignature(sig, sum); err != nil {
			return nil, err
		}
	} else if !x.AllowUnsigned {
		return nil, fmt.Errorf("%w (ajoute %s.sig, ou \"allow_unsigned\": true)", extension.ErrUnsigned, x.Archive)
	}
	m, err := extension.Validate(filepath.Join(dir, filepath.FromSlash(x.Archive)), cairn)
	if err != nil {
		return nil, err
	}
	if m.ID != x.ID {
		return nil, fmt.Errorf("l'archive contient l'extension %s", m.ID)
	}
	return m, nil
}

// signature is nil when there is none.
func (x Extension) signature(root *os.Root) ([]byte, error) {
	sig, err := readFile(root, x.Archive+".sig", maxSignature)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return sig, err
}

// Install puts the extensions of the distribution in place. As everywhere, a
// new one stays off until an administrator approves it, and an update that
// asks for more permissions waits for them. A version that is already known
// is left alone: someone may have gone back from it on purpose. One failure
// does not stop the others.
func (d *Distribution) Install(ctx context.Context, admin *extension.Admin, logf func(string, ...any)) {
	if d == nil || len(d.Extensions) == 0 {
		return
	}
	root, err := os.OpenRoot(d.dir)
	if err != nil {
		logf("distribution : %v", err)
		return
	}
	defer root.Close()
	for _, x := range d.Extensions {
		done, err := d.install(ctx, admin, root, x)
		if err != nil {
			logf("distribution : extension %s non installée : %v", x.ID, err)
			continue
		}
		if done == nil {
			continue
		}
		switch {
		case !done.Update:
			logf("distribution : extension %s %s installée, à approuver dans la console", x.ID, done.Manifest.Version)
		case len(done.NewPermissions) > 0:
			logf("distribution : extension %s %s demande de nouvelles permissions, à approuver dans la console", x.ID, done.Manifest.Version)
		default:
			logf("distribution : extension %s mise à jour en %s", x.ID, done.Manifest.Version)
		}
	}
}

// install returns nil when there is nothing to do.
func (d *Distribution) install(ctx context.Context, admin *extension.Admin, root *os.Root, x Extension) (*extension.Installed, error) {
	cur, err := admin.Store.ExtensionByID(ctx, x.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	known := err == nil
	for _, p := range cur.Packages {
		if p.ArchiveSHA256 == x.SHA256 {
			return nil, nil
		}
	}
	if known {
		m, err := x.check(root, d.dir, admin.Version)
		if err != nil {
			return nil, err
		}
		newer, err := after(m.Version, cur.Version)
		if err != nil || !newer { // updated by hand since
			return nil, err
		}
	}
	sig, err := x.signature(root)
	if err != nil {
		return nil, err
	}
	f, err := root.Open(filepath.FromSlash(x.Archive))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return admin.Install(ctx, d.Actor(), extension.Offer{Archive: f, Signature: sig, SHA256: x.SHA256, ID: x.ID,
		Source: "distribution " + d.ID + " " + d.Version, AllowUnsigned: x.AllowUnsigned})
}

func after(a, b string) (bool, error) {
	x, err := extension.ParseSemver(a)
	if err != nil {
		return false, err
	}
	y, err := extension.ParseSemver(b)
	return err == nil && x.Compare(y) > 0, err
}
