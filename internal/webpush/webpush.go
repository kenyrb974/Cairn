// Package webpush sends notifications to browsers and installed web
// applications, through the push service each of them uses (Apple, Google,
// Mozilla, Microsoft). It follows RFC 8030 (sending), RFC 8291 (encryption:
// the push service cannot read the message) and RFC 8292 (the key that tells
// who sends).
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxPayload is what every push service accepts, once encrypted.
	MaxPayload  = 3000
	recordSize  = 4096
	maxEndpoint = 1000
	tokenTTL    = 12 * time.Hour // of the signature; the services refuse more than 24
)

var (
	// ErrGone: the device unsubscribed, or the application was removed.
	ErrGone = errors.New("cet appareil n'est plus abonné")
	// ErrSubscription: not something a browser gives.
	ErrSubscription = errors.New("abonnement refusé : ce navigateur utilise un service de notification inconnu")
)

var b64 = base64.RawURLEncoding

// decode accepts the padding some browsers add.
func decode(s string) ([]byte, error) { return b64.DecodeString(strings.TrimRight(s, "=")) }

// Key signs what is sent. Browsers tie their subscription to it.
type Key struct{ priv *ecdsa.PrivateKey }

func NewKey() (*Key, error) {
	p, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Key{p}, nil
}

// ParseKey reads what Private gave.
func ParseKey(private string) (*Key, error) {
	raw, err := decode(private)
	if err != nil {
		return nil, errors.New("webpush: invalid key")
	}
	p, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, errors.New("webpush: invalid key")
	}
	return &Key{p}, nil
}

// Private is the secret to seal and keep.
func (k *Key) Private() (string, error) {
	raw, err := k.priv.Bytes()
	return b64.EncodeToString(raw), err
}

// Public is given to browsers when they subscribe.
func (k *Key) Public() (string, error) {
	raw, err := k.priv.PublicKey.Bytes()
	return b64.EncodeToString(raw), err
}

// Subscription is what a browser gives once its owner agreed.
type Subscription struct {
	Endpoint string `bson:"endpoint"`
	P256dh   string `bson:"p256dh"` // public key of the browser
	Auth     string `bson:"auth"`
}

// services are the push services of the browsers. An endpoint comes from a
// visitor: without this list anyone could have Cairn call any address.
var services = []string{
	"fcm.googleapis.com",                // Chrome, Edge on Android, Samsung Internet
	".push.apple.com",                   // Safari, and the applications of an iPhone
	"updates.push.services.mozilla.com", // Firefox
	".notify.windows.com",               // Edge on Windows
}

func known(host string) bool {
	for _, s := range services {
		if host == s || strings.HasPrefix(s, ".") && strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

// Message is one notification to send.
type Message struct {
	Payload []byte
	TTL     time.Duration // how long the service keeps it for a phone that is off
	Urgent  bool          // wakes a sleeping phone
}

// Client sends. Its zero value is ready.
type Client struct {
	HTTP *http.Client
	Now  func() time.Time
	// Known replaces the list of push services, in tests. It receives the
	// host with its port, if any.
	Known func(host string) bool
}

// transport never follows a redirection: the address was checked, not where
// it could lead.
var transport = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// Check refuses a subscription that no browser would give.
func (c *Client) Check(s Subscription) error {
	known := known
	if c.Known != nil {
		known = c.Known
	}
	u, err := url.Parse(s.Endpoint)
	if err != nil || len(s.Endpoint) > maxEndpoint || u.Scheme != "https" || u.User != nil || u.Fragment != "" || !known(u.Host) {
		return ErrSubscription
	}
	if _, _, err := s.keys(); err != nil {
		return ErrSubscription
	}
	return nil
}

func (s Subscription) keys() (*ecdh.PublicKey, []byte, error) {
	raw, err := decode(s.P256dh)
	if err != nil {
		return nil, nil, err
	}
	pub, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, nil, err
	}
	auth, err := decode(s.Auth)
	if err == nil && len(auth) != 16 {
		err = errors.New("auth: 16 bytes expected")
	}
	return pub, auth, err
}

// Send gives a message to the push service of a device. contact is the
// address of the site, for the service to know whom to write to. ErrGone when
// the subscription must be forgotten.
func (c *Client) Send(ctx context.Context, k *Key, contact string, s Subscription, m Message) error {
	if err := c.Check(s); err != nil {
		return err
	}
	if len(m.Payload) > MaxPayload {
		return fmt.Errorf("webpush: message of %d bytes, %d at most", len(m.Payload), MaxPayload)
	}
	eph, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	body, err := encrypt(s, m.Payload, eph, salt)
	if err != nil {
		return err
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	auth, err := k.authorization(s.Endpoint, contact, now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.Endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("webpush: invalid endpoint")
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(m.TTL.Seconds())))
	req.Header.Set("Urgency", "normal")
	if m.Urgent {
		req.Header.Set("Urgency", "high")
	}
	client := c.HTTP
	if client == nil {
		client = transport
	}
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error // its text holds the endpoint, which is a secret
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("push service %s: %w", req.URL.Host, err)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusGone:
		return ErrGone
	case res.StatusCode < 200 || res.StatusCode > 299:
		why, _ := io.ReadAll(io.LimitReader(res.Body, 200))
		return fmt.Errorf("push service %s: %s %q", req.URL.Host, res.Status, why)
	}
	return nil
}

// authorization is the header of RFC 8292: a short JWT signed with ES256.
func (k *Key) authorization(endpoint, contact string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", errors.New("webpush: invalid endpoint")
	}
	claims, err := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": now.Add(tokenTTL).Unix(), "sub": contact})
	if err != nil {
		return "", err
	}
	text := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	pub, err := k.Public()
	return "vapid t=" + text + "." + b64.EncodeToString(sig) + ", k=" + pub, err
}

// encrypt makes the only record of an aes128gcm body (RFC 8188), with the
// keys of RFC 8291.
func encrypt(s Subscription, plain []byte, eph *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	pub, auth, err := s.keys()
	if err != nil {
		return nil, err
	}
	shared, err := eph.ECDH(pub)
	if err != nil {
		return nil, err
	}
	mine := eph.PublicKey().Bytes()
	info := "WebPush: info\x00" + string(pub.Bytes()) + string(mine)
	ikm, err := hkdf.Key(sha256.New, shared, auth, info, 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := append([]byte{}, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(mine)))
	out = append(out, mine...)
	return aead.Seal(out, nonce, append(bytes.Clone(plain), 2), nil), nil // 2: last record
}
