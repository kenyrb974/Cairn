// Package passkey checks what a phone signs once it has recognised its owner
// (Face ID, a fingerprint, the code of the screen): Web Authentication, with
// ES256 keys, which every phone makes. No attestation is asked for: which
// maker built the phone does not matter here.
package passkey

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
)

// Site is where the portal is, as the browser sees it.
type Site struct {
	Origin string // https://clients.example.com
	Host   string // clients.example.com
}

// SiteOf gives the site of a request made to host.
func SiteOf(host string, secure bool) Site {
	s := Site{Origin: "http://" + host, Host: host}
	if secure {
		s.Origin = "https://" + host
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		s.Host = h
	}
	s.Origin, s.Host = strings.ToLower(s.Origin), strings.ToLower(s.Host)
	return s
}

// Credential is a key of a phone. The private half never leaves it.
type Credential struct {
	ID    string `bson:"credential"` // base64url
	Key   []byte `bson:"public_key"` // uncompressed P-256 point
	Count uint32 `bson:"count"`      // signatures made, when the phone counts them
}

const (
	userPresent  = 1 << 0
	userVerified = 1 << 2 // recognised, not only a touch
	withKey      = 1 << 6

	headSize = 32 + 1 + 4 // of the authenticator data: site, flags, count
	maxField = 4096
	maxID    = 1023
)

// ErrRefused is behind every refusal.
var ErrRefused = errors.New("passkey refused")

func refused(why string) error { return fmt.Errorf("%w: %s", ErrRefused, why) }

func decode(s string) ([]byte, error) {
	if s == "" || len(s) > maxField {
		return nil, refused("field missing or too long")
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, refused("not base64url")
	}
	return b, nil
}

// clientData checks what the browser says it asked the phone.
func clientData(raw []byte, kind, challenge string, site Site) error {
	var d struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return refused("client data")
	}
	switch {
	case d.Type != kind:
		return refused("type")
	case challenge == "" || subtle.ConstantTimeCompare([]byte(d.Challenge), []byte(challenge)) != 1:
		return refused("challenge")
	case d.Origin != site.Origin || d.CrossOrigin:
		return refused("origin")
	}
	return nil
}

// head checks the start of the authenticator data.
func head(data []byte, site Site) (flags byte, count uint32, err error) {
	if len(data) < headSize {
		return 0, 0, refused("authenticator data")
	}
	host := sha256.Sum256([]byte(site.Host))
	flags = data[32]
	switch {
	case !bytes.Equal(data[:32], host[:]):
		return 0, 0, refused("site")
	case flags&userPresent == 0 || flags&userVerified == 0:
		return 0, 0, refused("the phone did not recognise its owner")
	}
	return flags, binary.BigEndian.Uint32(data[33:headSize]), nil
}

// An ES256 key has a single canonical encoding (RFC 9053, CTAP2), so there is
// no need for a CBOR reader: kty EC2, alg ES256, crv P-256, then x and y.
var (
	coseX = []byte{0xa5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01, 0x21, 0x58, 0x20}
	coseY = []byte{0x22, 0x58, 0x20}
)

func pointOf(cose []byte) ([]byte, error) {
	const x, y = 10, 10 + 32 + 3
	if len(cose) < y+32 || !bytes.Equal(cose[:x], coseX) || !bytes.Equal(cose[x+32:y], coseY) {
		return nil, refused("not an ES256 key")
	}
	point := append([]byte{4}, cose[x:x+32]...)
	point = append(point, cose[y:y+32]...)
	if _, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point); err != nil {
		return nil, refused("key not on the curve")
	}
	return point, nil
}

// Created is what a browser gives for a new key, in base64url.
type Created struct{ ClientData, AuthData string }

// Accept checks a new key. challenge is the one given for it, in base64url.
func Accept(c Created, challenge string, site Site) (Credential, error) {
	client, err := decode(c.ClientData)
	if err != nil {
		return Credential{}, err
	}
	data, err := decode(c.AuthData)
	if err != nil {
		return Credential{}, err
	}
	if err := clientData(client, "webauthn.create", challenge, site); err != nil {
		return Credential{}, err
	}
	flags, count, err := head(data, site)
	if err != nil {
		return Credential{}, err
	}
	rest := data[headSize:]
	if flags&withKey == 0 || len(rest) < 18 { // 16 for the model of the phone, 2 for a length
		return Credential{}, refused("no key")
	}
	n := int(binary.BigEndian.Uint16(rest[16:18]))
	rest = rest[18:]
	if n == 0 || n > maxID || len(rest) < n {
		return Credential{}, refused("credential id")
	}
	key, err := pointOf(rest[n:])
	if err != nil {
		return Credential{}, err
	}
	return Credential{ID: base64.RawURLEncoding.EncodeToString(rest[:n]), Key: key, Count: count}, nil
}

// Signed is what a browser gives when the phone answers a challenge.
type Signed struct{ ID, ClientData, AuthData, Signature string }

// Verify checks an answer, and gives the count to keep.
func (c Credential) Verify(s Signed, challenge string, site Site) (uint32, error) {
	if c.ID == "" || s.ID != c.ID {
		return 0, refused("another key")
	}
	client, err := decode(s.ClientData)
	if err != nil {
		return 0, err
	}
	data, err := decode(s.AuthData)
	if err != nil {
		return 0, err
	}
	sig, err := decode(s.Signature)
	if err != nil {
		return 0, err
	}
	if err := clientData(client, "webauthn.get", challenge, site); err != nil {
		return 0, err
	}
	_, count, err := head(data, site)
	if err != nil {
		return 0, err
	}
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), c.Key)
	if err != nil {
		return 0, refused("stored key")
	}
	hash := sha256.Sum256(client)
	sum := sha256.Sum256(append(bytes.Clone(data), hash[:]...))
	if !ecdsa.VerifyASN1(key, sum[:], sig) {
		return 0, refused("signature")
	}
	// Phones that share a key between devices do not count: always 0.
	if (count != 0 || c.Count != 0) && count <= c.Count {
		return 0, refused("the count went back: the key may have been copied")
	}
	return count, nil
}
