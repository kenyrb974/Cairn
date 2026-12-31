package totp_test

import (
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/qr"
	"github.com/kenyrb974/cairn/internal/totp"
)

// Accents take six bytes each in an address, and the name of the hoster is
// there twice.
func TestLongNamesStillHaveACode(t *testing.T) {
	secret := totp.NewSecret()
	long := totp.URIs(strings.Repeat("Hébergé été ", 6), strings.Repeat("é", 60)+"@example.com", secret)
	if _, err := qr.Encode(long[0]); err == nil {
		t.Fatal("this one was meant to be too long")
	}
	if _, err := qr.EncodeFirst(long...); err != nil {
		t.Error(err)
	}
	for _, u := range long {
		if !strings.Contains(u, secret) {
			t.Errorf("no secret in %s", u)
		}
	}
	if u := totp.URIs("Cairn", "a@example.com", secret); u[0] != u[1] {
		t.Errorf("short names are cut: %v", u)
	}
}
