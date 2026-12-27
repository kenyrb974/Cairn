// Package passkeytest stands for a phone, in tests.
package passkeytest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/kenyrb974/cairn/internal/passkey"
)

type Phone struct {
	ID    string
	Flags byte
	Count uint32
	key   *ecdsa.PrivateKey
}

func New(t testing.TB) *Phone {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 20)
	rand.Read(id)
	return &Phone{ID: encode(id), Flags: 0x05, key: key} // present and recognised
}

func encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func client(kind, challenge string, site passkey.Site) []byte {
	b, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": site.Origin, "crossOrigin": false})
	return b
}

func (p *Phone) head(site passkey.Site, flags byte) []byte {
	host := sha256.Sum256([]byte(site.Host))
	return binary.BigEndian.AppendUint32(append(host[:], flags), p.Count)
}

func (p *Phone) Create(challenge string, site passkey.Site) passkey.Created {
	point, err := p.key.PublicKey.Bytes()
	if err != nil {
		panic(err)
	}
	id, _ := base64.RawURLEncoding.DecodeString(p.ID)
	data := append(p.head(site, p.Flags|0x40), make([]byte, 16)...)
	data = append(binary.BigEndian.AppendUint16(data, uint16(len(id))), id...)
	data = append(append(data, 0xa5, 1, 2, 3, 0x26, 0x20, 1, 0x21, 0x58, 0x20), point[1:33]...)
	data = append(append(data, 0x22, 0x58, 0x20), point[33:]...)
	return passkey.Created{ClientData: encode(client("webauthn.create", challenge, site)), AuthData: encode(data)}
}

func (p *Phone) Sign(challenge string, site passkey.Site) passkey.Signed {
	c, data := client("webauthn.get", challenge, site), p.head(site, p.Flags)
	hash := sha256.Sum256(c)
	sum := sha256.Sum256(append(append([]byte{}, data...), hash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, p.key, sum[:])
	if err != nil {
		panic(err)
	}
	return passkey.Signed{ID: p.ID, ClientData: encode(c), AuthData: encode(data), Signature: encode(sig)}
}
