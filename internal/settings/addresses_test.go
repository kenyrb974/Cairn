package settings

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"testing"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestParseRange(t *testing.T) {
	for in, want := range map[string]string{
		" 203.0.113.7/24 ": "203.0.113.0/24", "203.0.113.7": "203.0.113.7/32", "2001:db8::1/64": "2001:db8::/64", "2001:db8::1": "2001:db8::1/128",
		"10.0.0.0/8": "10.0.0.0/8", "0.0.0.0/0": "", "2000::/3": "", "203.0.113.0/33": "", "x": "", "": "", "fe80::1%eth0": "", "::ffff:1.2.3.0/120": "",
	} {
		p, err := ParseRange(in)
		if want == "" && err == nil || want != "" && p.String() != want {
			t.Errorf("%q: %v %v", in, p, err)
		}
	}
}

func TestRangesAndReservations(t *testing.T) {
	ctx, st := context.Background(), memory.New()
	manager := func() *Manager {
		m := &Manager{Store: st, File: &config.Config{}}
		if err := m.Reload(ctx); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m, other := manager(), manager() // two processes on the same store
	pfx, ip := netip.MustParsePrefix, netip.MustParseAddr
	id, err := m.SaveRange(ctx, "", IPRange{Name: " Paris ", Prefix: pfx("203.0.113.0/24"), Gateway: ip("203.0.113.1")}, 0, "keny")
	if err != nil {
		t.Fatal(err)
	}
	refused := func(what string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", what, err, want)
		}
	}
	_, err = other.SaveRange(ctx, "", IPRange{Name: "x", Prefix: pfx("203.0.113.128/25")}, 0, "ops")
	refused("overlap seen by another process", err, ErrRangeOverlap)
	_, err = m.SaveRange(ctx, "", IPRange{Name: "x", Prefix: pfx("198.51.100.0/24"), Gateway: ip("203.0.113.1")}, 0, "keny")
	refused("gateway outside", err, ErrGateway)
	refused("no purpose", m.Reserve(ctx, ip("203.0.113.5"), IPReservation{Label: " "}, 0, "keny"), ErrAddrNoPurpose)
	refused("outside", m.Reserve(ctx, ip("198.51.100.5"), IPReservation{Label: "x"}, 0, "keny"), ErrAddrOutside)
	refused("gateway", m.Reserve(ctx, ip("203.0.113.1"), IPReservation{Label: "x"}, 0, "keny"), ErrAddrGateway)

	// Many people reserve the same address at once: one gets it.
	var wg sync.WaitGroup
	results := make([]error, 20)
	for i := range results {
		wg.Go(func() {
			results[i] = []*Manager{m, other}[i%2].Reserve(ctx, ip("203.0.113.5"), IPReservation{Label: fmt.Sprint("n", i)}, 0, "keny")
		})
	}
	wg.Wait()
	won := 0
	for _, err := range results {
		if err == nil {
			won++
		} else if !errors.Is(err, ErrAddrTaken) {
			t.Errorf("loser: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d reservations of one address", won)
	}

	if err := m.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	refused("range in use", m.RemoveRange(ctx, id), ErrRangeUsed)
	_, err = m.SaveRange(ctx, id, IPRange{Name: "Paris", Prefix: pfx("203.0.113.128/25")}, 1, "keny")
	refused("shrunk", err, ErrRangeUsed)
	_, err = m.SaveRange(ctx, id, IPRange{Name: "Paris", Prefix: pfx("203.0.113.0/24"), Gateway: ip("203.0.113.5")}, 1, "keny")
	refused("gateway on a reservation", err, ErrGatewayTaken)
	_, err = m.SaveRange(ctx, id, IPRange{Name: "Paris", Prefix: pfx("203.0.113.0/24")}, 9, "keny")
	refused("stale", err, store.ErrSettingChanged)
	if man := m.State().Manual(); len(man.Ranges) != 1 || man.Ranges[0].Name != "Paris" || len(man.Reserved) != 1 || !man.Empty() {
		t.Errorf("inventory: %+v", man)
	}
	if err := m.Release(ctx, ip("203.0.113.5")); err != nil {
		t.Fatal(err)
	}
	if err := m.RemoveRange(ctx, id); err != nil {
		t.Fatal(err)
	}
	refused("twice", m.RemoveRange(ctx, id), store.ErrNotFound)
}
