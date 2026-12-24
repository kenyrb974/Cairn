package extension

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Pack makes the archive of an extension from its folder. The same files
// give the same archive. Hidden files and links are refused rather than
// published by accident.
func Pack(dir string) (*Manifest, []byte, string, error) {
	m, _, err := loadTree(dir)
	if err != nil {
		return nil, nil, "", err
	}
	var programs []string
	for _, c := range m.Runtime.Commands {
		programs = append(programs, c)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(d.Name(), ".") {
			return fmt.Errorf("%s : fichier caché, retire-le du dossier", rel)
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s : lien ou fichier spécial, refusé", rel)
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		mode := int64(0o644)
		if slices.Contains(programs, rel) {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: rel, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return err
		}
		_, err = tw.Write(body)
		return err
	})
	if err != nil {
		return nil, nil, "", err
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		return nil, nil, "", err
	}
	if buf.Len() > MaxArchive {
		return nil, nil, "", fmt.Errorf("archive de plus de %d Mio", MaxArchive>>20)
	}
	// What Install will refuse is better known now.
	tmp, err := os.MkdirTemp("", "cairn-pack-")
	if err != nil {
		return nil, nil, "", err
	}
	defer os.RemoveAll(tmp)
	if err := unpack(bytes.NewReader(buf.Bytes()), tmp); err != nil {
		return nil, nil, "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	return m, buf.Bytes(), hex.EncodeToString(sum[:]), nil
}

// NewKey writes a private signing key in a new file, and returns the
// public one.
func NewKey(path string) (string, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if err := errors.Join(pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}), f.Close()); err != nil {
		return "", err
	}
	return encodeKey(pub), nil
}

// ReadKey reads a file made by NewKey.
func ReadKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, _ := pem.Decode(raw)
	if b == nil {
		return nil, fmt.Errorf("%s n'est pas une clé de signature", path)
	}
	k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
	key, ok := k.(ed25519.PrivateKey)
	if err != nil || !ok {
		return nil, fmt.Errorf("%s n'est pas une clé Ed25519", path)
	}
	return key, nil
}
