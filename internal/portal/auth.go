package portal

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/webkit"
)

const (
	sessionCookie = "cairn_client" // not the console's: both may share a host name
	flowCookie    = "cairn_client_flow"
	sessionIdle   = 2 * time.Hour
	sessionMax    = 12 * time.Hour
	flowTTL       = 10 * time.Minute
	maxFlows      = 20000 // anyone can start one
)

// signedIn finds the session of a request and reads its account again.
// Nil without an open session. A session opened by an external sign-in
// ends when this sign-in is unlinked, or its provider removed.
func (s *Server) signedIn(r *http.Request, set tenant.Settings) (*session, tenant.Account, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, tenant.Account{}, nil
	}
	sess, err := s.sessions.get(r.Context(), c.Value, s.Now())
	if sess == nil || err != nil {
		return nil, tenant.Account{}, err
	}
	acc, err := s.Store.ClientByID(r.Context(), sess.account)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, tenant.Account{}, err
	}
	if err != nil || subtle.ConstantTimeCompare([]byte(acc.Stamp()), []byte(sess.stamp)) != 1 ||
		sess.provider != "" && !stillVouched(set, acc, sess.provider, sess.created, s.Now()) {
		s.forget(r, sess.id)
		return nil, tenant.Account{}, nil
	}
	return sess, acc, nil
}

func (s *Server) cookie(r *http.Request, name, value string, age time.Duration) *http.Cookie {
	c := &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: s.secure(r), MaxAge: int(age.Seconds()),
		// Lax: the visitor comes back from another site after an external
		// sign-in. Forms check the origin and a token besides.
		SameSite: http.SameSiteLaxMode}
	if value == "" {
		c.MaxAge = -1
	}
	return c
}

const byPassword = "mot de passe" // as the audit log says it

// start opens a session, always a new one. by is the external sign-in that
// proved who it is, nil for a password.
func (s *Server) start(w http.ResponseWriter, r *http.Request, a tenant.Account, by *tenant.Provider, providerSession string) *session {
	how, key, kind := byPassword, "", tenant.LoginPassword
	if by != nil {
		how, key, kind = "connexion "+by.ID, by.Key(), tenant.LoginExternal
	}
	return s.startAs(w, r, a, key, providerSession, how, kind)
}

func (s *Server) startAs(w http.ResponseWriter, r *http.Request, a tenant.Account, key, providerSession, how, kind string) *session {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.forget(r, c.Value)
	}
	var from tenant.Login
	set, err := s.Store.PortalSettings(r.Context())
	if err != nil {
		s.Logf("portal: sign-in not kept: %v", err)
	} else if set.Security {
		from = s.loginOf(r, kind, key)
		s.remember(r, set, a, from)
	}
	sess := s.sessions.create(r.Context(), a, key, providerSession, kind, from, s.Now())
	http.SetCookie(w, s.cookie(r, sessionCookie, sess.id, sessionMax))
	if err == nil && kind != tenant.LoginPasskey {
		s.provePasskey(r, a, key)
	}
	s.audit(r, a.ID, "client.login", "client:"+a.ID, store.StepDone, how+", ip "+s.clientIP(r))
	return sess
}

func toLogin(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/connexion?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	next := webkit.LocalPath(r.URL.Query().Get("next"))
	sess, _, err := s.signedIn(r, set)
	if err != nil {
		s.fail(w, r, set, err)
		return
	}
	if sess != nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	s.bare(w, r, http.StatusOK, set, "login", barePage{Title: "Connexion", Next: next, Unlock: s.unlockOf(r, set, r.URL.Query().Has("next"))})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	p := barePage{Title: "Connexion", Next: webkit.LocalPath(r.PostFormValue("next")), Email: strings.ToLower(strings.TrimSpace(r.PostFormValue("email")))}
	refuse := func(code int, text string) {
		p.Error = m(text)
		s.bare(w, r, code, set, "login", p)
	}
	if !s.logins.Allow(s.clientIP(r), s.Now()) || !s.targets.Allow(tenant.Hash(p.Email), s.Now()) {
		refuse(http.StatusTooManyRequests, "Trop de tentatives. Réessayez dans une minute.")
		return
	}
	acc, err := s.Store.ClientByEmail(r.Context(), p.Email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, set, err)
		return
	}
	known := err == nil
	if !s.password(r.Context(), acc, r.PostFormValue("password")) {
		if known { // unknown addresses would let anyone fill the log
			s.audit(r, acc.ID, "client.login", "client:"+acc.ID, store.StepFailed, "ip "+s.clientIP(r))
			s.refused(r, set, acc, tenant.LoginPassword)
		}
		refuse(http.StatusUnauthorized, "Adresse ou mot de passe incorrect.")
		return
	}
	if acc.HasTOTP() {
		s.bare(w, r, http.StatusOK, set, "code", barePage{Title: "Double authentification", Challenge: s.factors.ask(acc, p.Next, s.Now())})
		return
	}
	s.start(w, r, acc, nil, "")
	http.Redirect(w, r, p.Next, http.StatusSeeOther)
}

// password checks a password. It costs the same without an account, or
// for one that only signs in elsewhere.
func (s *Server) password(ctx context.Context, a tenant.Account, password string) bool {
	select {
	case s.hashing <- struct{}{}:
		defer func() { <-s.hashing }()
	case <-ctx.Done():
		return false
	}
	if a.PasswordHash == "" {
		store.CheckPassword(store.DummyHash(), password)
		return false
	}
	return store.CheckPassword(a.PasswordHash, password)
}

// newPassword checks and hashes a password typed twice.
func (s *Server) newPassword(r *http.Request) (string, error) {
	p := r.PostFormValue("new")
	if n := utf8.RuneCountInString(p); n < store.MinPasswordLen || len(p) > 1024 {
		return "", errors.New("Mot de passe : 12 caractères au moins")
	}
	if p != r.PostFormValue("again") {
		return "", errors.New("Les deux mots de passe sont différents")
	}
	select {
	case s.hashing <- struct{}{}:
		defer func() { <-s.hashing }()
	case <-r.Context().Done():
		return "", r.Context().Err()
	}
	return store.HashPassword(p)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		sess, err := s.sessions.get(r.Context(), c.Value, s.Now())
		if err != nil {
			s.fail(w, r, set, err)
			return
		}
		if sess != nil {
			if !sess.checks(r.PostFormValue("csrf")) {
				s.message(w, r, set, http.StatusForbidden, "Formulaire expiré", "Rechargez la page, puis recommencez.")
				return
			}
			if err := s.leaveDevice(r, sess.account); err != nil {
				s.fail(w, r, set, err)
				return
			}
			// Told as done only when it is: the session must not outlive it.
			if err := s.sessions.drop(r.Context(), sess.id); err != nil {
				s.fail(w, r, set, err)
				return
			}
		}
	}
	http.SetCookie(w, s.cookie(r, sessionCookie, "", 0))
	http.Redirect(w, r, "/connexion", http.StatusSeeOther)
}

// --- invitations ------------------------------------------------------------------

// invited finds the invitation of the link, or answers.
func (s *Server) invited(w http.ResponseWriter, r *http.Request, set tenant.Settings, secret string) (tenant.Invite, bool) {
	i, err := tenant.OpenInvite(r.Context(), s.Store, secret, s.Now())
	if errors.Is(err, store.ErrNotFound) {
		s.message(w, r, set, http.StatusNotFound, "Invitation introuvable", "Ce lien a déjà servi, a expiré ou a été annulé. Demandez-en un nouveau.")
		return i, false
	}
	if err != nil {
		s.fail(w, r, set, err)
		return i, false
	}
	return i, true
}

func (s *Server) invitePage(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	if i, ok := s.invited(w, r, set, r.PathValue("secret")); ok {
		s.showInvite(w, r, http.StatusOK, set, i, nil)
	}
}

func (s *Server) showInvite(w http.ResponseWriter, r *http.Request, code int, set tenant.Settings, i tenant.Invite, problem error) {
	sess, acc, err := s.signedIn(r, set)
	if err != nil {
		s.fail(w, r, set, err)
		return
	}
	p := barePage{Title: "Invitation", Email: i.Email, Invite: r.PathValue("secret"), Next: r.URL.Path, Name: r.PostFormValue("name")}
	if problem != nil {
		p.Error = m(problem.Error())
	}
	if sess != nil {
		p.CSRF = sess.csrf
		if acc.Email != i.Email && problem == nil {
			p.Error = m("Cette invitation est destinée à une autre adresse")
		}
	} else if _, err := s.Store.ClientByEmail(r.Context(), i.Email); err == nil {
		p.Exists = true
	} else if !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, set, err)
		return
	}
	s.bare(w, r, code, set, "invite", p)
}

func (s *Server) inviteAccept(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	i, ok := s.invited(w, r, set, r.PathValue("secret"))
	if !ok {
		return
	}
	sess, acc, err := s.signedIn(r, set)
	if err != nil {
		s.fail(w, r, set, err)
		return
	}
	if sess != nil {
		if !sess.checks(r.PostFormValue("csrf")) {
			s.message(w, r, set, http.StatusForbidden, "Formulaire expiré", "Rechargez la page, puis recommencez.")
			return
		}
		s.accept(w, r, set, i, acc, sess)
		return
	}
	// Each try hashes a password.
	if !s.logins.Allow(s.clientIP(r), s.Now()) {
		s.showInvite(w, r, http.StatusTooManyRequests, set, i, errors.New("Trop de tentatives. Réessayez dans une minute."))
		return
	}
	name, err := tenant.CleanName(r.PostFormValue("name"))
	var hash string
	if err == nil {
		hash, err = s.newPassword(r)
	}
	if err != nil {
		s.showInvite(w, r, http.StatusUnprocessableEntity, set, i, err)
		return
	}
	s.join(w, r, set, i, name, hash, nil, nil, "")
}

func (s *Server) accept(w http.ResponseWriter, r *http.Request, set tenant.Settings, i tenant.Invite, acc tenant.Account, sess *session) {
	var a tenant.Access
	err := s.audited(r, acc.ID, "client.join", i.Customer, "invitation "+i.ID, func(ctx context.Context) (err error) {
		a, err = tenant.Accept(ctx, s.Store, i, acc, s.Now())
		return err
	})
	if err != nil {
		s.refuseInvite(w, r, set, i, err)
		return
	}
	s.record(r, set, tenant.Event{Customer: i.Customer, Account: acc.ID, Kind: tenant.EventJoin})
	s.keep(r, sess.id, func(x *session) { x.access = a.ID })
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) join(w http.ResponseWriter, r *http.Request, set tenant.Settings, i tenant.Invite, name, hash string, ids []tenant.Identity, by *tenant.Provider, providerSession string) {
	var acc tenant.Account
	err := s.audited(r, "invitation:"+i.ID, "client.join", i.Customer, "invitation "+i.ID, func(ctx context.Context) (err error) {
		acc, _, err = tenant.Join(ctx, s.Store, i, name, hash, ids, s.Now())
		return err
	})
	if err != nil {
		s.refuseInvite(w, r, set, i, err)
		return
	}
	s.record(r, set, tenant.Event{Customer: i.Customer, Account: acc.ID, Kind: tenant.EventJoin})
	s.start(w, r, acc, by, providerSession)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// refuseInvite shows our own refusals; anything else is a failure whose
// detail stays in the log.
func (s *Server) refuseInvite(w http.ResponseWriter, r *http.Request, set tenant.Settings, i tenant.Invite, err error) {
	if known(err) {
		s.showInvite(w, r, http.StatusConflict, set, i, err)
		return
	}
	s.fail(w, r, set, err)
}

// known: an error written for the visitor, which has its translation.
func known(err error) bool {
	_, ok := english[err.Error()]
	return ok
}

// --- external sign-in --------------------------------------------------------------

// flow is a visitor gone to sign in at a provider.
type flow struct {
	provider, nonce, verifier string
	next                      string
	invite                    string  // secret of the invitation being accepted
	link                      string  // session linking its account
	ticket                    *ticket // given to the hoster's site, see site.go
	session                   string  // id of the session at the provider, once back
	created                   time.Time
}

type flows struct {
	mu sync.Mutex
	m  map[string]flow // by state
}

func (fs *flows) put(state string, f flow) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.m == nil {
		fs.m = map[string]flow{}
	}
	for k, x := range fs.m {
		if f.created.Sub(x.created) > flowTTL {
			delete(fs.m, k)
		}
	}
	for k := range fs.m {
		if len(fs.m) < maxFlows {
			break
		}
		delete(fs.m, k)
	}
	fs.m[state] = f
}

// take gives a flow once.
func (fs *flows) take(state string, now time.Time) (flow, bool) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	f, ok := fs.m[state]
	delete(fs.m, state)
	return f, ok && now.Sub(f.created) <= flowTTL
}

func (s *Server) oidcConfig(set tenant.Settings, p tenant.Provider) (oidc.Config, error) {
	if s.Box == nil {
		return oidc.Config{}, errors.New("no key to open the client secret")
	}
	secret, err := s.Box.Open(p.SealedSecret, p.SecretContext())
	return oidc.Config{Issuer: p.Issuer, ClientID: p.ClientID, ClientSecret: secret, RedirectURL: set.CallbackURL(p.ID), OAuth: p.OAuth, GroupClaim: p.Claim()}, err
}

func (s *Server) externalStart(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	f := flow{next: webkit.LocalPath(r.URL.Query().Get("next"))}
	if secret := r.URL.Query().Get("invitation"); secret != "" {
		if _, ok := s.invited(w, r, set, secret); !ok {
			return
		}
		f.invite = secret
	}
	s.leave(w, r, set, f)
}

// externalLink starts linking a provider to the account signed in. It
// needs the key given by the page Mon compte: another site must not be
// able to link its own sign-in to someone's account.
func (s *Server) externalLink(w http.ResponseWriter, r *http.Request, v *visit) {
	key := r.URL.Query().Get("cle")
	if subtle.ConstantTimeCompare([]byte(key), []byte(v.sess.linkKey(r.PathValue("provider")))) != 1 {
		http.Redirect(w, r, "/compte", http.StatusSeeOther)
		return
	}
	s.leave(w, r, v.set, flow{next: "/compte", link: v.sess.id})
}

func (s *Server) leave(w http.ResponseWriter, r *http.Request, set tenant.Settings, f flow) {
	p, ok := set.Provider(r.PathValue("provider"))
	if !ok {
		s.message(w, r, set, http.StatusNotFound, "Page introuvable", "Cette page n'existe pas.")
		return
	}
	f.provider, f.nonce, f.verifier, f.created = p.ID, webkit.Token(), webkit.Token(), s.Now()
	state, to := webkit.Token(), ""
	var err error
	if p.Kind == tenant.KindSite {
		to = p.Issuer + "?state=" + url.QueryEscape(state)
	} else {
		var cfg oidc.Config
		if cfg, err = s.oidcConfig(set, p); err == nil {
			to, err = s.OIDC.AuthURL(r.Context(), cfg, state, f.nonce, f.verifier)
		}
	}
	if err != nil {
		s.externalFailed(w, r, set, p, err)
		return
	}
	s.flows.put(state, f)
	http.SetCookie(w, s.cookie(r, flowCookie, state, flowTTL))
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (s *Server) externalFailed(w http.ResponseWriter, r *http.Request, set tenant.Settings, p tenant.Provider, err error) {
	s.Logf("portal: sign-in with %s: %v", p.ID, err)
	s.message(w, r, set, http.StatusBadGateway, "Connexion impossible", "Le service de connexion externe n'a pas répondu comme prévu. Réessayez, ou connectez-vous avec votre mot de passe.")
}

func (s *Server) externalReturn(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
	q := r.URL.Query()
	c, err := r.Cookie(flowCookie)
	http.SetCookie(w, s.cookie(r, flowCookie, "", 0))
	state := q.Get("state")
	// The cookie: the one who comes back is the one who left.
	if err != nil || state == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		s.message(w, r, set, http.StatusBadRequest, "Connexion interrompue", "Recommencez depuis la page de connexion.")
		return
	}
	f, ok := s.flows.take(state, s.Now())
	p, exists := set.Provider(r.PathValue("provider"))
	if !ok || !exists || f.provider != p.ID || q.Get("code") == "" { // refused by the visitor included
		s.message(w, r, set, http.StatusBadRequest, "Connexion interrompue", "Recommencez depuis la page de connexion.")
		return
	}
	if p.Kind == tenant.KindSite {
		s.siteReturn(w, r, set, p, f, q.Get("code"))
		return
	}
	cfg, err := s.oidcConfig(set, p)
	var who oidc.Claims
	if err == nil {
		who, err = s.OIDC.Exchange(r.Context(), cfg, q.Get("code"), f.nonce, f.verifier)
	}
	if err != nil {
		s.externalFailed(w, r, set, p, err)
		return
	}
	f.session = who.SessionID
	id := tenant.Identity{Provider: p.Key(), Subject: who.Subject, Email: who.Email, Since: s.Now().UTC().Truncate(time.Millisecond)}
	acc, err := s.Store.ClientByIdentity(r.Context(), p.Key(), who.Subject)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, set, err)
		return
	}
	linked := err == nil
	if !p.Admits(who.Groups) {
		s.outsider(w, r, set, p, acc)
		return
	}
	switch {
	case f.link != "":
		s.finishLink(w, r, set, p, f, id, nil)
	case f.invite != "":
		s.finishInvite(w, r, set, p, f, id, who.Name, acc, linked)
	case linked:
		if !who.EmailVerified {
			id.Email = ""
		}
		s.start(w, r, s.follow(r, p, acc, id, who.Name), &p, f.session)
		http.Redirect(w, r, f.next, http.StatusSeeOther)
	case p.MatchEmail && who.EmailVerified:
		s.matchEmail(w, r, set, p, f, id, who)
	default:
		s.message(w, r, set, http.StatusForbidden, "Compte inconnu", "Aucun accès n'est lié à cette connexion. Utilisez le lien d'invitation reçu, ou connectez-vous avec votre mot de passe puis liez-la dans Mon compte.")
	}
}

// externalLogout is called by the server of a provider, not by a browser:
// its signature stands for the origin and the form token. It also works
// while the portal is closed.
func (s *Server) externalLogout(w http.ResponseWriter, r *http.Request) {
	set, err := s.Store.PortalSettings(r.Context())
	if err != nil {
		s.Logf("portal: %s: %v", r.Pattern, err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	p, ok := set.Provider(r.PathValue("provider"))
	if !ok || p.Kind == tenant.KindSite || p.OAuth != nil {
		http.Error(w, "unknown provider", http.StatusNotFound)
		return
	}
	err = s.OIDC.ServeLogout(w, r, oidc.Config{Issuer: p.Issuer, ClientID: p.ClientID}, func(l oidc.Logout) error {
		ctx, cancel := detached(r)
		defer cancel()
		e := tenant.SessionEnd{Provider: p.Key(), ProviderSession: l.SessionID}
		if l.Subject != "" {
			acc, err := s.Store.ClientByIdentity(ctx, p.Key(), l.Subject)
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			e.Account = acc.ID
		}
		return s.sessions.end(ctx, e)
	})
	if err != nil {
		s.Logf("portal: sign-out asked by %s: %v", p.ID, err)
	}
}

// finishLink links an identity to the account signed in. then, if any,
// runs once it is done.
func (s *Server) finishLink(w http.ResponseWriter, r *http.Request, set tenant.Settings, p tenant.Provider, f flow, id tenant.Identity, then func(tenant.Account) error) {
	sess, acc, err := s.signedIn(r, set)
	if err != nil {
		s.fail(w, r, set, err)
		return
	}
	if sess == nil || sess.id != f.link {
		s.message(w, r, set, http.StatusForbidden, "Session expirée", "Reconnectez-vous, puis recommencez.")
		return
	}
	out := &flash{Tone: "ok", Text: m("Connexion externe liée à votre compte.")}
	err = tenant.ErrIdentityTaken
	if !hasProvider(acc, p.Key()) {
		err = s.audited(r, acc.ID, "client.identity", "client:"+acc.ID, "ajout "+p.ID, func(ctx context.Context) error {
			return s.Store.AddClientIdentity(ctx, acc.ID, id)
		})
		if err == nil && then != nil {
			err = then(acc)
		}
	}
	if err != nil && !known(err) {
		s.fail(w, r, set, err)
		return
	}
	if err != nil {
		out = &flash{Tone: "bad", Text: m(err.Error())}
	}
	s.sessions.setFlash(sess.id, out, s.Now())
	http.Redirect(w, r, "/compte", http.StatusSeeOther)
}

func hasProvider(a tenant.Account, provider string) bool {
	for _, i := range a.Identities {
		if i.Provider == provider {
			return true
		}
	}
	return false
}

func (s *Server) finishInvite(w http.ResponseWriter, r *http.Request, set tenant.Settings, p tenant.Provider, f flow, id tenant.Identity, fullName string, acc tenant.Account, linked bool) {
	i, ok := s.invited(w, r, set, f.invite)
	if !ok {
		return
	}
	r.SetPathValue("secret", f.invite)
	if linked {
		if acc.Email != i.Email {
			s.message(w, r, set, http.StatusForbidden, "Invitation", "Cette invitation est destinée à une autre adresse")
			return
		}
		s.accept(w, r, set, i, acc, s.start(w, r, acc, &p, f.session))
		return
	}
	name, err := tenant.CleanName(fullName)
	if err != nil {
		name = i.Email
	}
	s.join(w, r, set, i, name, "", []tenant.Identity{id}, &p, f.session)
}

// matchEmail opens the portal to a customer the provider vouches for. An
// account that already has this address is never taken over: its holder
// links the provider from inside.
func (s *Server) matchEmail(w http.ResponseWriter, r *http.Request, set tenant.Settings, p tenant.Provider, f flow, id tenant.Identity, who oidc.Claims) {
	const title, text = "Compte inconnu", "Aucun client ne correspond à cette adresse, ou un compte existe déjà avec elle. Dans ce cas, connectez-vous avec votre mot de passe puis liez cette connexion dans Mon compte."
	email, err := tenant.CleanEmail(who.Email)
	if err != nil {
		s.message(w, r, set, http.StatusForbidden, title, text)
		return
	}
	customer, err := s.Store.PortalCustomerByEmail(r.Context(), email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, set, err)
		return
	}
	_, err = s.Store.ClientByEmail(r.Context(), email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, set, err)
		return
	}
	if customer == "" || err == nil {
		s.message(w, r, set, http.StatusForbidden, title, text)
		return
	}
	s.welcome(w, r, set, p, f, id, who.Name, email, customer, title, text)
}

// welcome creates the account of a customer who comes for the first time,
// with an access to what they own. title and text answer when the address
// or the identity was taken in the meantime.
func (s *Server) welcome(w http.ResponseWriter, r *http.Request, set tenant.Settings, p tenant.Provider, f flow, id tenant.Identity, name, email, customer, title, text string) {
	name, err := tenant.CleanName(name)
	if err != nil {
		name = email
	}
	now := id.Since
	acc := tenant.Account{ID: tenant.NewID(), Email: email, Name: name, Identities: []tenant.Identity{id}, CreatedAt: now}
	err = s.audited(r, acc.ID, "client.join", customer, "adresse vérifiée par "+p.ID, func(ctx context.Context) error {
		if err := s.Store.CreateClient(ctx, acc); err != nil {
			return err
		}
		return s.Store.CreateClientAccess(ctx, ownerAccess(acc.ID, customer, p, now))
	})
	if known := errors.Is(err, tenant.ErrEmailTaken) || errors.Is(err, tenant.ErrIdentityTaken); known {
		s.message(w, r, set, http.StatusForbidden, title, text)
		return
	}
	if err != nil {
		s.fail(w, r, set, err)
		return
	}
	s.start(w, r, acc, &p, f.session)
	http.Redirect(w, r, f.next, http.StatusSeeOther)
}

func ownerAccess(account, customer string, p tenant.Provider, now time.Time) tenant.Access {
	return tenant.Access{ID: tenant.NewID(), Account: account, Customer: customer, Rights: tenant.OwnerRights(), CreatedAt: now, CreatedBy: "provider:" + p.ID}
}
