// Package secret seals the tokens entered in the console, so that a copy
// of the database does not give them away. The key never goes to the
// database: it comes from the environment, or from a file next to
// cairn.json that is created when the first token is sealed.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
)

const (
	// KeyEnv holds the key where Cairn cannot write a file (container,
	// hardened service), e.g. the output of `openssl rand -base64 32`.
	KeyEnv = "CAIRN_SECRET_KEY"
	// PortalKeyEnv holds the key shared by the console and the customer
	// portal. It is apart: the portal, open to the public, must not be able
	// to open the other secrets.
	PortalKeyEnv = "CAIRN_PORTAL_KEY"

	minEnvKey = 32
	prefix    = "v1:"
)

// ErrNoKey: a sealed value exists but the key that opens it is gone.
var ErrNoKey = errors.New("clé de chiffrement introuvable")

// ErrOpen: wrong key, or altered value.
var ErrOpen = errors.New("jeton illisible avec la clé de chiffrement actuelle")

// Box seals and opens values.
type Box struct {
	Env  string // value of KeyEnv; wins over Path
	Path string // key file
	Name string // variable to name in errors, KeyEnv when empty
	Raw  []byte // content of a key file that is not at Path: that of a backup
	mu   sync.Mutex
}

// Sealed reports whether a value was written by Seal.
func Sealed(value string) bool { return strings.HasPrefix(value, prefix) }

// Seal encrypts plain. context ties the result to its owner: a sealed
// value copied onto another record does not open.
func (b *Box) Seal(plain, context string) (string, error) {
	aead, err := b.aead(true)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return prefix + base64.StdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(plain), []byte(context))), nil
}

// Ready reports why SealReady would refuse, nil when it would not.
func (b *Box) Ready() error {
	_, err := b.key(false)
	return err
}

// SealReady is Seal without ever creating the key: for a program that
// shares the key of another one, and must not start its own.
func (b *Box) SealReady(plain, context string) (string, error) {
	if err := b.Ready(); err != nil {
		return "", err
	}
	return b.Seal(plain, context)
}

// Open decrypts a sealed value.
func (b *Box) Open(sealed, context string) (string, error) {
	aead, err := b.aead(false)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(sealed, prefix))
	if err != nil || !strings.HasPrefix(sealed, prefix) || len(raw) < aead.NonceSize() {
		return "", ErrOpen
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], []byte(context))
	if err != nil {
		return "", ErrOpen
	}
	return string(plain), nil
}

// Key returns the key in use, written as in a key file, for a backup of
// Cairn (itself encrypted). ErrNoKey when nothing was ever sealed.
func (b *Box) Key() ([]byte, error) {
	key, err := b.key(false)
	if err != nil {
		return nil, err
	}
	return []byte(base64.StdEncoding.EncodeToString(key) + "\n"), nil
}

func (b *Box) aead(create bool) (cipher.AEAD, error) {
	key, err := b.key(create)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (b *Box) key(create bool) ([]byte, error) {
	if b.Raw != nil {
		return parseKey(b.Raw, "la clé de la sauvegarde")
	}
	if b.Env != "" {
		if len(b.Env) < minEnvKey {
			return nil, fmt.Errorf("%s est trop courte : %d caractères aléatoires au moins", b.name(), minEnvKey)
		}
		sum := sha256.Sum256([]byte(b.Env))
		return sum[:], nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, err := os.ReadFile(b.Path)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return nil, fmt.Errorf("%w (%s)", ErrNoKey, b.Path)
		}
		return b.newKey()
	}
	if err != nil {
		return nil, fmt.Errorf("clé de chiffrement illisible : %w", err)
	}
	return parseKey(raw, b.Path)
}

func parseKey(raw []byte, from string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("%s n'est pas une clé de chiffrement Cairn", from)
	}
	return key, nil
}

func (b *Box) name() string {
	if b.Name != "" {
		return b.Name
	}
	return KeyEnv
}

func (b *Box) newKey() ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(b.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, err = f.WriteString(base64.StdEncoding.EncodeToString(key) + "\n")
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(b.Path) // half-written, just created here
		}
	}
	if err != nil {
		return nil, fmt.Errorf("impossible de créer la clé de chiffrement (définis %s à la place) : %w", b.name(), err)
	}
	return key, nil
}
