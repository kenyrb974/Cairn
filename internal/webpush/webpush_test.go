package webpush

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The example of RFC 8291, appendix A.
var example = Subscription{
	Endpoint: "https://fcm.googleapis.com/fcm/send/abc",
	P256dh:   "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
	Auth:     "BTBZMqHH6r4Tts7J_aSIgg",
}

func TestEncryptAsTheRFC(t *testing.T) {
	raw, _ := decode("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw")
	eph, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	salt, _ := decode("DGv6ra1nlYgDCS1FRnbzlw")
	got, err := encrypt(example, []byte("When I grow up, I want to be a watermelon"), eph, salt)
	if err != nil {
		t.Fatal(err)
	}
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if b64.EncodeToString(got) != want {
		t.Errorf("got  %s\nwant %s", b64.EncodeToString(got), want)
	}
}

func TestCheck(t *testing.T) {
	c := &Client{}
	for _, ok := range []string{"https://fcm.googleapis.com/fcm/send/x", "https://web.push.apple.com/x", "https://updates.push.services.mozilla.com/wpush/v2/x", "https://db5p.notify.windows.com/w/?token=x"} {
		s := example
		s.Endpoint = ok
		if err := c.Check(s); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "http://fcm.googleapis.com/x", "https://127.0.0.1/x", "https://fcm.googleapis.com:8443/x", "https://fcm.googleapis.com@10.0.0.1/x", "https://u:p@fcm.googleapis.com/x",
		"https://fcm.googleapis.com.evil.example/x", "https://evilpush.apple.com/x", "https://push.apple.com.evil.example/", "file:///etc/passwd", "https://fcm.googleapis.com/" + strings.Repeat("x", maxEndpoint)} {
		s := example
		s.Endpoint = bad
		if err := c.Check(s); !errors.Is(err, ErrSubscription) {
			t.Errorf("%s accepted", bad)
		}
	}
	for _, change := range []func(*Subscription){func(s *Subscription) { s.P256dh = "AAAA" }, func(s *Subscription) { s.Auth = "AAAA" }, func(s *Subscription) { s.Auth = "!" }} {
		s := example
		change(&s)
		if c.Check(s) == nil {
			t.Errorf("%+v accepted", s)
		}
	}
}

func TestSend(t *testing.T) {
	now := time.Unix(1700000000, 0)
	k, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	private, _ := k.Private()
	public, _ := k.Public()
	if k, err = ParseKey(private); err != nil {
		t.Fatal(err)
	}
	if again, _ := k.Public(); again != public {
		t.Fatal("the key changed when read again")
	}
	code := http.StatusCreated
	var got *http.Request
	var body []byte
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		body, _ = io.ReadAll(r.Body)
		if code == http.StatusFound {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(code)
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), Now: func() time.Time { return now }, Known: func(h string) bool { return "https://"+h == srv.URL }}
	c.HTTP.CheckRedirect = transport.CheckRedirect
	s := example
	s.Endpoint = srv.URL + "/push/secret-part"
	send := func() error {
		return c.Send(context.Background(), k, "https://clients.example", s, Message{Payload: []byte("hello"), TTL: time.Hour, Urgent: true})
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("TTL") != "3600" || got.Header.Get("Urgency") != "high" || got.Header.Get("Content-Encoding") != "aes128gcm" || strings.Contains(string(body), "hello") {
		t.Errorf("request: %v", got.Header)
	}
	token, key, ok := strings.Cut(strings.TrimPrefix(got.Header.Get("Authorization"), "vapid t="), ", k=")
	parts := strings.Split(token, ".")
	if !ok || key != public || len(parts) != 3 {
		t.Fatalf("authorization: %s", got.Header.Get("Authorization"))
	}
	raw, _ := decode(key)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig, _ := decode(parts[2])
	if !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Error("wrong signature")
	}
	var claims struct {
		Aud, Sub string
		Exp      int64
	}
	payload, _ := decode(parts[1])
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Aud != srv.URL || claims.Sub != "https://clients.example" || claims.Exp != now.Add(tokenTTL).Unix() {
		t.Errorf("claims: %s", payload)
	}

	for _, code = range []int{404, 410} {
		if err := send(); !errors.Is(err, ErrGone) {
			t.Errorf("%d: %v", code, err)
		}
	}
	for _, code = range []int{302, 403, 429, 500} {
		if err := send(); err == nil || errors.Is(err, ErrGone) || strings.Contains(err.Error(), "secret-part") {
			t.Errorf("%d: %v", code, err)
		}
	}
	srv.Close()
	if err := send(); err == nil || strings.Contains(err.Error(), "secret-part") {
		t.Errorf("down: %v", err)
	}
	if err := c.Send(context.Background(), k, "", s, Message{Payload: make([]byte, MaxPayload+1)}); err == nil {
		t.Error("a message too long was sent")
	}
}
