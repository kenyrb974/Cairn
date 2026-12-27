package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/store"
)

// session is a member of the team signed in.
type session struct {
	id    string
	user  string
	csrf  string
	stamp string // a password or second factor change ends the session
}

// sessionSeenEvery is how often a visit is written down.
const sessionSeenEvery = time.Minute

// sessions are in the store, so that a restart or another Cairn signs
// nobody out, and that a session closed on one is closed on all. What may
// hold a secret stays in the memory of the Cairn that made it.
type sessions struct {
	store store.ConsoleSessionStore

	mu    sync.Mutex
	aside map[string]*aside
}

type aside struct {
	at    time.Time
	flash *flash
	// pendingTOTP is the secret shown while the account turns on
	// two-factor login, until a first code confirms it.
	pendingTOTP string
}

func hashOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// csrfOf is known to whoever has the cookie: there is nothing to keep.
func csrfOf(id string) string { return hashOf("csrf|" + id) }

// stampOf hides the password hash that is in the stamp of an account.
func stampOf(u store.User) string { return hashOf("stamp|" + u.SessionStamp()) }

func sessionEnd(created, seen time.Time) time.Time {
	idle, last := seen.Add(sessionIdle), created.Add(sessionMax)
	if idle.Before(last) {
		return idle
	}
	return last
}

func (ss *sessions) create(ctx context.Context, u store.User, from proof, now time.Time) (*session, error) {
	s := &session{id: randomToken(), user: u.Name, stamp: stampOf(u)}
	s.csrf = csrfOf(s.id)
	at := now.UTC().Truncate(time.Millisecond)
	return s, ss.store.CreateConsoleSession(ctx, store.ConsoleSession{Hash: hashOf(s.id), User: s.user, Stamp: s.stamp,
		Issuer: from.issuer, Subject: from.subject, ProviderSession: from.session, Created: at, Seen: at, Expires: sessionEnd(at, at)})
}

// get returns nil when the session is over. An error says nothing about it.
func (ss *sessions) get(ctx context.Context, id string, now time.Time) (*session, error) {
	if ss.store == nil || id == "" {
		return nil, nil
	}
	x, err := ss.store.ConsoleSession(ctx, hashOf(id))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if now.After(sessionEnd(x.Created, x.Seen)) {
		return nil, ss.drop(ctx, id)
	}
	if now.Sub(x.Seen) >= sessionSeenEvery {
		at := now.UTC().Truncate(time.Millisecond)
		if err := ss.store.ConsoleSessionSeen(ctx, x.Hash, at, sessionEnd(x.Created, at)); errors.Is(err, store.ErrNotFound) {
			return nil, nil // closed meanwhile
		} else if err != nil {
			return nil, err
		}
	}
	return &session{id: id, user: x.User, csrf: csrfOf(id), stamp: x.Stamp}, nil
}

func (ss *sessions) drop(ctx context.Context, id string) error {
	ss.mu.Lock()
	delete(ss.aside, id)
	ss.mu.Unlock()
	return ss.store.EndConsoleSession(ctx, hashOf(id))
}

// dropUser ends every session of an account (disabled, password changed).
func (ss *sessions) dropUser(ctx context.Context, name string) error {
	return ss.store.EndConsoleSessionsOf(ctx, name)
}

// endFrom ends the sessions that a provider opened and that which names.
func (ss *sessions) endFrom(ctx context.Context, issuer string, which func(proof) bool) error {
	list, err := ss.store.ConsoleSessionsFrom(ctx, issuer)
	for _, x := range list {
		if which(proof{x.Issuer, x.Subject, x.ProviderSession}) {
			err = errors.Join(err, ss.store.EndConsoleSession(ctx, x.Hash))
		}
	}
	return err
}

// dropIssuer ends the sessions a provider opened.
func (ss *sessions) dropIssuer(ctx context.Context, issuer string) error {
	return ss.endFrom(ctx, issuer, func(proof) bool { return true })
}

// end closes the sessions a provider signs out.
func (ss *sessions) end(ctx context.Context, issuer string, l oidc.Logout) error {
	return ss.endFrom(ctx, issuer, func(p proof) bool { return p.ended(issuer, l) })
}

// --- in memory ------------------------------------------------------------------

// change edits what is kept beside a session.
func (ss *sessions) change(id string, f func(*aside)) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	now := time.Now()
	for k, a := range ss.aside {
		if now.Sub(a.at) > sessionMax {
			delete(ss.aside, k)
		}
	}
	a := ss.aside[id]
	if a == nil {
		a = &aside{}
	}
	f(a)
	if a.flash == nil && a.pendingTOTP == "" {
		delete(ss.aside, id)
		return
	}
	if ss.aside == nil {
		ss.aside = map[string]*aside{}
	}
	a.at = now
	ss.aside[id] = a
}

func (ss *sessions) setFlash(id string, f *flash) { ss.change(id, func(a *aside) { a.flash = f }) }

func (ss *sessions) takeFlash(id string) (f *flash) {
	ss.change(id, func(a *aside) { f, a.flash = a.flash, nil })
	return f
}

func (ss *sessions) setPendingTOTP(id, secret string) {
	ss.change(id, func(a *aside) { a.pendingTOTP = secret })
}

func (ss *sessions) pendingTOTP(id string) (secret string) {
	ss.change(id, func(a *aside) { secret = a.pendingTOTP })
	return secret
}
