// Package totp implements time-based one-time passwords (RFC 6238) as
// used by authenticator apps: HMAC-SHA1, 6 digits, 30 second steps.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	Period = 30 // seconds per step
	Digits = 6
	// Skew is the number of steps accepted before and after the current
	// one, for clocks that drift a little.
	Skew = 1
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns a random 160-bit secret in base32, the form that
// authenticator apps accept.
func NewSecret() string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported systems
	}
	return b32.EncodeToString(b)
}

// decode accepts the secret with spaces, lowercase or padding, as people
// copy it.
func decode(secret string) ([]byte, error) {
	s := strings.ToUpper(strings.ReplaceAll(secret, " ", ""))
	s = strings.TrimRight(s, "=")
	k, err := b32.DecodeString(s)
	if err != nil || len(k) < 10 {
		return nil, fmt.Errorf("invalid TOTP secret")
	}
	return k, nil
}

// Step is the counter for a time.
func Step(t time.Time) int64 { return t.Unix() / Period }

// codeAt computes the code of one step (RFC 4226 dynamic truncation).
func codeAt(key []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", Digits, v%1000000)
}

// Code returns the code for a time (tests, and `cairn` never needs it
// otherwise).
func Code(secret string, t time.Time) (string, error) {
	k, err := decode(secret)
	if err != nil {
		return "", err
	}
	return codeAt(k, Step(t)), nil
}

// Normalize keeps the digits of what was typed ("123 456" -> "123456").
func Normalize(code string) string {
	var sb strings.Builder
	for _, r := range code {
		if r >= '0' && r <= '9' {
			sb.WriteRune(r)
		} else if r != ' ' && r != '-' {
			return ""
		}
	}
	return sb.String()
}

// Verify checks a code against the steps around t and returns the step
// that matched, so the caller can refuse to accept it twice. It compares
// in constant time and checks every step.
func Verify(secret, code string, t time.Time) (step int64, ok bool) {
	code = Normalize(code)
	k, err := decode(secret)
	if err != nil || len(code) != Digits {
		return 0, false
	}
	now := Step(t)
	for d := int64(-Skew); d <= Skew; d++ {
		if subtle.ConstantTimeCompare([]byte(codeAt(k, now+d)), []byte(code)) == 1 && !ok {
			step, ok = now+d, true
		}
	}
	return step, ok
}

// URI is the otpauth:// address shown as a QR code. issuer names the
// console ("Cairn"), account the login.
func URI(issuer, account, secret string) string {
	label := url.PathEscape(issuer) + ":" + url.PathEscape(account)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(Digits))
	q.Set("period", fmt.Sprint(Period))
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// URIs gives the address, then shorter ones for a QR code it does not fit
// in: the names only tell the entries of an application apart.
func URIs(issuer, account, secret string) []string {
	out := []string{URI(issuer, account, secret)}
	for _, n := range []int{24, 12, 6} {
		out = append(out, URI(cut(issuer, n), cut(account, 2*n), secret))
	}
	return out
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n])) + "."
	}
	return s
}

// Group splits the secret in blocks of 4 for reading and typing.
func Group(secret string) string {
	var sb strings.Builder
	for i, r := range secret {
		if i > 0 && i%4 == 0 {
			sb.WriteByte(' ')
		}
		sb.WriteRune(r)
	}
	return sb.String()
}
