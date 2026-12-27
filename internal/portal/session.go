package portal

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webkit"
)

type session struct {
	id, account, csrf string
	stamp             string
	access            string // the customer being looked at, when there are several
	provider          string // Provider.Key of the external sign-in that opened it, "" for a password
	providerSession   string // its id there, when the provider gives one
	how               string // tenant.LoginPassword...; "" for an older one
	ip, device        string // kept with Settings.Security only
	created, seen     time.Time
}

func (s *session) checks(csrf string) bool {
	return subtle.ConstantTimeCompare([]byte(csrf), []byte(s.csrf)) == 1
}

// linkKey proves that a sign-in to link was asked from Mon compte. It is
// not the CSRF token itself, since it travels in an address.
func (s *session) linkKey(provider string) string {
	return tenant.Hash("link|" + provider + "|" + s.csrf)
}

func (s *session) ended(now time.Time) bool { return !now.Before(s.expires()) }

func (s *session) expires() time.Time {
	idle, last := s.seen.Add(sessionIdle), s.created.Add(sessionMax)
	if idle.Before(last) {
		return idle
	}
	return last
}

// csrfOf: known to whoever has the cookie, so there is nothing to keep.
func csrfOf(id string) string { return tenant.Hash("csrf|" + id) }

func (s *session) record() tenant.Session {
	return tenant.Session{Hash: tenant.Hash(s.id), Account: s.account, Stamp: s.stamp, Access: s.access, Provider: s.provider, ProviderSession: s.providerSession, How: s.how, IP: s.ip, Device: s.device,
		Created: s.created.UTC(), Seen: s.seen.UTC(), Expires: s.expires().UTC()}
}

func opened(id string, r tenant.Session) *session {
	return &session{id: id, account: r.Account, csrf: csrfOf(id), stamp: r.Stamp, access: r.Access, provider: r.Provider, providerSession: r.ProviderSession, how: r.How, ip: r.IP, device: r.Device, created: r.Created, seen: r.Seen}
}

// seenEvery: how often a visit is written down.
const seenEvery = time.Minute

// sessions are kept in the store, so that a restart signs nobody out. One
// that the store could not keep stays in memory, and only there.
type sessions struct {
	store tenant.Store
	logf  func(format string, args ...any)

	mu      sync.Mutex
	m       map[string]*session
	flashes map[string]lateFlash // by session; they may hold a secret, so never in the store
	warned  bool
}

type lateFlash struct {
	*flash
	at time.Time
}

// create never fails: at worst the session is lost at the next restart.
func (ss *sessions) create(ctx context.Context, a tenant.Account, provider, providerSession, how string, from tenant.Login, now time.Time) *session {
	id := webkit.Token()
	s := &session{id: id, account: a.ID, csrf: csrfOf(id), stamp: a.Stamp(), provider: provider, providerSession: providerSession, how: how, ip: from.IP, device: from.Device, created: now, seen: now}
	err := ss.store.CreateClientSession(ctx, s.record())
	if err == nil {
		return s
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !errors.Is(err, tenant.ErrNoSessions) {
		ss.logf("portal: session kept in memory: %v", err)
	} else if !ss.warned {
		ss.warned = true
		ss.logf("portal: sessions are kept in memory, a restart signs customers out: run deploy/mongo-portal.js again")
	}
	if ss.m == nil {
		ss.m = map[string]*session{}
	}
	for id, s := range ss.m {
		if s.ended(now) {
			delete(ss.m, id)
		}
	}
	c := *s
	ss.m[id] = &c
	return s
}

// inMemory returns a copy of a session the store does not have, after f.
func (ss *sessions) inMemory(id string, f func(*session)) *session {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	s, ok := ss.m[id]
	if !ok {
		return nil
	}
	f(s)
	c := *s
	return &c
}

// get returns a copy, nil when the session is over.
func (ss *sessions) get(ctx context.Context, id string, now time.Time) (*session, error) {
	s := ss.inMemory(id, func(s *session) {
		if !s.ended(now) {
			s.seen = now
		}
	})
	if s != nil {
		if s.ended(now) {
			return nil, ss.drop(ctx, id)
		}
		return s, nil
	}
	r, err := ss.store.ClientSession(ctx, tenant.Hash(id))
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, tenant.ErrNoSessions) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s = opened(id, r)
	if s.ended(now) {
		return nil, nil // the database deletes it
	}
	if now.Sub(s.seen) >= seenEvery {
		s.seen = now
		if err := ss.store.UpdateClientSession(ctx, s.record()); errors.Is(err, store.ErrNotFound) {
			return nil, nil // signed out in the meantime
		} else if err != nil {
			ss.logf("portal: session: %v", err)
		}
	}
	return s, nil
}

func (ss *sessions) change(ctx context.Context, id string, f func(*session)) error {
	if ss.inMemory(id, f) != nil {
		return nil
	}
	r, err := ss.store.ClientSession(ctx, tenant.Hash(id))
	if err != nil {
		return err
	}
	s := opened(id, r)
	f(s)
	return ss.store.UpdateClientSession(ctx, s.record())
}

func (ss *sessions) drop(ctx context.Context, id string) error {
	ss.mu.Lock()
	_, ok := ss.m[id]
	delete(ss.m, id)
	delete(ss.flashes, id)
	ss.mu.Unlock()
	if ok {
		return nil
	}
	if err := ss.store.DeleteClientSession(ctx, tenant.Hash(id)); !errors.Is(err, tenant.ErrNoSessions) {
		return err
	}
	return nil
}

// end closes the sessions a provider signs out.
func (ss *sessions) end(ctx context.Context, e tenant.SessionEnd) error {
	ss.mu.Lock()
	for id, s := range ss.m {
		if e.Ends(s.record()) {
			delete(ss.m, id)
			delete(ss.flashes, id)
		}
	}
	ss.mu.Unlock()
	if err := ss.store.EndClientSessions(ctx, e); !errors.Is(err, tenant.ErrNoSessions) {
		return err
	}
	return nil
}

func (ss *sessions) setFlash(id string, f *flash, now time.Time) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.flashes == nil {
		ss.flashes = map[string]lateFlash{}
	}
	for id, f := range ss.flashes {
		if now.Sub(f.at) > sessionIdle {
			delete(ss.flashes, id)
		}
	}
	ss.flashes[id] = lateFlash{f, now}
}

func (ss *sessions) takeFlash(id string) *flash {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	f := ss.flashes[id].flash
	delete(ss.flashes, id)
	return f
}

// detached: what a visitor asked is finished even when they leave.
func detached(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
}

// keep changes a session after a change that is done already: a failure
// is only worth a line in the log.
func (s *Server) keep(r *http.Request, id string, f func(*session)) {
	ctx, cancel := detached(r)
	defer cancel()
	if err := s.sessions.change(ctx, id, f); err != nil {
		s.Logf("portal: session: %v", err)
	}
}

// forget ends a session that opens nothing any more.
func (s *Server) forget(r *http.Request, id string) {
	ctx, cancel := detached(r)
	defer cancel()
	if err := s.sessions.drop(ctx, id); err != nil {
		s.Logf("portal: session: %v", err)
	}
}
