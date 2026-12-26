package web

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/totp"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// Console accounts. When the store holds no account, the console is
// anonymous and read-only (and cairn web only listens on localhost).
// As soon as one account exists, every page needs a login, and actions
// need a role that may act on their area (store/perms.go).

const (
	sessionCookie = "cairn_session"
	sessionIdle   = 2 * time.Hour
	sessionMax    = 12 * time.Hour
	maxFormBytes  = 64 << 10
)

// viewer is who is looking at a page.
type viewer struct {
	Anonymous bool
	User      store.User
	CSRF      string
	sessionID string
	screens   []navItem // pages of extensions this account may open
	hidden    []string  // entries left out of the menu
	Links     []settings.MenuLink
	Asks      int  // proposals of extensions waiting for this account
	asked     bool // there are or were some
}

func (v *viewer) Name() string {
	if v == nil || v.Anonymous {
		return ""
	}
	return v.User.Name
}

// CanRead: anonymous visitors read everything (local, no account yet).
func (v *viewer) CanRead(perm string) bool {
	return v != nil && (v.Anonymous || v.User.Can(perm))
}

// CanWrite: only a logged-in account that may act on the area, not just
// read it. An empty area means any logged-in account.
func (v *viewer) CanWrite(perm string) bool {
	return v != nil && !v.Anonymous && v.User.DisabledAt == nil && (perm == "" || v.User.Can(store.Write(perm)))
}

// RoleLabels lists the account's roles in French, for the sidebar.
func (v *viewer) RoleLabels() []string {
	if v == nil || v.Anonymous {
		return nil
	}
	return roleNames(v.User.Roles)
}

type ctxKey struct{}

func viewerOf(r *http.Request) *viewer {
	v, _ := r.Context().Value(ctxKey{}).(*viewer)
	return v
}

type session struct {
	id      string
	user    string
	csrf    string
	created time.Time
	seen    time.Time
	flash   *flash
	stamp   string // a password or second factor change ends the session
	// pendingTOTP is the secret shown while the account turns on
	// two-factor login, kept here until a first code confirms it.
	pendingTOTP string
	from        proof // provider that opened the session, zero for a password
}

type sessions struct {
	mu sync.Mutex
	m  map[string]*session
}

func randomToken() string { return webkit.Token() }

func (ss *sessions) create(user, stamp string, now time.Time) *session {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.m == nil {
		ss.m = map[string]*session{}
	}
	for id, s := range ss.m { // drop expired sessions
		if now.Sub(s.seen) > sessionIdle || now.Sub(s.created) > sessionMax {
			delete(ss.m, id)
		}
	}
	s := &session{id: randomToken(), user: user, csrf: randomToken(), created: now, seen: now, stamp: stamp}
	ss.m[s.id] = s
	return s
}

func (ss *sessions) get(id string, now time.Time) (*session, bool) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	s, ok := ss.m[id]
	if !ok {
		return nil, false
	}
	if now.Sub(s.seen) > sessionIdle || now.Sub(s.created) > sessionMax {
		delete(ss.m, id)
		return nil, false
	}
	s.seen = now
	return s, true
}

func (ss *sessions) drop(id string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	delete(ss.m, id)
}

func (ss *sessions) setFlash(id string, f *flash) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if s, ok := ss.m[id]; ok {
		s.flash = f
	}
}

func (ss *sessions) takeFlash(id string) *flash {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	s, ok := ss.m[id]
	if !ok {
		return nil
	}
	f := s.flash
	s.flash = nil
	return f
}

func (ss *sessions) setPendingTOTP(id, secret string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if s, ok := ss.m[id]; ok {
		s.pendingTOTP = secret
	}
}

func (ss *sessions) pendingTOTP(id string) string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if s, ok := ss.m[id]; ok {
		return s.pendingTOTP
	}
	return ""
}

// dropUser ends every session of an account (disabled, password changed).
func (ss *sessions) dropUser(name string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for id, s := range ss.m {
		if s.user == name {
			delete(ss.m, id)
		}
	}
}

func (s *Server) userStore() (store.UserStore, bool) {
	us, ok := s.Store.(store.UserStore)
	return us, ok
}

// HasAccounts reports whether at least one account exists. Once one was
// seen the answer stays yes: a database emptied or swapped while Cairn
// runs must not open the console.
func (s *Server) HasAccounts(ctx context.Context) (bool, error) {
	us, ok := s.userStore()
	if !ok {
		return false, nil
	}
	if s.hadAccounts.Load() {
		return true, nil
	}
	list, err := us.ListUsers(ctx)
	if len(list) > 0 {
		s.hadAccounts.Store(true)
	}
	return len(list) > 0, err
}

// localVisitor reports a browser on this very machine, which may read the
// console before any account exists. Not one that comes through a reverse
// proxy, nor a web site that points its own name at 127.0.0.1.
func (s *Server) localVisitor(r *http.Request) bool {
	if s.BehindTLSProxy || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" {
		return false
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !peer.Addr().Unmap().IsLoopback() {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return strings.EqualFold(host, "localhost") || err == nil && ip.IsLoopback()
}

// identify puts the viewer in the request context, or sends to the login.
func (s *Server) identify(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connexion" || r.URL.Path == "/connexion/code" || strings.HasPrefix(r.URL.Path, "/connexion/externe/") ||
			strings.HasPrefix(r.URL.Path, "/static/") || strings.HasPrefix(r.URL.Path, "/langue/") {
			next.ServeHTTP(w, r)
			return
		}
		has, err := s.HasAccounts(r.Context())
		if err != nil {
			s.Logf("web: accounts: %v", err)
			http.Error(w, "comptes indisponibles", http.StatusServiceUnavailable)
			return
		}
		if !has {
			if !s.localVisitor(r) {
				http.Error(w, "Aucun compte : la console ne se lit que depuis la machine de Cairn. Crée un compte avec « cairn user add -name ton-nom -roles admin ».", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, &viewer{Anonymous: true})))
			return
		}
		v, err := s.sessionViewer(r)
		if err != nil {
			s.Logf("web: accounts: %v", err)
			http.Error(w, "comptes indisponibles", http.StatusServiceUnavailable)
			return
		}
		if v == nil {
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				http.Redirect(w, r, "/connexion?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
				return
			}
			http.Error(w, "session expirée, reconnecte-toi", http.StatusForbidden)
			return
		}
		if s.RequireTOTP && !v.User.HasTOTP() && !totpSetupPath(r.URL.Path) {
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				http.Redirect(w, r, "/compte/2fa", http.StatusSeeOther)
				return
			}
			http.Error(w, "active d'abord la double authentification (Mon compte)", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, v)))
	})
}

// totpSetupPath lists what an account without a second factor may still
// open when the console requires one.
func totpSetupPath(p string) bool {
	return p == "/compte" || p == "/deconnexion" || strings.HasPrefix(p, "/compte/2fa") || strings.HasPrefix(p, "/langue/")
}

// sessionViewer returns nil without an open session. An error means the
// accounts cannot be read: the session is kept for when they are back.
func (s *Server) sessionViewer(r *http.Request) (*viewer, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, nil
	}
	sess, ok := s.sessions.get(c.Value, s.Now())
	if !ok {
		return nil, nil
	}
	us, ok := s.userStore()
	if !ok {
		return nil, nil
	}
	u, err := us.UserByName(r.Context(), sess.user)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err != nil || u.DisabledAt != nil || subtle.ConstantTimeCompare([]byte(u.SessionStamp()), []byte(sess.stamp)) != 1 {
		s.sessions.drop(sess.id)
		return nil, nil
	}
	return &viewer{User: u, CSRF: sess.csrf, sessionID: sess.id}, nil
}

// space restricts a page to the accounts that may read an area.
func (s *Server) space(perm string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !viewerOf(r).CanRead(perm) {
			s.forbidden(w, r, perm)
			return
		}
		h(w, r)
	}
}

// writer guards the pages and forms of an action: a logged-in account
// that may act on the area ("" for any account). A POST must also come from the same
// origin, carry the session's CSRF token, and stay under 64 KB.
func (s *Server) writer(perm string, h http.HandlerFunc) http.HandlerFunc {
	return s.writerUpTo(maxFormBytes, perm, h)
}

// writerUpTo is writer for forms that carry a file.
func (s *Server) writerUpTo(limit int64, perm string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v := viewerOf(r)
		if v == nil || v.Anonymous {
			s.render(w, r, http.StatusForbidden, "error", view{Title: "Action impossible", Data: errorData{
				Message: "Les actions demandent un compte : la console est en lecture seule tant qu'aucun compte n'existe.",
				Hint:    "Crée ton compte administrateur avec « cairn user add -name ton-nom -roles admin » (ou « start.bat compte » sous Windows), puis connecte-toi.",
			}})
			return
		}
		if !v.CanWrite(perm) {
			s.forbidden(w, r, store.Write(perm))
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			h(w, r)
			return
		}
		if !sameOrigin(r) {
			http.Error(w, "origine refusée", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		err := r.ParseForm()
		if limit > maxFormBytes && err == nil {
			err = r.ParseMultipartForm(limit) // all in memory: nothing is written to disk
		}
		if big := (*http.MaxBytesError)(nil); errors.As(err, &big) {
			http.Error(w, "envoi trop gros", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil {
			http.Error(w, "formulaire invalide", http.StatusBadRequest)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(v.CSRF)) != 1 {
			http.Error(w, "jeton de formulaire invalide : recharge la page", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

func sameOrigin(r *http.Request) bool { return webkit.SameOrigin(r) }

func (s *Server) forbidden(w http.ResponseWriter, r *http.Request, perm string) {
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, http.StatusForbidden, "error", view{Title: "Accès refusé", Snapshot: snap, Data: errorData{
		Message: "Ton rôle ne donne pas accès à cette page.",
		Roles:   rolesWith(perm),
		Hint:    "Un administrateur peut changer ton rôle dans Réglages › Équipe et rôles.",
	}})
}

// --- login / logout ---------------------------------------------------------

type loginData struct {
	Next      string
	Name      string
	Error     string
	NoAccount bool
	// Challenge is set on the second step, when the password was right
	// and the account has two-factor login.
	Challenge string
	External  []externalLink // providers offered next to the password
	Continue  string         // signed in: the page to go on to
}

func safeNext(next string) string { return webkit.LocalPath(next) }

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if has, err := s.HasAccounts(r.Context()); err == nil && !has {
		s.renderBare(w, r, http.StatusOK, loginData{Next: "/", NoAccount: true})
		return
	}
	if v, _ := s.sessionViewer(r); v != nil {
		http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	s.renderBare(w, r, http.StatusOK, loginData{Next: safeNext(r.URL.Query().Get("next"))})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "origine refusée", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide", http.StatusBadRequest)
		return
	}
	name := strings.ToLower(strings.TrimSpace(r.PostFormValue("name")))
	password := r.PostFormValue("password")
	next := safeNext(r.PostFormValue("next"))
	ip := s.clientIP(r)
	if !s.loginLimiter.allow(ip, s.Now()) {
		s.renderBare(w, r, http.StatusTooManyRequests, loginData{Next: next, Name: name, Error: "Trop de tentatives. Réessaie dans une minute."})
		return
	}
	us, ok := s.userStore()
	if !ok {
		http.Error(w, "comptes indisponibles", http.StatusServiceUnavailable)
		return
	}
	u, err := us.UserByName(r.Context(), name)
	hash := u.PasswordHash
	if err != nil {
		hash = store.DummyHash() // same cost whether the account exists or not
	}
	good := store.CheckPassword(hash, password) && err == nil && u.DisabledAt == nil
	if !good {
		s.auditEvent(r.Context(), firstNonEmpty(name, "?"), "login", "user:"+firstNonEmpty(name, "?"), store.StepFailed, "ip "+ip)
		s.renderBare(w, r, http.StatusUnauthorized, loginData{Next: next, Name: name, Error: "Nom ou mot de passe incorrect."})
		return
	}
	if u.HasTOTP() {
		// The session only opens once the code is right.
		c := s.challenges.create(u.Name, u.SessionStamp(), next, proof{}, s.Now())
		s.renderBare(w, r, http.StatusOK, loginData{Next: next, Name: u.Name, Challenge: c})
		return
	}
	s.auditEvent(r.Context(), u.Name, "login", "user:"+u.Name, store.StepDone, "ip "+ip)
	s.startSession(w, r, u)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// loginCode is the second step: a code from the authenticator app, or a
// recovery code.
func (s *Server) loginCode(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "origine refusée", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide", http.StatusBadRequest)
		return
	}
	ip := s.clientIP(r)
	id := r.PostFormValue("challenge")
	ch, ok := s.challenges.get(id, s.Now())
	if !ok {
		s.renderBare(w, r, http.StatusUnauthorized, loginData{Next: "/", Error: "Délai dépassé ou trop d'essais : reprends depuis le mot de passe."})
		return
	}
	retry := loginData{Next: ch.next, Name: ch.user, Challenge: id}
	if !s.loginLimiter.allow(ip, s.Now()) {
		retry.Error = "Trop de tentatives. Réessaie dans une minute."
		s.renderBare(w, r, http.StatusTooManyRequests, retry)
		return
	}
	us, ok := s.userStore()
	if !ok {
		http.Error(w, "comptes indisponibles", http.StatusServiceUnavailable)
		return
	}
	u, err := us.UserByName(r.Context(), ch.user)
	if err != nil || u.DisabledAt != nil || u.SessionStamp() != ch.stamp {
		s.challenges.drop(id)
		s.renderBare(w, r, http.StatusUnauthorized, loginData{Next: "/", Error: "Le compte a changé entre-temps : reprends depuis le mot de passe."})
		return
	}
	if ch.from.issuer != "" && !s.knowsIssuer(ch.from.issuer) {
		s.challenges.drop(id)
		s.renderBare(w, r, http.StatusUnauthorized, loginData{Next: ch.next, Error: externalInterrupted})
		return
	}
	how, good, err := s.checkSecondFactor(r.Context(), us, u, r.PostFormValue("code"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !good {
		s.auditEvent(r.Context(), u.Name, "login", "user:"+u.Name, store.StepFailed, "code de double authentification refusé, ip "+ip)
		if !s.challenges.miss(id) {
			s.renderBare(w, r, http.StatusUnauthorized, loginData{Next: "/", Error: "Trop d'essais : reprends depuis le mot de passe."})
			return
		}
		retry.Error = "Code incorrect ou déjà utilisé."
		s.renderBare(w, r, http.StatusUnauthorized, retry)
		return
	}
	s.challenges.drop(id)
	s.auditEvent(r.Context(), u.Name, "login", "user:"+u.Name, store.StepDone, how+", ip "+ip)
	sess := s.startSession(w, r, u)
	s.sessions.setProof(sess.id, ch.from)
	if how == "code de secours" {
		left := len(u.RecoveryCodes) - 1
		s.sessions.setFlash(sess.id, &flash{Tone: "warn", Title: fmt.Sprintf("Connexion avec un code de secours : il t'en reste %d. Pense à en générer de nouveaux dans Mon compte.", left)})
	}
	http.Redirect(w, r, ch.next, http.StatusSeeOther)
}

// checkSecondFactor accepts a 6-digit code from the app (each time step
// only once) or a recovery code (each code only once).
func (s *Server) checkSecondFactor(ctx context.Context, us store.UserStore, u store.User, code string) (how string, ok bool, err error) {
	if !u.HasTOTP() {
		return "", false, nil
	}
	if digits := totp.Normalize(code); len(digits) == totp.Digits {
		plain, err := s.openTOTP(u)
		if err != nil { // the recovery codes do not need the key
			s.Logf("web: two-factor secret of %s: %v (a recovery code still works, or cairn user 2fa-off)", u.Name, err)
			return "", false, nil
		}
		step, ok := totp.Verify(plain, digits, s.Now())
		if !ok {
			return "", false, nil
		}
		fresh, err := us.UseTOTPStep(ctx, u.Name, step)
		return "code de l'application", fresh, err
	}
	if strings.TrimSpace(code) == "" {
		return "", false, nil
	}
	used, err := us.UseRecoveryCode(ctx, u.Name, store.HashRecoveryCode(code))
	return "code de secours", used, err
}

// challenges are logins waiting for their second factor: 5 minutes and
// 5 wrong codes at most.
type challenge struct {
	user    string
	stamp   string
	next    string
	from    proof // provider that stood for the password
	created time.Time
	misses  int
}

const (
	challengeTTL    = 5 * time.Minute
	challengeMisses = 5
)

type challenges struct {
	mu sync.Mutex
	m  map[string]*challenge
}

func (cs *challenges) create(user, stamp, next string, from proof, now time.Time) string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.m == nil {
		cs.m = map[string]*challenge{}
	}
	for id, c := range cs.m {
		if now.Sub(c.created) > challengeTTL {
			delete(cs.m, id)
		}
	}
	id := randomToken()
	cs.m[id] = &challenge{user: user, stamp: stamp, next: next, from: from, created: now}
	return id
}

func (cs *challenges) get(id string, now time.Time) (challenge, bool) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	c, ok := cs.m[id]
	if !ok || id == "" {
		return challenge{}, false
	}
	if now.Sub(c.created) > challengeTTL {
		delete(cs.m, id)
		return challenge{}, false
	}
	return *c, true
}

// miss counts a wrong code; false when the challenge is used up.
func (cs *challenges) miss(id string) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	c, ok := cs.m[id]
	if !ok {
		return false
	}
	c.misses++
	if c.misses >= challengeMisses {
		delete(cs.m, id)
		return false
	}
	return true
}

func (cs *challenges) drop(id string) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	delete(cs.m, id)
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u store.User) *session {
	sess := s.sessions.create(u.Name, u.SessionStamp(), s.Now())
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: sess.id, Path: "/", HttpOnly: true, Secure: s.secure(r),
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionMax.Seconds())})
	return sess
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "origine refusée", http.StatusForbidden)
		return
	}
	if v := viewerOf(r); v != nil && v.sessionID != "" {
		r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
		if subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(v.CSRF)) != 1 {
			http.Error(w, "jeton de formulaire invalide : recharge la page", http.StatusForbidden)
			return
		}
		s.sessions.drop(v.sessionID)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: s.secure(r), SameSite: http.SameSiteStrictMode, MaxAge: -1})
	http.Redirect(w, r, "/connexion", http.StatusSeeOther)
}

// auditEvent writes one audit entry; failures are logged.
func (s *Server) auditEvent(ctx context.Context, actor, action, target string, step store.AuditStep, detail string) error {
	err := s.Store.AppendAudit(ctx, store.AuditEvent{Time: s.Now().UTC(), Actor: actor, Action: action, Target: target, Step: step, OpID: randomToken()[:12], Detail: detail})
	if err != nil {
		s.Logf("web: audit: %v", err)
	}
	return err
}

// notify stores the outcome of an action for the next page of the session.
func (s *Server) notify(r *http.Request, f *flash) {
	if v := viewerOf(r); v != nil && v.sessionID != "" {
		s.sessions.setFlash(v.sessionID, f)
	}
}

// secure tells whether cookies get the Secure flag: the request came over
// TLS, or a reverse proxy in front of Cairn terminates TLS (cairn web -tls-proxy).
func (s *Server) secure(r *http.Request) bool { return r.TLS != nil || s.BehindTLSProxy }
