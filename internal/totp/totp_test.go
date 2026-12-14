package totp

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

// RFC 6238 appendix B, SHA-1 key, last 6 of the 8 digits.
func TestRFC6238Vectors(t *testing.T) {
	secret := base32.StdEncoding.EncodeToString([]byte("12345678901234567890"))
	for unix, want := range map[int64]string{
		59: "287082", 1111111109: "081804", 1111111111: "050471",
		1234567890: "005924", 2000000000: "279037", 20000000000: "353130",
	} {
		got, err := Code(secret, time.Unix(unix, 0))
		if err != nil || got != want {
			t.Errorf("T=%d: %q %v, want %q", unix, got, err, want)
		}
	}
}

func TestVerifyWindow(t *testing.T) {
	s := NewSecret()
	if len(s) != 32 {
		t.Fatalf("secret %q", s)
	}
	now := time.Date(2026, 12, 14, 12, 0, 10, 0, time.UTC)
	for _, d := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		code, _ := Code(s, now.Add(d))
		step, ok := Verify(s, code, now)
		if !ok || step != Step(now.Add(d)) {
			t.Errorf("offset %v refused", d)
		}
	}
	for _, d := range []time.Duration{-90 * time.Second, 90 * time.Second} {
		code, _ := Code(s, now.Add(d))
		if _, ok := Verify(s, code, now); ok {
			t.Errorf("offset %v accepted", d)
		}
	}
	code, _ := Code(s, now)
	if _, ok := Verify(strings.ToLower(Group(s)), code[:3]+" "+code[3:], now); !ok {
		t.Error("grouped lowercase secret or spaced code refused")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "12345a"} {
		if _, ok := Verify(s, bad, now); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestURI(t *testing.T) {
	got := URI("Cairn", "keny", "JBSWY3DPEHPK3PXP")
	want := "otpauth://totp/Cairn:keny?algorithm=SHA1&digits=6&issuer=Cairn&period=30&secret=JBSWY3DPEHPK3PXP"
	if got != want {
		t.Errorf("%s", got)
	}
}
