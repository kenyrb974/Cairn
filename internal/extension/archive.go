package extension

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Limits of an archive. The unpacked size is counted while reading, so a
// small archive that inflates without end stops here.
const (
	MaxArchive     = 64 << 20
	maxUnpacked    = 256 << 20
	maxFiles       = 5000
	maxPathDepth   = 16
	signatureLabel = "cairn-extension-v1\n"
)

// Signature is the content of the file next to an archive (.sig).
type Signature struct {
	Key       string `json:"key"`       // Ed25519 public key, base64
	Signature string `json:"signature"` // of "cairn-extension-v1\n" + hex SHA-256 of the archive, base64
}

// VerifySignature returns the public key that signed the archive.
func VerifySignature(raw []byte, archiveSHA256 string) (string, error) {
	var s Signature
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if len(raw) > 4096 || dec.Decode(&s) != nil {
		return "", errors.New("fichier de signature illisible")
	}
	key, err1 := base64.StdEncoding.DecodeString(s.Key)
	sig, err2 := base64.StdEncoding.DecodeString(s.Signature)
	if err1 != nil || err2 != nil || len(key) != ed25519.PublicKeySize {
		return "", errors.New("fichier de signature illisible")
	}
	if !ed25519.Verify(key, []byte(signatureLabel+archiveSHA256), sig) {
		return "", errors.New("signature fausse : l'archive a été modifiée ou n'a pas été signée avec cette clé")
	}
	return base64.StdEncoding.EncodeToString(key), nil
}

// Sign makes the .sig file of an archive.
func Sign(key ed25519.PrivateKey, archiveSHA256 string) ([]byte, error) {
	return json.MarshalIndent(Signature{
		Key:       base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)),
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(signatureLabel+archiveSHA256))),
	}, "", "  ")
}

func encodeKey(pub ed25519.PublicKey) string { return base64.StdEncoding.EncodeToString(pub) }

// KeyFingerprint is a short form of a public key, to compare by eye.
func KeyFingerprint(key string) string {
	if key == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return "?"
	}
	sum := sha256.Sum256(raw)
	h := hex.EncodeToString(sum[:8])
	return h[:4] + "-" + h[4:8] + "-" + h[8:12] + "-" + h[12:]
}

// unpack extracts a .tar.gz into dir, which must be new and empty. Only
// folders and regular files with plain relative names are accepted.
func unpack(r io.Reader, dir string) error {
	zr, err := gzip.NewReader(bufio.NewReader(r))
	if err != nil {
		return fmt.Errorf("archive illisible (.tar.gz attendu) : %w", err)
	}
	limited := &io.LimitedReader{R: zr, N: maxUnpacked + 1}
	tr := tar.NewReader(limited)
	root, err := os.OpenRoot(dir) // a second barrier: nothing leaves dir
	if err != nil {
		return err
	}
	defer root.Close()
	seen := map[string]bool{}
	for n := 0; ; n++ {
		h, err := tr.Next()
		if limited.N <= 0 {
			return fmt.Errorf("archive refusée : plus de %d Mio une fois ouverte", maxUnpacked>>20)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("archive illisible : %w", err)
		}
		if n >= maxFiles {
			return fmt.Errorf("archive refusée : plus de %d fichiers", maxFiles)
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
			if name == "" || name == "." {
				continue
			}
		}
		if err := checkRelPath(name); err != nil {
			return fmt.Errorf("archive refusée : %w", err)
		}
		if strings.Count(name, "/") >= maxPathDepth {
			return fmt.Errorf("archive refusée : %q est trop profond", name)
		}
		key := strings.ToLower(name) // Windows and macOS ignore case
		if seen[key] && h.Typeflag != tar.TypeDir {
			return fmt.Errorf("archive refusée : %q y est deux fois", name)
		}
		seen[key] = true
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(filepath.FromSlash(name), 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := root.MkdirAll(filepath.FromSlash(path.Dir(name)), 0o755); err != nil {
				return err
			}
			mode := fs.FileMode(0o644)
			if h.FileInfo().Mode()&0o111 != 0 {
				mode = 0o755 // never setuid, setgid or writable by others
			}
			f, err := root.OpenFile(filepath.FromSlash(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if limited.N <= 0 {
				return fmt.Errorf("archive refusée : plus de %d Mio une fois ouverte", maxUnpacked>>20)
			}
			if err != nil {
				return fmt.Errorf("archive illisible : %w", err)
			}
		default:
			return fmt.Errorf("archive refusée : %q est un lien ou un fichier spécial", name)
		}
	}
	if _, err := io.Copy(io.Discard, limited); err != nil { // checks the gzip checksum
		return fmt.Errorf("archive illisible : %w", err)
	}
	return nil
}

// treeDigest covers the name and the content of every
// file, to notice a change made after the installation.
func treeDigest(dir string) (string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s n'est pas un fichier ordinaire", p)
		}
		rel, err := filepath.Rel(dir, p)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		return "", err
	}
	slices.Sort(files)
	h := sha256.New()
	for _, name := range files {
		f, err := os.Open(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return "", err
		}
		st, err := f.Stat()
		if err == nil {
			fmt.Fprintf(h, "%d:%s %d\n", len(name), name, st.Size())
			_, err = io.Copy(h, f)
		}
		f.Close()
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
