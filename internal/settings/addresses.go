package settings

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

// Address ranges and reservations typed in the console (see
// core.AddressBook). The key of a reservation is its address: the store
// itself refuses to give one address to two people at the same time.

const (
	rangePrefix    = "ip:range:"
	reservedPrefix = "ip:reserved:"
)

type IPRange struct {
	Name    string       `json:"name"`
	Prefix  netip.Prefix `json:"prefix"`
	Gateway netip.Addr   `json:"gateway"`
	Note    string       `json:"note,omitempty"`
}

type IPReservation struct {
	Label    string       `json:"label"`
	Customer string       `json:"customer,omitempty"` // reference, of any system
	Host     string       `json:"host,omitempty"`     // reference of a machine
	Until    finance.Date `json:"until"`              // last day, zero: no end
	Note     string       `json:"note,omitempty"`
}

var (
	ErrRange         = UserError("Plage illisible : écris par exemple 203.0.113.0/24, ou une seule adresse.")
	ErrRangeWide     = UserError("Cette plage est trop grande : /8 au plus en IPv4, /16 au plus en IPv6.")
	ErrRangeOverlap  = UserError("Cette plage en recouvre une autre déjà inscrite : modifie l'autre, ou choisis une plage à côté.")
	ErrRangeUsed     = UserError("Des adresses réservées sortiraient de cette plage : libère-les d'abord.")
	ErrGateway       = UserError("La passerelle doit être une adresse de la plage.")
	ErrGatewayTaken  = UserError("Cette adresse est réservée : elle ne peut pas être la passerelle.")
	ErrAddr          = UserError("Adresse illisible : écris par exemple 203.0.113.10.")
	ErrAddrOutside   = UserError("Cette adresse n'est dans aucune de tes plages : ajoute d'abord sa plage.")
	ErrAddrGateway   = UserError("Cette adresse est la passerelle de la plage : elle ne se réserve pas.")
	ErrAddrTaken     = UserError("Cette adresse est déjà réservée.")
	ErrAddrNoPurpose = UserError("Indique à quoi servira cette adresse.")
)

// ParseRange reads "203.0.113.0/24", or one address. Bits after the length
// are dropped: 203.0.113.7/24 is the same range.
func ParseRange(raw string) (netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	p, err := netip.ParsePrefix(raw)
	if err != nil {
		a, aerr := netip.ParseAddr(raw)
		if aerr != nil || a.Zone() != "" {
			return netip.Prefix{}, ErrRange
		}
		a = a.Unmap()
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if p.Addr().Is4In6() {
		return netip.Prefix{}, ErrRange
	}
	if p.Addr().Is4() && p.Bits() < 8 || p.Addr().Is6() && p.Bits() < 16 {
		return netip.Prefix{}, ErrRangeWide
	}
	return p.Masked(), nil
}

// ParseAddress reads one address, as it is stored.
func ParseAddress(raw string) (netip.Addr, error) {
	a, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil || a.Zone() != "" {
		return netip.Addr{}, ErrAddr
	}
	return a.Unmap(), nil
}

func (st *State) addresses(list []store.Setting, bad func(string, error)) {
	for _, v := range list {
		if id, ok := strings.CutPrefix(v.Key, rangePrefix); ok {
			st.Ranges = readEntry(st.Ranges, id, v, bad)
		} else if id, ok := strings.CutPrefix(v.Key, reservedPrefix); ok {
			if _, err := netip.ParseAddr(id); err != nil {
				bad(v.Key, err)
				continue
			}
			st.Reservations = readEntry(st.Reservations, id, v, bad)
		}
	}
	slices.SortStableFunc(st.Ranges, func(a, b Entry[IPRange]) int { return a.V.Prefix.Addr().Compare(b.V.Prefix.Addr()) })
}

func (st *State) Range(id string) (Entry[IPRange], bool) { return find(st.Ranges, id) }

func (st *State) Reservation(a netip.Addr) (Entry[IPReservation], bool) {
	return find(st.Reservations, a.String())
}

func (st *State) addressBook() (ranges []core.IPRange, reserved []core.IPReservation) {
	for _, e := range st.Ranges {
		ranges = append(ranges, core.IPRange{ID: e.ID, Name: e.V.Name, Prefix: e.V.Prefix, Gateway: e.V.Gateway, Note: e.V.Note})
	}
	for _, e := range st.Reservations {
		a, err := netip.ParseAddr(e.ID)
		if err != nil {
			continue
		}
		reserved = append(reserved, core.IPReservation{Addr: a, Label: e.V.Label, Customer: e.V.Customer, Host: e.V.Host, Until: e.V.Until.Time, Note: e.V.Note})
	}
	return ranges, reserved
}

// saveChecked checks a change against the settings as they are stored now,
// not as this process last saw them, then writes it.
func (m *Manager) saveChecked(ctx context.Context, key string, v any, version int, by string, check func(*State) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.build(ctx)
	if err != nil {
		return err
	}
	if err := check(st); err != nil {
		return err
	}
	if err := m.put(ctx, key, v, nil, version, by); err != nil {
		return err
	}
	return m.reload(ctx)
}

// SaveRange adds (id "") or changes a range, and returns its id.
func (m *Manager) SaveRange(ctx context.Context, id string, x IPRange, version int, by string) (string, error) {
	if err := clean(200, &x.Name); err != nil {
		return "", err
	}
	if err := clean(2000, &x.Note); err != nil {
		return "", err
	}
	if x.Name == "" {
		return "", ErrNoName
	}
	if !x.Prefix.IsValid() {
		return "", ErrRange
	}
	if x.Gateway.IsValid() && !x.Prefix.Contains(x.Gateway) {
		return "", ErrGateway
	}
	if id == "" {
		id, version = newID(), 0
	} else if version == 0 {
		return "", store.ErrSettingChanged
	}
	return id, m.saveChecked(ctx, rangePrefix+id, x, version, by, func(st *State) error {
		if slices.ContainsFunc(st.Ranges, func(e Entry[IPRange]) bool { return e.ID != id && e.V.Prefix.Overlaps(x.Prefix) }) {
			return ErrRangeOverlap
		}
		old, _ := st.Range(id)
		for _, e := range st.Reservations {
			a, _ := netip.ParseAddr(e.ID)
			if old.V.Prefix.Contains(a) && !x.Prefix.Contains(a) {
				return ErrRangeUsed
			}
			if a == x.Gateway {
				return ErrGatewayTaken
			}
		}
		return nil
	})
}

// RemoveRange refuses while an address of the range is reserved.
func (m *Manager) RemoveRange(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, err := m.build(ctx)
	if err != nil {
		return err
	}
	x, ok := st.Range(id)
	if !ok {
		return store.ErrNotFound
	}
	for _, e := range st.Reservations {
		if a, _ := netip.ParseAddr(e.ID); x.V.Prefix.Contains(a) {
			return ErrRangeUsed
		}
	}
	if err := m.Store.DeleteSetting(ctx, rangePrefix+id); err != nil {
		return err
	}
	return m.reload(ctx)
}

// Reserve sets an address aside (version 0) or changes its reservation.
func (m *Manager) Reserve(ctx context.Context, a netip.Addr, x IPReservation, version int, by string) error {
	if err := clean(200, &x.Label, &x.Customer, &x.Host); err != nil {
		return err
	}
	if err := clean(2000, &x.Note); err != nil {
		return err
	}
	if x.Label == "" {
		return ErrAddrNoPurpose
	}
	err := m.saveChecked(ctx, reservedPrefix+a.String(), x, version, by, func(st *State) error {
		i := slices.IndexFunc(st.Ranges, func(e Entry[IPRange]) bool { return e.V.Prefix.Contains(a) })
		if i < 0 {
			return ErrAddrOutside
		}
		if st.Ranges[i].V.Gateway == a {
			return ErrAddrGateway
		}
		return nil
	})
	if version == 0 && errors.Is(err, store.ErrSettingChanged) {
		return ErrAddrTaken
	}
	return err
}

// Release gives a reserved address back.
func (m *Manager) Release(ctx context.Context, a netip.Addr) error {
	return m.Remove(ctx, reservedPrefix+a.String())
}
