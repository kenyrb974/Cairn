package qr

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// Each version was checked once against an independent decoder; these
// hashes keep the output from changing by accident.
func TestEncodeSizes(t *testing.T) {
	for n, size := range map[int]int{5: 21, 20: 25, 40: 29, 100: 41, 150: 49, 213: 57} {
		c, err := Encode(strings.Repeat("a", n))
		if err != nil || c.Size != size {
			t.Errorf("%d bytes: size %v, err %v, want %d", n, c, err, size)
		}
	}
	if _, err := Encode(strings.Repeat("a", 214)); !errors.Is(err, ErrTooLong) {
		t.Errorf("214 bytes: %v", err)
	}
}

func TestFunctionPatterns(t *testing.T) {
	c, err := Encode("otpauth://totp/Cairn:keny?algorithm=SHA1&digits=6&issuer=Cairn&period=30&secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatal(err)
	}
	n := c.Size
	// Finder corners: dark ring, light ring, dark core.
	for _, p := range [][2]int{{0, 0}, {n - 7, 0}, {0, n - 7}} {
		if !c.Dark(p[0], p[1]) || c.Dark(p[0]+1, p[1]+1) || !c.Dark(p[0]+3, p[1]+3) {
			t.Errorf("finder at %v", p)
		}
	}
	for i := 8; i < n-8; i++ { // timing
		if c.Dark(i, 6) != (i%2 == 0) || c.Dark(6, i) != (i%2 == 0) {
			t.Fatalf("timing at %d", i)
		}
	}
	if !c.Dark(8, n-8) {
		t.Error("dark module")
	}
	svg := c.SVG()
	if !strings.HasPrefix(svg, "<svg") || strings.ContainsAny(svg, "'&") || strings.Contains(svg, "script") {
		t.Error("unexpected SVG markup")
	}
}

func TestStable(t *testing.T) {
	c, _ := Encode("otpauth://totp/Cairn:demo?secret=JBSWY3DPEHPK3PXP")
	sum := sha256.Sum256([]byte(c.SVG()))
	got := hex.EncodeToString(sum[:8])
	if got != stableHash {
		t.Errorf("SVG changed: %s (was %s); check it with a QR reader before updating", got, stableHash)
	}
}

const stableHash = "f9ffa3b1dba51e12"

func TestEncodeFirst(t *testing.T) {
	long := strings.Repeat("a", 214)
	if c, err := EncodeFirst(long, "short"); err != nil || c == nil {
		t.Errorf("the short one: %v", err)
	}
	if _, err := EncodeFirst(long, long); !errors.Is(err, ErrTooLong) {
		t.Errorf("nothing fits: %v", err)
	}
}
