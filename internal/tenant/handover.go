package tenant

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// Handover is a service that its customer gives to another one. Both agree
// in the portal, each from their own account, then the staff applies it by
// hand in the billing system and the panel: Cairn changes nothing there.
// The service stays with the giver until then.
type Handover struct {
	ID       string `bson:"id"`
	Hash     string `bson:"hash"`    // of the secret of the link
	Service  string `bson:"service"` // SourceRef string
	Name     string `bson:"name"`    // of the service, on that day
	From     string `bson:"from"`    // customer who gives, SourceRef string
	Access   string `bson:"access"`  // of the giver, checked again when the other accepts
	FromBy   string `bson:"from_by"` // account
	FromName string `bson:"from_name"`

	// Known once the other one has accepted.
	To      string `bson:"to,omitempty"` // customer who receives
	ToBy    string `bson:"to_by,omitempty"`
	ToName  string `bson:"to_name,omitempty"`
	ToEmail string `bson:"to_email,omitempty"`

	State       string     `bson:"state"`
	Answer      string     `bson:"answer,omitempty"` // of the staff, shown to both
	CreatedAt   time.Time  `bson:"created_at"`
	AcceptedAt  *time.Time `bson:"accepted_at,omitempty"`
	ConfirmedAt *time.Time `bson:"confirmed_at,omitempty"`
	ClosedAt    *time.Time `bson:"closed_at,omitempty"`
	ClosedBy    string     `bson:"closed_by,omitempty"`
}

// States of a handover, in order. An expired one keeps its state in the
// store: StateAt says what to show.
const (
	HandoverOffered   = "offered"   // the link waits for someone
	HandoverAccepted  = "accepted"  // the giver must say it is the right person
	HandoverConfirmed = "confirmed" // both agreed: the staff's turn
	HandoverDone      = "done"
	HandoverRefused   = "refused"   // by the staff
	HandoverCancelled = "cancelled" // by either customer
	HandoverExpired   = "expired"
)

const (
	// HandoverTTL is how long both customers have to agree. The staff has no
	// limit.
	HandoverTTL       = 14 * 24 * time.Hour
	maxHandoversOpen  = 5  // per giver
	maxHandoversToday = 10 // the same, whatever became of them
)

// Shown to the customer.
var (
	ErrTooManyHandovers = errors.New("Vous avez déjà plusieurs cessions en cours : terminez-en une, ou annulez-la")
	ErrHandoverOpen     = errors.New("Une cession est déjà en cours pour ce service")
	ErrNotGivable       = errors.New("Choisissez un de vos services")
	ErrHandoverUnpaid   = errors.New("Ce service est suspendu ou son échéance est passée : régularisez-le avant de le céder")
	ErrHandoverYoung    = errors.New("Ce service est trop récent pour être cédé")
)

// MayGive says why a service cannot be given now, nil when it can. A
// service without a known date of creation is not refused for its age: the
// staff sees it before it is applied.
func (s Settings) MayGive(sv Service, now time.Time) error {
	switch {
	case sv.Status != core.StatusActive && sv.Status != core.StatusSuspended:
		return ErrNotGivable
	case s.HandoverPaid && (sv.Status == core.StatusSuspended || !sv.Due.IsZero() && sv.Due.Before(now)):
		return ErrHandoverUnpaid
	case s.HandoverDays > 0 && !sv.since.IsZero() && now.Before(sv.since.AddDate(0, 0, s.HandoverDays)):
		return ErrHandoverYoung
	}
	return nil
}

// StateAt is the state to show and to rely on.
func (h Handover) StateAt(now time.Time) string {
	if (h.State == HandoverOffered || h.State == HandoverAccepted) && now.Sub(h.CreatedAt) >= HandoverTTL {
		return HandoverExpired
	}
	return h.State
}

// Open reports whether something may still come of it.
func (h Handover) Open(now time.Time) bool {
	switch h.StateAt(now) {
	case HandoverOffered, HandoverAccepted, HandoverConfirmed:
		return true
	}
	return false
}

func (h Handover) ExpiresAt() time.Time { return h.CreatedAt.Add(HandoverTTL) }

// Accept names who receives the service.
func (h Handover) Accept(a Access, acc Account, now time.Time) Handover {
	at := stamp(now)
	h.State, h.AcceptedAt = HandoverAccepted, &at
	h.To, h.ToBy, h.ToName, h.ToEmail = a.Customer, acc.ID, acc.Name, acc.Email
	return h
}

func (h Handover) Confirm(now time.Time) Handover {
	at := stamp(now)
	h.State, h.ConfirmedAt = HandoverConfirmed, &at
	return h
}

func (h Handover) Close(state, by, answer string, now time.Time) Handover {
	at := stamp(now)
	h.State, h.ClosedBy, h.Answer, h.ClosedAt = state, by, answer, &at
	return h
}

// Offer keeps a new handover and returns the secret of its link, which is
// not kept.
func Offer(ctx context.Context, st Store, h Handover, now time.Time) (string, error) {
	list, err := st.HandoversOfCustomer(ctx, h.From)
	if err != nil {
		return "", err
	}
	open, today := 0, 0
	for _, x := range list {
		if x.From != h.From {
			continue
		}
		if x.Open(now) {
			if x.Service == h.Service {
				return "", ErrHandoverOpen
			}
			open++
		}
		if now.Sub(x.CreatedAt) < 24*time.Hour {
			today++
		}
	}
	if open >= maxHandoversOpen || today >= maxHandoversToday {
		return "", ErrTooManyHandovers
	}
	link := webkit.Token()
	h.ID, h.Hash, h.State, h.CreatedAt = NewID(), Hash(link), HandoverOffered, stamp(now)
	return link, st.CreateHandover(ctx, h)
}

// --- memory --------------------------------------------------------------------

func (m *MemoryStore) CreateHandover(_ context.Context, h Handover) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.handovers = append(m.handovers, h)
	return nil
}

func (m *MemoryStore) Handover(_ context.Context, id string) (Handover, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.handovers, func(h Handover) bool { return h.ID == id })
}

func (m *MemoryStore) HandoverByHash(_ context.Context, hash string) (Handover, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.handovers, func(h Handover) bool { return h.Hash == hash })
}

func (m *MemoryStore) HandoversOfCustomer(_ context.Context, customer string) ([]Handover, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.handovers, func(h Handover) bool { return h.From == customer || h.To == customer }), nil
}

func (m *MemoryStore) Handovers(_ context.Context, limit int) ([]Handover, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(m.handovers)
	slices.Reverse(out)
	return out[:min(limit, len(out))], nil
}

func (m *MemoryStore) MoveHandover(_ context.Context, h Handover, from string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return change(m.handovers, func(x Handover) bool { return x.ID == h.ID && x.State == from }, func(x *Handover) { *x = h }) == nil, nil
}
