package portal

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/passkey"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// The installed application opens again with Face ID, a fingerprint or the
// code of the phone. Sessions stay as short as elsewhere: once one is over, the
// phone proves again that its owner is there. The scripts offer it in the
// application only; what counts for safety is checked here.

const (
	unlockPath    = "/connexion/appareil"
	passkeyPath   = appPath + "/deverrouillage"
	passkeyCookie = "cairn_deverrouillage" // account.passkey of this phone
	askedTTL      = 30 * time.Minute       // a sign-in page may stay open for a while
	freshFor      = 30 * time.Minute       // a sign-in this recent needs no other proof
	maxAsked      = 20000
)

// asked holds the challenges given to phones. Each serves once, for the
// purpose it was given for.
type asked struct {
	mu sync.Mutex
	m  map[string]question
}

type question struct {
	about string // the session that adds a passkey, or the passkey itself
	at    time.Time
}

func (a *asked) ask(about string, now time.Time) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.m == nil {
		a.m = map[string]question{}
	}
	for c, q := range a.m {
		if now.Sub(q.at) > askedTTL || len(a.m) >= maxAsked {
			delete(a.m, c)
		}
	}
	c := webkit.Token()
	a.m[c] = question{about, now}
	return c
}

func (a *asked) take(challenge, about string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	q, ok := a.m[challenge]
	delete(a.m, challenge)
	return ok && q.about == about && now.Sub(q.at) <= askedTTL
}

func (s *Server) site(r *http.Request) passkey.Site { return passkey.SiteOf(r.Host, s.secure(r)) }

// passkeyOf gives the passkey this phone keeps for an account, "" if none.
func passkeyOf(r *http.Request, account string) string {
	c, err := r.Cookie(passkeyCookie)
	if err != nil {
		return ""
	}
	who, id, _ := strings.Cut(c.Value, ".")
	if who != account {
		return ""
	}
	return id
}

// ownPasskey finds the account and the passkey of a phone nobody is signed in
// on. ok is false when it opens nothing any more.
func (s *Server) ownPasskey(r *http.Request, set tenant.Settings) (acc tenant.Account, p tenant.Passkey, ok bool, err error) {
	c, err := r.Cookie(passkeyCookie)
	if err != nil || !set.App {
		return acc, p, false, nil
	}
	who, id, _ := strings.Cut(c.Value, ".")
	acc, err = s.Store.ClientByID(r.Context(), who)
	if errors.Is(err, store.ErrNotFound) {
		return acc, p, false, nil
	}
	if err != nil {
		return acc, p, false, err
	}
	p, ok = acc.Passkey(id)
	return acc, p, ok && p.Opens(set, acc, s.Now()), nil
}

// unlock is what the sign-in page offers to a phone that has a passkey.
type unlock struct {
	Credential, Challenge string
	Auto                  bool // asked at once: they were on their way to a page
}

func (s *Server) unlockOf(r *http.Request, set tenant.Settings, auto bool) *unlock {
	_, p, ok, err := s.ownPasskey(r, set)
	if err != nil {
		s.Logf("portal: passkey: %v", err)
	}
	if !ok {
		return nil
	}
	return &unlock{p.Credential.ID, s.asked.ask(p.ID, s.Now()), auto}
}

// unlockOpen opens a session from the answer of the phone.
func (s *Server) unlockOpen(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	next := webkit.LocalPath(r.PostFormValue("next"))
	refuse := func(code int, text string) {
		s.bare(w, r, code, set, "login", barePage{Title: "Connexion", Next: next, Error: m(text), Unlock: s.unlockOf(r, set, false)})
	}
	if !s.logins.Allow(s.clientIP(r), s.Now()) {
		refuse(http.StatusTooManyRequests, "Trop de tentatives. Réessayez dans une minute.")
		return
	}
	acc, p, ok, err := s.ownPasskey(r, set)
	if err != nil {
		s.fail(w, r, set, err)
		return
	}
	if !ok {
		refuse(http.StatusUnauthorized, "Ce téléphone ne peut plus ouvrir l'application tout seul. Connectez-vous normalement une fois.")
		return
	}
	challenge := r.PostFormValue("challenge")
	if !s.asked.take(challenge, p.ID, s.Now()) {
		refuse(http.StatusUnauthorized, "La page est restée ouverte trop longtemps. Réessayez.")
		return
	}
	count, err := p.Verify(passkey.Signed{ID: r.PostFormValue("id"), ClientData: r.PostFormValue("client"), AuthData: r.PostFormValue("data"), Signature: r.PostFormValue("signature")}, challenge, s.site(r))
	if err != nil {
		s.Logf("portal: passkey of %s: %v", acc.ID, err)
		s.audit(r, acc.ID, "client.login", "client:"+acc.ID, store.StepFailed, "déverrouillage du téléphone refusé, ip "+s.clientIP(r))
		s.refused(r, set, acc, tenant.LoginPasskey)
		refuse(http.StatusUnauthorized, "Votre téléphone n'a pas pu confirmer que c'est vous. Réessayez, ou connectez-vous normalement.")
		return
	}
	p.Count, p.Used = count, s.Now().UTC().Truncate(time.Millisecond)
	if err := s.Store.UpdateClientPasskey(r.Context(), acc.ID, p); err != nil { // removed in the meantime included
		s.fail(w, r, set, err)
		return
	}
	s.startAs(w, r, acc, p.Provider, "", "déverrouillage du téléphone", tenant.LoginPasskey)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// --- in the page Application mobile ------------------------------------------------

type lockData struct {
	Offered   bool   // the way they signed in can be continued
	Here      string // id of the passkey of this phone, "" when it has none that works
	Challenge string
	User      string // name of the key for the phone: random, so that phones sharing their keys keep one each
	Password  bool   // to type, since the sign-in is not recent
	Again     *tenant.Provider
	Devices   []lockRow
}

type lockRow struct {
	tenant.Passkey
	Here, Closed bool // Closed: a normal sign-in is due there
}

// fresh reports whether a visitor has proved lately who they are, other than
// by the phone.
func (s *Server) fresh(v *visit) bool {
	return v.sess.how != "" && v.sess.how != tenant.LoginPasskey && s.Now().Sub(v.sess.created) < freshFor
}

func (s *Server) lockData(r *http.Request, v *visit) lockData {
	d := lockData{Offered: v.set.Unlocks(v.sess.provider)}
	here := passkeyOf(r, v.acc.ID)
	for _, p := range v.acc.Passkeys {
		row := lockRow{p, p.ID == here, !p.Opens(v.set, v.acc, s.Now())}
		if row.Here && !row.Closed {
			d.Here = p.ID
		}
		d.Devices = append(d.Devices, row)
	}
	if !d.Offered || d.Here != "" {
		return d
	}
	if !s.fresh(v) {
		if d.Password = v.acc.PasswordHash != ""; !d.Password {
			if p, ok := v.set.ProviderByKey(v.sess.provider); ok {
				d.Again = &p
				return d
			}
		}
	}
	d.Challenge, d.User = s.asked.ask(v.sess.id, s.Now()), webkit.Token()
	return d
}

func (s *Server) passkeyAdd(w http.ResponseWriter, r *http.Request, v *visit) {
	if !v.set.App || !v.set.Unlocks(v.sess.provider) {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	refuse := func(text string) { s.redirect(w, r, v, appPath, &flash{Tone: "bad", Text: m(text)}) }
	if !s.fresh(v) {
		if v.acc.PasswordHash == "" {
			refuse("Confirmez d'abord que c'est vous, en vous connectant de nouveau.")
			return
		}
		if problem := s.confirm(r, v); problem != "" {
			refuse(problem)
			return
		}
	}
	challenge := r.PostFormValue("challenge")
	if !s.asked.take(challenge, v.sess.id, s.Now()) {
		refuse("La page est restée ouverte trop longtemps. Réessayez.")
		return
	}
	key, err := passkey.Accept(passkey.Created{ClientData: r.PostFormValue("client"), AuthData: r.PostFormValue("data")}, challenge, s.site(r))
	if err != nil {
		s.Logf("portal: passkey of %s: %v", v.acc.ID, err)
		refuse("Votre téléphone a donné une réponse que nous ne comprenons pas. Rien n'a été activé.")
		return
	}
	now := s.Now().UTC().Truncate(time.Millisecond)
	p := tenant.Passkey{ID: tenant.NewID(), Credential: key, Name: cmp.Or(tenant.Device(r.UserAgent()), "?"), Stamp: v.acc.Stamp(), Provider: v.sess.provider, Since: now, Proven: now}
	old := passkeyOf(r, v.acc.ID)
	err = s.audited(r, v.acc.ID, "client.passkey", "client:"+v.acc.ID, "ajout sur "+p.Name, func(ctx context.Context) error {
		if old != "" {
			if err := s.Store.RemoveClientPasskey(ctx, v.acc.ID, old); err != nil {
				return err
			}
		}
		return s.Store.AddClientPasskey(ctx, v.acc.ID, p)
	})
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	http.SetCookie(w, s.cookie(r, passkeyCookie, v.acc.ID+"."+p.ID, deviceTTL))
	s.after(w, r, v, appPath, m("C'est activé. La prochaine fois, votre téléphone ouvrira l'application sans mot de passe."), nil)
}

func (s *Server) passkeyRemove(w http.ResponseWriter, r *http.Request, v *visit) {
	p, ok := v.acc.Passkey(r.PostFormValue("passkey"))
	if !ok {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	err := s.audited(r, v.acc.ID, "client.passkey", "client:"+v.acc.ID, "retrait de "+p.Name, func(ctx context.Context) error {
		return s.Store.RemoveClientPasskey(ctx, v.acc.ID, p.ID)
	})
	s.after(w, r, v, appPath, m("Cet appareil n'ouvrira plus l'application tout seul."), err)
}

// provePasskey: a normal sign-in on a phone renews its passkey.
func (s *Server) provePasskey(r *http.Request, a tenant.Account, provider string) {
	p, ok := a.Passkey(passkeyOf(r, a.ID))
	if !ok {
		return
	}
	p.Stamp, p.Provider, p.Proven = a.Stamp(), provider, s.Now().UTC().Truncate(time.Millisecond)
	ctx, cancel := detached(r)
	defer cancel()
	if err := s.Store.UpdateClientPasskey(ctx, a.ID, p); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.Logf("portal: passkey: %v", err)
	}
}

// keepPasskey goes with restamp: the passkey of this phone follows, the others
// are removed.
func (s *Server) keepPasskey(r *http.Request, v *visit) {
	ctx, cancel := detached(r)
	defer cancel()
	here := passkeyOf(r, v.acc.ID)
	err := s.dropPasskeys(ctx, v.acc, here)
	if p, ok := v.acc.Passkey(here); ok {
		p.Stamp = v.acc.Stamp()
		err = errors.Join(err, s.Store.UpdateClientPasskey(ctx, v.acc.ID, p))
	}
	if err != nil {
		s.Logf("portal: passkey: %v", err)
	}
}

// dropPasskeys removes those of an account, but one.
func (s *Server) dropPasskeys(ctx context.Context, a tenant.Account, but string) error {
	var failed error
	for _, p := range a.Passkeys {
		if p.ID != but {
			failed = errors.Join(failed, s.Store.RemoveClientPasskey(ctx, a.ID, p.ID))
		}
	}
	return failed
}
