package tenant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Request is what a customer asks for in the portal, and what the staff
// decides in the console. Nothing starts from it alone. The only kind is
// to copy a server from another hoster over one of theirs.
type Request struct {
	ID       string `bson:"id"`
	Customer string `bson:"customer"` // SourceRef string
	Service  string `bson:"service"`  // the same: one of theirs
	Name     string `bson:"name"`     // of the service, on that day
	Account  string `bson:"account"`
	From     string `bson:"from"` // where the server is, without a secret
	Note     string `bson:"note,omitempty"`
	// Backup is the one to put back, by BackupID: then there is no Access.
	Backup string `bson:"backup,omitempty"`
	// Access opens the source, sealed with the key of the portal, context
	// AccessContext. It is erased as soon as the request is closed.
	Access    string     `bson:"access,omitempty"`
	State     string     `bson:"state"`
	Answer    string     `bson:"answer,omitempty"`
	CreatedAt time.Time  `bson:"created_at"`
	ClosedAt  *time.Time `bson:"closed_at,omitempty"`
	ClosedBy  string     `bson:"closed_by,omitempty"`
}

// States of a request. An expired one keeps RequestWaiting until the
// console erases its access.
const (
	RequestWaiting   = "waiting"
	RequestAccepted  = "accepted" // the copy has started
	RequestDone      = "done"     // and was kept
	RequestFailed    = "failed"   // and was undone
	RequestRefused   = "refused"
	RequestCancelled = "cancelled" // by the customer
	RequestExpired   = "expired"
)

const (
	// RequestTTL: the key of another hoster is not kept longer unanswered.
	RequestTTL         = 14 * 24 * time.Hour
	maxRequestsWaiting = 3  // per customer
	maxRequestsADay    = 10 // the same, whatever became of them
)

func (r Request) AccessContext() string { return "portal-request:" + r.ID }

// StateAt is the state to show.
func (r Request) StateAt(now time.Time) string {
	if r.State == RequestWaiting && now.Sub(r.CreatedAt) >= RequestTTL {
		return RequestExpired
	}
	return r.State
}

func (r Request) Waiting(now time.Time) bool { return r.StateAt(now) == RequestWaiting }

// Close gives the request its next state, without its access.
func (r Request) Close(state, by, answer string, now time.Time) Request {
	at := stamp(now)
	r.State, r.ClosedBy, r.Answer, r.ClosedAt, r.Access = state, by, answer, &at, ""
	return r
}

// CleanNote checks a text of several lines, "" allowed.
func CleanNote(raw string) (string, error) {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if utf8.RuneCountInString(raw) > 1000 {
		return "", errors.New("Message : 1000 caractères au plus")
	}
	return raw, nil
}

// ErrTooManyRequests is shown to the customer.
var ErrTooManyRequests = errors.New("Vous avez déjà plusieurs demandes en cours : attendez une réponse, ou annulez-en une")

// SendRequest keeps a new request, unless the customer has too many.
func SendRequest(ctx context.Context, st Store, r Request, now time.Time) error {
	list, err := st.RequestsOfCustomer(ctx, r.Customer)
	if err != nil {
		return err
	}
	waiting, today := 0, 0
	for _, x := range list {
		if x.Waiting(now) {
			waiting++
		}
		if now.Sub(x.CreatedAt) < 24*time.Hour {
			today++
		}
	}
	if waiting >= maxRequestsWaiting || today >= maxRequestsADay {
		return ErrTooManyRequests
	}
	r.State, r.CreatedAt = RequestWaiting, stamp(now)
	return st.CreateClientRequest(ctx, r)
}

// --- memory --------------------------------------------------------------------

func (m *MemoryStore) CreateClientRequest(_ context.Context, r Request) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = append(m.requests, r)
	return nil
}

func (m *MemoryStore) ClientRequest(_ context.Context, id string) (Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return find(m.requests, func(r Request) bool { return r.ID == id })
}

func (m *MemoryStore) RequestsOfCustomer(_ context.Context, customer string) ([]Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return filter(m.requests, func(r Request) bool { return r.Customer == customer }), nil
}

func (m *MemoryStore) ClientRequests(_ context.Context, limit int) ([]Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(m.requests)
	slices.Reverse(out)
	return out[:min(limit, len(out))], nil
}

func (m *MemoryStore) CloseClientRequest(_ context.Context, r Request, from string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return change(m.requests, func(x Request) bool { return x.ID == r.ID && x.State == from }, func(x *Request) { *x = r }) == nil, nil
}
