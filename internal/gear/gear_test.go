package gear

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func TestParse(t *testing.T) {
	pin := strings.Repeat("ab", 32)
	got, err := Parse("\n 192.0.2.5  pve 1 \r\nILO.example.com:8443 SHA256:" + strings.Repeat("AB:", 31) + "AB\n2001:db8::1\n[2001:db8::2]:162 sw1\n")
	want := []Device{{Host: "192.0.2.5", Machine: "pve 1"}, {Host: "ilo.example.com:8443", Pin: pin}, {Host: "2001:db8::1"}, {Host: "[2001:db8::2]:162", Machine: "sw1"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, err)
	}
	for i, want := range []string{"192.0.2.5 443", "ilo.example.com 8443", "2001:db8::1 443", "2001:db8::2 162"} {
		host, port := got[i].Address(443)
		if h, p, _ := strings.Cut(want, " "); h != host || p != map[int]string{443: "443", 8443: "8443", 162: "162"}[port] {
			t.Errorf("%s %d, want %s", host, port, want)
		}
	}
	for _, bad := range []string{"", "https://192.0.2.5", "a/b", "user@host", "a\na", "host:0", "host:99999", "-x", "a sha256:12", strings.Repeat("a", 254),
		many(MaxDevices + 1)} {
		if l, err := Parse(bad); err == nil {
			t.Errorf("%q accepted: %v", bad, l)
		}
	}
}

func many(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("h" + strings.Repeat("x", i) + "\n")
	}
	return b.String()
}

func TestSource(t *testing.T) {
	watts := 120.0
	s, err := New("rack", "redfish", "a pve1\nb\nc\nd", func(_ context.Context, d Device) (core.Usage, string, error) {
		switch d.Host {
		case "a":
			return core.Usage{Name: "own-name", Power: &watts, Faults: []core.Fault{{Kind: "power"}, {Kind: "fan"}, {Kind: "power"}}}, "", nil
		case "b":
			return core.Usage{Name: "web1.lan", Kind: core.UsageDevice}, "no watts", nil
		case "c":
			panic("odd answer")
		}
		return core.Usage{}, "", ErrDenied
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.Usage(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v %v", list, err)
	}
	a, b := list[0], list[1]
	if a.Ref != (core.SourceRef{System: "redfish", Instance: "rack", ID: "a"}) || a.Name != "pve1" || !reflect.DeepEqual(a.Aliases, []string{"pve1"}) || a.Kind != core.UsageNode || len(a.Faults) != 2 {
		t.Errorf("%+v", a)
	}
	if b.Name != "web1.lan" || !reflect.DeepEqual(b.Aliases, []string{"web1.lan", "b"}) || b.Kind != core.UsageDevice {
		t.Errorf("%+v", b)
	}
	p, err := s.Collect(t.Context())
	if want := []string{"b : no watts", "c : lecture impossible", "d : refuse le compte ou le mot de passe"}; err != nil || !reflect.DeepEqual(p.Warnings, want) {
		t.Errorf("%q %v", p.Warnings, err)
	}

	s, _ = New("rack", "redfish", "a\nb", func(context.Context, Device) (core.Usage, string, error) { return core.Usage{}, "", ErrDenied })
	if _, err := s.Usage(t.Context()); !errors.Is(err, ErrDenied) {
		t.Error(err)
	}
}

// The service of the clouds that gives credentials is no device.
func TestLookup(t *testing.T) {
	if _, err := (Device{Host: "169.254.169.254"}).Lookup(t.Context(), 161); !errors.Is(err, httpx.ErrForbiddenAddress) {
		t.Error(err)
	}
	if at, err := (Device{Host: "192.0.2.7:1161"}).Lookup(t.Context(), 161); err != nil || at.String() != "192.0.2.7:1161" {
		t.Error(at, err)
	}
}
