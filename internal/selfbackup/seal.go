// Package selfbackup saves and restores Cairn itself: its database, the
// keys that open the sealed secrets, its files and its extensions, in one
// encrypted file. The backups of customers are another matter (core.Backup).
//
// The file is encrypted for a public key drawn from a password. Cairn only
// keeps the public half: it can write backups every night, and neither it
// nor who steals its disk can open those already written.
package selfbackup

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"time"
	"unicode/utf8"
)

// MinPassword is the shortest password accepted. A stolen file can be
// attacked at leisure, unlike the login page.
const MinPassword = 14

const (
	magic      = "CAIRN-BACKUP 1\n"
	iterations = 600_000
	maxIter    = 5_000_000 // a header is read before it can be trusted
	maxHeader  = 4 << 10
	chunkSize  = 64 << 10
)

var (
	ErrShortPassword = errors.New("mot de passe trop court : 14 caractères au moins, par exemple cinq mots au hasard")
	ErrPassword      = errors.New("ce n'est pas le mot de passe de cette sauvegarde")
	ErrFormat        = errors.New("ce fichier n'est pas une sauvegarde de Cairn, ou vient d'une version plus récente")
	ErrDamaged       = errors.New("sauvegarde abîmée ou incomplète : rien n'en a été utilisé")
)

// Recipient is what is needed to write a backup, not to read one.
type Recipient struct {
	Public     []byte `json:"public"`
	Salt       []byte `json:"salt"`
	Iterations int    `json:"iterations"`
}

// NewRecipient draws the public key of a password.
func NewRecipient(password string) (Recipient, error) {
	if utf8.RuneCountInString(password) < MinPassword {
		return Recipient{}, ErrShortPassword
	}
	r := Recipient{Salt: make([]byte, 16), Iterations: iterations}
	if _, err := rand.Read(r.Salt); err != nil {
		return Recipient{}, err
	}
	key, err := r.derive(password)
	if err != nil {
		return Recipient{}, err
	}
	r.Public = key.PublicKey().Bytes()
	return r, nil
}

func (r Recipient) derive(password string) (*ecdh.PrivateKey, error) {
	if r.Iterations < 100_000 || r.Iterations > maxIter || len(r.Salt) < 16 {
		return nil, ErrFormat
	}
	raw, err := pbkdf2.Key(sha256.New, password, r.Salt, r.Iterations, 32)
	if err != nil {
		return nil, err
	}
	return ecdh.X25519().NewPrivateKey(raw)
}

// Opens reports whether password is the one of this recipient.
func (r Recipient) Opens(password string) bool {
	key, err := r.derive(password)
	return err == nil && bytes.Equal(key.PublicKey().Bytes(), r.Public)
}

type header struct {
	Recipient
	Ephemeral []byte    `json:"ephemeral"`
	CreatedAt time.Time `json:"created_at"`
}

// fileKey ties the key of the file to its whole header.
func fileKey(shared, head []byte) ([]byte, error) {
	sum := sha256.Sum256(head)
	return hkdf.Key(sha256.New, shared, sum[:], "cairn backup file key", 32)
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// nonce numbers the chunks and marks the last one: a file cut short, or
// whose chunks were moved, does not open.
func nonce(n uint64, last bool) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint64(b[3:], n)
	if last {
		b[11] = 1
	}
	return b
}

type sealer struct {
	w    io.Writer
	aead cipher.AEAD
	buf  []byte
	n    uint64
}

// seal writes the header and returns the writer of the content, to close,
// and the key of the file, to read it back at once.
func seal(w io.Writer, r Recipient, now time.Time) (io.WriteCloser, []byte, error) {
	pub, err := ecdh.X25519().NewPublicKey(r.Public)
	if err != nil {
		return nil, nil, err
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	shared, err := eph.ECDH(pub)
	if err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(header{Recipient: r, Ephemeral: eph.PublicKey().Bytes(), CreatedAt: now.UTC().Truncate(time.Second)})
	if err != nil {
		return nil, nil, err
	}
	head := append([]byte(magic), append(raw, '\n')...)
	key, err := fileKey(shared, head)
	if err != nil {
		return nil, nil, err
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, nil, err
	}
	if _, err := w.Write(head); err != nil {
		return nil, nil, err
	}
	return &sealer{w: w, aead: aead, buf: make([]byte, 0, chunkSize)}, key, nil
}

func (s *sealer) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		if len(s.buf) == chunkSize { // more follows: not the last one
			if err := s.flush(false); err != nil {
				return 0, err
			}
		}
		n := min(chunkSize-len(s.buf), len(p))
		s.buf = append(s.buf, p[:n]...)
		p = p[n:]
	}
	return total, nil
}

func (s *sealer) flush(last bool) error {
	_, err := s.w.Write(s.aead.Seal(nil, nonce(s.n, last), s.buf, nil))
	s.buf = s.buf[:0]
	s.n++
	return err
}

func (s *sealer) Close() error { return s.flush(true) }

func readHeader(r *bufio.Reader) (header, []byte, error) {
	var h header
	got := make([]byte, len(magic))
	if _, err := io.ReadFull(r, got); err != nil || string(got) != magic {
		return h, nil, ErrFormat
	}
	var raw []byte
	for {
		b, err := r.ReadByte()
		if err != nil || len(raw) > maxHeader {
			return h, nil, ErrFormat
		}
		raw = append(raw, b)
		if b == '\n' {
			break
		}
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return h, nil, ErrFormat
	}
	return h, append(got, raw...), nil
}

type opener struct {
	r    *bufio.Reader
	aead cipher.AEAD
	buf  []byte // clear, not read yet
	enc  []byte
	n    uint64
	done bool
}

// unseal opens a file with its password, or with the key seal returned.
func unseal(r io.Reader, password string, key []byte) (io.Reader, error) {
	br := bufio.NewReaderSize(r, chunkSize)
	h, head, err := readHeader(br)
	if err != nil {
		return nil, err
	}
	if key == nil {
		priv, err := h.derive(password)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(priv.PublicKey().Bytes(), h.Public) {
			return nil, ErrPassword
		}
		eph, err := ecdh.X25519().NewPublicKey(h.Ephemeral)
		if err != nil {
			return nil, ErrFormat
		}
		shared, err := priv.ECDH(eph)
		if err != nil {
			return nil, ErrFormat
		}
		if key, err = fileKey(shared, head); err != nil {
			return nil, err
		}
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	return &opener{r: br, aead: aead, enc: make([]byte, chunkSize+aead.Overhead())}, nil
}

func (o *opener) Read(p []byte) (int, error) {
	for len(o.buf) == 0 {
		if o.done {
			return 0, io.EOF
		}
		n, err := io.ReadFull(o.r, o.enc)
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return 0, err
		}
		if err == nil {
			if _, perr := o.r.Peek(1); errors.Is(perr, io.EOF) {
				o.done = true
			} else if perr != nil {
				return 0, perr
			}
		} else {
			o.done = true
		}
		if o.buf, err = o.aead.Open(o.enc[:0], nonce(o.n, o.done), o.enc[:n], nil); err != nil {
			o.buf, o.done = nil, false
			return 0, ErrDamaged
		}
		o.n++
	}
	n := copy(p, o.buf)
	o.buf = o.buf[n:]
	return n, nil
}
