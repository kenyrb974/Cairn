package web

import (
	"context"
	"crypto/subtle"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// External sign-in of the team (OpenID Connect). A provider only stands
// for the password of an account that already exists and that its holder
// has linked from Mon compte: it creates no account, gives no role and
// does not skip the second factor. Passwords always keep working.

const (
	externalCookie = "cairn_external"
	externalTTL    = 10 * time.Minute
	externalMax    = 5000 // departures kept at once: anyone can start one

	externalInterrupted = "Connexion externe interrompue : recommence."
	externalDown        = "Le fournisseur n'a pas répondu comme prévu. Connecte-toi avec ton mot de passe."
	externalUnknown     = "Aucun compte Cairn n'est lié à cette connexion. Connecte-toi avec ton mot de passe, puis lie-la dans Mon compte."
)

type external struct {
	client oidc.Client
	mu     sync.Mutex
	m      map[string]departure // by state
}

// departure is a browser gone to sign in at a provider.
type departure struct {
	id, issuer, nonce, verifier string
	next                        string
	link                        string // session whose account gets the identity
	at                          time.Time
}

func (e *external) put(state string, d departure) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.m == nil {
		e.m = map[string]departure{}
	}
	for k, x := range e.m {
		if d.at.Sub(x.at) > externalTTL {
			delete(e.m, k)
		}
	}
	for k := range e.m {
		if len(e.m) < externalMax {
			break
		}
		delete(e.m, k)
	}
	e.m[state] = d
}

// take gives a departure once.
func (e *external) take(state string, now time.Time) (departure, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	d, ok := e.m[state]
	delete(e.m, state)
	return d, ok && now.Sub(d.at) <= externalTTL
}

func newExternalHTTP() *http.Client {
	return &http.Client{Transport: httpx.Transport(), Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (s *Server) externalRoutes(mux *http.ServeMux) {
	if s.external.client.HTTP == nil {
		s.external.client.HTTP = newExternalHTTP()
	}
	mux.HandleFunc("GET /connexion/externe/{id}", s.externalStart)
	mux.HandleFunc("GET /connexion/externe/{id}/retour", s.externalReturn)
	mux.HandleFunc("POST /connexion/externe/{id}/deconnexion", s.externalLogout)
	mux.HandleFunc("POST /compte/externe/lier", s.writer("", s.externalLinkStart))
	mux.HandleFunc("POST /compte/externe/retirer", s.writer("", s.externalUnlink))
	mux.HandleFunc("POST /systeme/comptes/{name}/externe/retirer", s.writer(store.PermUsers, s.userExternalOff))
}

func (s *Server) signIn() settings.SignIn {
	if s.Settings == nil {
		return settings.SignIn{}
	}
	return s.Settings.State().SignIn
}

func (s *Server) knowsIssuer(issuer string) bool {
	for _, p := range s.signIn().Providers {
		if p.Issuer == issuer {
			return true
		}
	}
	return false
}

// issuerLabel names a provider, even one removed since.
func (s *Server) issuerLabel(issuer string) string {
	for _, p := range s.signIn().Providers {
		if p.Issuer == issuer {
			return p.Label
		}
	}
	if u, err := url.Parse(issuer); err == nil && u.Host != "" {
		return u.Host
	}
	return issuer
}

// externalLogout is called by the server of a provider, not by a browser:
// its signature stands for the origin and the form token.
func (s *Server) externalLogout(w http.ResponseWriter, r *http.Request) {
	p, ok := s.signIn().Provider(r.PathValue("id"))
	if !ok {
		http.Error(w, "unknown provider", http.StatusNotFound)
		return
	}
	err := s.external.client.ServeLogout(w, r, oidc.Config{Issuer: p.Issuer, ClientID: p.ClientID}, func(l oidc.Logout) error {
		// Challenges first: one of them may be turning into a session.
		s.challenges.end(p.Issuer, l)
		s.sessions.end(p.Issuer, l)
		return nil
	})
	if err != nil {
		s.Logf("web: déconnexion demandée par %s: %v", p.ID, err)
	}
}

type externalLink struct{ Label, URL string }

// externalLinks are full addresses: the cookie of the departure must be on
// the host name the provider sends back to.
func (s *Server) externalLinks(next string) []externalLink {
	set := s.signIn()
	var out []externalLink
	for _, p := range set.Providers {
		if _, ok := set.Provider(p.ID); ok {
			out = append(out, externalLink{p.Label, set.URL + "/connexion/externe/" + p.ID + "?next=" + url.QueryEscape(safeNext(next))})
		}
	}
	return out
}

type accountExternal struct {
	ID, Label, Issuer, Email string
	Linked                   bool
	Since                    time.Time
}

// accountExternal lists what an account has linked, then what it may link.
func (s *Server) accountExternal(u store.User) []accountExternal {
	var out []accountExternal
	for _, i := range u.Identities {
		out = append(out, accountExternal{Label: s.issuerLabel(i.Issuer), Issuer: i.Issuer, Email: i.Email, Linked: true, Since: i.Since})
	}
	set := s.signIn()
	for _, p := range set.Providers {
		_, held := u.Identity(p.Issuer)
		if _, usable := set.Provider(p.ID); usable && !held {
			out = append(out, accountExternal{ID: p.ID, Label: p.Label, Issuer: p.Issuer})
		}
	}
	return out
}

// --- leaving --------------------------------------------------------------------

// depart remembers the browser and returns the provider's address.
func (s *Server) depart(w http.ResponseWriter, r *http.Request, set settings.SignIn, p settings.SignInProvider, next, link string) (string, error) {
	d := departure{id: p.ID, issuer: p.Issuer, nonce: randomToken(), verifier: randomToken(), next: next, link: link, at: s.Now()}
	state := randomToken()
	to, err := s.external.client.AuthURL(r.Context(), set.Config(p), state, d.nonce, d.verifier)
	if err != nil {
		s.Logf("web: connexion externe %s: %v", p.ID, err)
		return "", err
	}
	s.external.put(state, d)
	http.SetCookie(w, s.externalCookie(r, state))
	return to, nil
}

// externalCookie is Lax: it must come back from the provider's site. The
// session cookie stays Strict.
func (s *Server) externalCookie(r *http.Request, state string) *http.Cookie {
	c := &http.Cookie{Name: externalCookie, Value: state, Path: "/connexion/externe/", HttpOnly: true, Secure: s.secure(r),
		SameSite: http.SameSiteLaxMode, MaxAge: int(externalTTL.Seconds())}
	if state == "" {
		c.MaxAge = -1
	}
	return c
}

func (s *Server) externalStart(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.URL.Query().Get("next"))
	set := s.signIn()
	p, ok := set.Provider(r.PathValue("id"))
	if !ok {
		s.renderBare(w, r, http.StatusNotFound, loginData{Next: next, Error: externalInterrupted})
		return
	}
	if !s.loginLimiter.allow("externe:"+s.clientIP(r), s.Now()) {
		s.renderBare(w, r, http.StatusTooManyRequests, loginData{Next: next, Error: "Trop de tentatives. Réessaie dans une minute."})
		return
	}
	to, err := s.depart(w, r, set, p, next, "")
	if err != nil {
		s.renderBare(w, r, http.StatusBadGateway, loginData{Next: next, Error: externalDown})
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

type externalLinkData struct{ Label, URL string }

// externalLinkStart asks for the password: a session left open must not be
// enough to add a lasting way in. It answers with a link, not a redirect:
// the CSP forbids a form that ends on another site.
func (s *Server) externalLinkStart(w http.ResponseWriter, r *http.Request) {
	v := viewerOf(r)
	refuse := func(code int, text string) {
		page := s.accountView(r, "", "")
		d := page.Data.(accountData)
		d.LinkError = text
		page.Data = d
		s.render(w, r, code, "account", page)
	}
	set := s.signIn()
	p, ok := set.Provider(r.PostFormValue("id"))
	if !ok {
		refuse(http.StatusNotFound, "Ce fournisseur n'est plus proposé.")
		return
	}
	if problem, ok := s.checkPassword(r); !ok {
		refuse(http.StatusUnprocessableEntity, problem)
		return
	}
	if home, err := url.Parse(set.URL); err != nil || !strings.EqualFold(home.Host, r.Host) || home.Path != mountOf(r) {
		refuse(http.StatusConflict, "Ouvre Cairn à l'adresse "+set.URL+" pour lier une connexion externe.")
		return
	}
	to, err := s.depart(w, r, set, p, "/compte", v.sessionID)
	if err != nil {
		refuse(http.StatusBadGateway, "Le fournisseur n'a pas répondu comme prévu : rien n'a été lié. Réessaie plus tard.")
		return
	}
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, http.StatusOK, "external_link", view{Title: "Lier une connexion externe", Nav: "account", Snapshot: snap, Back: "/compte",
		Crumbs: []crumb{{"Mon compte", "/compte"}}, Data: externalLinkData{p.Label, to}})
}

// --- coming back -------------------------------------------------------------------

func (s *Server) externalReturn(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, err := r.Cookie(externalCookie)
	http.SetCookie(w, s.externalCookie(r, ""))
	state := q.Get("state")
	interrupted := func() {
		s.renderBare(w, r, http.StatusBadRequest, loginData{Next: "/", Error: externalInterrupted})
	}
	// The cookie: the browser that comes back is the one that left.
	if err != nil || state == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		interrupted()
		return
	}
	d, ok := s.external.take(state, s.Now())
	set := s.signIn()
	p, known := set.Provider(r.PathValue("id"))
	if !ok || !known || d.id != p.ID || d.issuer != p.Issuer || q.Get("code") == "" { // refused by the person included
		interrupted()
		return
	}
	who, err := s.external.client.Exchange(r.Context(), set.Config(p), q.Get("code"), d.nonce, d.verifier)
	if err != nil {
		s.Logf("web: connexion externe %s: %v", p.ID, err)
		s.renderBare(w, r, http.StatusBadGateway, loginData{Next: d.next, Error: externalDown})
		return
	}
	us, ok := s.userStore()
	if !ok {
		http.Error(w, "comptes indisponibles", http.StatusServiceUnavailable)
		return
	}
	if d.link != "" {
		s.finishLink(w, r, us, p, d, who)
		return
	}
	ip := s.clientIP(r)
	u, err := us.UserByIdentity(r.Context(), p.Issuer, who.Subject)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.Logf("web: accounts: %v", err)
		http.Error(w, "comptes indisponibles", http.StatusServiceUnavailable)
		return
	}
	if err != nil || u.DisabledAt != nil {
		name := firstNonEmpty(u.Name, "?")
		s.auditEvent(r.Context(), name, "login", "user:"+name, store.StepFailed, "connexion externe "+p.ID+", "+shortEmail(who.Email)+", ip "+ip)
		s.renderBare(w, r, http.StatusForbidden, loginData{Next: d.next, Error: externalUnknown})
		return
	}
	if u.HasTOTP() {
		id := s.challenges.create(u.Name, u.SessionStamp(), d.next, proof{p.Issuer, who.Subject, who.SessionID}, s.Now())
		s.renderBare(w, r, http.StatusOK, loginData{Next: d.next, Name: u.Name, Challenge: id})
		return
	}
	s.auditEvent(r.Context(), u.Name, "login", "user:"+u.Name, store.StepDone, "connexion externe "+p.ID+", ip "+ip)
	sess := s.startSession(w, r, u)
	s.sessions.setProof(sess.id, proof{p.Issuer, who.Subject, who.SessionID})
	s.goOn(w, r, d.next)
}

// goOn answers with a page that moves on by itself. A redirect would still
// count as coming from the provider's site, and the browser would hold
// back the session cookie (SameSite=Strict).
func (s *Server) goOn(w http.ResponseWriter, r *http.Request, next string) {
	s.renderBare(w, r, http.StatusOK, loginData{Continue: safeNext(next)})
}

// finishLink adds the identity to the account that asked for it. The
// session is the one kept at the departure: its cookie is not sent here.
func (s *Server) finishLink(w http.ResponseWriter, r *http.Request, us store.UserStore, p settings.SignInProvider, d departure, who oidc.Claims) {
	expired := func() {
		s.renderBare(w, r, http.StatusForbidden, loginData{Next: "/compte", Error: "Ta session est fermée : rien n'a été lié. Reconnecte-toi, puis recommence."})
	}
	sess, ok := s.sessions.get(d.link, s.Now())
	if !ok {
		expired()
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	u, err := us.UserByName(ctx, sess.user)
	if err != nil || u.DisabledAt != nil || subtle.ConstantTimeCompare([]byte(u.SessionStamp()), []byte(sess.stamp)) != 1 {
		expired()
		return
	}
	id := store.Identity{Issuer: p.Issuer, Subject: who.Subject, Since: s.Now().UTC().Truncate(time.Millisecond)}
	if who.Email != "" {
		id.Email = shortEmail(who.Email)
	}
	err = s.audited(ctx, u.Name, "user.external.on", "user:"+u.Name, p.ID+", "+shortEmail(who.Email), func() error { return us.AddIdentity(ctx, u.Name, id) })
	f := &flash{Tone: "ok", Title: "Connexion externe liée : tu peux t'en servir à la prochaine connexion."}
	if errors.Is(err, store.ErrIdentityTaken) {
		f = &flash{Tone: "error", Title: "Rien n'a été lié : cette connexion externe sert déjà à un compte Cairn, ou ton compte en a déjà une chez ce fournisseur."}
	} else if err != nil {
		s.Logf("web: connexion externe: %v", err)
		f = &flash{Tone: "error", Title: "Rien n'a été lié. Le détail est dans le journal du serveur cairn web."}
	}
	s.sessions.setFlash(sess.id, f)
	s.goOn(w, r, "/compte")
}

// shortEmail keeps an address given by a provider fit for the log.
func shortEmail(e string) string {
	e = strings.Map(func(c rune) rune {
		if c < ' ' || c == 0x7f {
			return -1
		}
		return c
	}, strings.ToValidUTF8(e, ""))
	if e == "" {
		return "sans adresse"
	}
	if c := []rune(e); len(c) > 100 {
		e = string(c[:100]) + "…"
	}
	return e
}

// --- unlinking -----------------------------------------------------------------------

func (s *Server) externalUnlink(w http.ResponseWriter, r *http.Request) {
	v := viewerOf(r)
	us, ok := s.userStore()
	issuer := r.PostFormValue("issuer")
	if _, held := v.User.Identity(issuer); !ok || !held {
		http.Redirect(w, r, "/compte", http.StatusSeeOther)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.removeIdentity(ctx, us, v.Name(), v.Name(), issuer); err != nil {
		s.fail(w, r, err)
		return
	}
	s.restartSession(w, r, v.User, &flash{Tone: "ok", Title: "Connexion externe retirée : tu te connectes avec ton mot de passe. Tes autres sessions sont fermées."})
}

func (s *Server) removeIdentity(ctx context.Context, us store.UserStore, actor, name, issuer string) error {
	return s.audited(ctx, actor, "user.external.off", "user:"+name, issuer, func() error { return us.RemoveIdentity(ctx, name, issuer) })
}

// userExternalOff removes every external sign-in of another account.
func (s *Server) userExternalOff(w http.ResponseWriter, r *http.Request) {
	us, name, ok := s.userTarget(w, r)
	if !ok {
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	u, err := us.UserByName(ctx, name)
	for _, i := range u.Identities {
		if err == nil {
			err = s.removeIdentity(ctx, us, viewerOf(r).Name(), name, i.Issuer)
		}
	}
	s.sessions.dropUser(name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Connexion externe retirée pour « " + name + " » : ses sessions sont fermées, il se connecte avec son mot de passe."})
	http.Redirect(w, r, "/systeme/comptes", http.StatusSeeOther)
}

// proof is who a provider said the visitor is.
type proof struct{ issuer, subject, session string }

func (ss *sessions) setProof(id string, p proof) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if s, ok := ss.m[id]; ok {
		s.from = p
	}
}

// dropIssuer ends the sessions a provider opened.
func (ss *sessions) dropIssuer(issuer string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for id, s := range ss.m {
		if s.from.issuer == issuer {
			delete(ss.m, id)
		}
	}
}

// end closes the sessions a provider signs out.
func (ss *sessions) end(issuer string, l oidc.Logout) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	maps.DeleteFunc(ss.m, func(_ string, s *session) bool { return s.from.ended(issuer, l) })
}

func (cs *challenges) end(issuer string, l oidc.Logout) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	maps.DeleteFunc(cs.m, func(_ string, c *challenge) bool { return c.from.ended(issuer, l) })
}

func (p proof) ended(issuer string, l oidc.Logout) bool {
	return p.issuer == issuer && l.Ends(p.subject, p.session)
}
