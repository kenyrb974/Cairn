// Package finance keeps the receipts book (livre des recettes), the
// purchases register and computes contributions, CFE and profitability.
// Amounts are integer cents: no floating point on money.
package finance

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Cents is an amount in euro cents.
type Cents int64

// ParseEUR accepts "12", "12.5", "12,50", "1 234,56", "-3,10".
func ParseEUR(s string) (Cents, error) {
	s = strings.NewReplacer(" ", "", " ", "", "€", "").Replace(strings.TrimSpace(s))
	s = strings.Replace(s, ",", ".", 1)
	if s == "" {
		return 0, fmt.Errorf("empty amount")
	}
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) > 2 {
		return 0, fmt.Errorf("amount %q: more than 2 decimals", s)
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("amount %q: %w", s, err)
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("amount %q: %w", s, err)
	}
	c := Cents(w*100 + f)
	if neg {
		c = -c
	}
	return c, nil
}

// String formats as "1 234,56 €".
func (c Cents) String() string {
	neg := c < 0
	if neg {
		c = -c
	}
	whole := strconv.FormatInt(int64(c)/100, 10)
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteRune(' ')
		}
		b.WriteRune(r)
	}
	s := fmt.Sprintf("%s,%02d €", b.String(), int64(c)%100)
	if neg {
		s = "-" + s
	}
	return s
}

// Decimal formats as "1234.56" (CSV, JSON-friendly).
func (c Cents) Decimal() string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	return fmt.Sprintf("%s%d.%02d", sign, int64(c)/100, int64(c)%100)
}

// MulPct returns c × pct / 100, rounded half away from zero to the cent.
func (c Cents) MulPct(pct float64) Cents {
	return Cents(math.Round(float64(c) * pct / 100))
}

// UnmarshalJSON accepts a JSON string ("12,50") or number (12.5) in euros.
func (c *Cents) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		s = string(b)
	}
	v, err := ParseEUR(s)
	*c = v
	return err
}

// MarshalJSON writes euros as a string "12.50" to keep precision.
func (c Cents) MarshalJSON() ([]byte, error) { return json.Marshal(c.Decimal()) }
