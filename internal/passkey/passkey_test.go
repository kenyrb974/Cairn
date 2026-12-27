package passkey_test

import (
	"encoding/base64"
	"errors"
	"testing"

	"github.com/kenyrb974/cairn/internal/passkey"
	"github.com/kenyrb974/cairn/internal/passkey/passkeytest"
)

func flip(s string, i int) string {
	b, _ := base64.RawURLEncoding.DecodeString(s)
	if i < 0 {
		i += len(b)
	}
	b[i] ^= 1
	return base64.RawURLEncoding.EncodeToString(b)
}

func TestSiteOf(t *testing.T) {
	for host, want := range map[string]passkey.Site{
		"Clients.example.com": {Origin: "https://clients.example.com", Host: "clients.example.com"},
		"localhost:8098":      {Origin: "https://localhost:8098", Host: "localhost"},
	} {
		if got := passkey.SiteOf(host, true); got != want {
			t.Errorf("%s: %+v", host, got)
		}
	}
	if got := passkey.SiteOf("localhost:1", false).Origin; got != "http://localhost:1" {
		t.Error(got)
	}
}

func TestAccept(t *testing.T) {
	site := passkey.SiteOf("clients.example.com", true)
	phone := passkeytest.New(t)
	good := phone.Create("c1", site)
	if c, err := passkey.Accept(good, "c1", site); err != nil || c.ID != phone.ID || len(c.Key) != 65 {
		t.Fatalf("%+v %v", c, err)
	}
	touch := passkeytest.New(t)
	touch.Flags = 0x01 // there, but not recognised
	for name, x := range map[string]passkey.Created{
		"empty":           {},
		"other site":      phone.Create("c1", passkey.SiteOf("evil.example.com", true)),
		"plain http":      phone.Create("c1", passkey.SiteOf("clients.example.com", false)),
		"other challenge": phone.Create("c2", site),
		"only touched":    touch.Create("c1", site),
		"key changed":     {ClientData: good.ClientData, AuthData: flip(good.AuthData, -1)},
		"cut":             {ClientData: good.ClientData, AuthData: good.AuthData[:80]},
		"a signature":     {ClientData: phone.Sign("c1", site).ClientData, AuthData: good.AuthData},
	} {
		if _, err := passkey.Accept(x, "c1", site); !errors.Is(err, passkey.ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := passkey.Accept(phone.Create("", site), "", site); err == nil {
		t.Error("no challenge")
	}
}

func TestVerify(t *testing.T) {
	site := passkey.SiteOf("clients.example.com", true)
	phone, other := passkeytest.New(t), passkeytest.New(t)
	c, err := passkey.Accept(phone.Create("c1", site), "c1", site)
	if err != nil {
		t.Fatal(err)
	}
	good := phone.Sign("c2", site)
	if n, err := c.Verify(good, "c2", site); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	change := func(f func(*passkey.Signed)) passkey.Signed { x := good; f(&x); return x }
	touch := *phone
	touch.Flags = 0x01
	for name, x := range map[string]passkey.Signed{
		"empty":           {},
		"other challenge": phone.Sign("c1", site),
		"other site":      phone.Sign("c2", passkey.SiteOf("evil.example.com", true)),
		"only touched":    touch.Sign("c2", site),
		"other phone":     other.Sign("c2", site),
		"other key":       change(func(s *passkey.Signed) { s.Signature = other.Sign("c2", site).Signature }),
		"flags changed":   change(func(s *passkey.Signed) { s.AuthData = flip(s.AuthData, 33) }),
		"signature":       change(func(s *passkey.Signed) { s.Signature = flip(s.Signature, -1) }),
	} {
		if _, err := c.Verify(x, "c2", site); !errors.Is(err, passkey.ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// A phone that counts never goes back.
	phone.Count = 5
	if c.Count, err = c.Verify(phone.Sign("c3", site), "c3", site); err != nil || c.Count != 5 {
		t.Fatal(c.Count, err)
	}
	for _, n := range []uint32{5, 4, 0} {
		phone.Count = n
		if _, err := c.Verify(phone.Sign("c4", site), "c4", site); err == nil {
			t.Errorf("count %d accepted", n)
		}
	}
}
