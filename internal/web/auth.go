package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

// Console accounts. When the store holds no account, the console is
// anonymous and read-only (and cairn web only listens on localhost).
// As soon as one account exists, every page needs a login, and actions
// need the role of their space.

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
}

func (v *viewer) Name() string {
	if v == nil || v.Anonymous {
		return ""
	}
	return v.User.Name
}

// CanRead: anonymous visitors read everything (local, no account yet).
func (v *viewer) CanRead(role string) bool {
	return v != nil && (v.Anonymous || v.User.Can(role))
}

// CanWrite: only a logged-in account with the role of the space. An
// empty role means any logged-in account.
func (v *viewer) CanWrite(role string) bool {
	return v != nil && !v.Anonymous && v.User.DisabledAt == nil && (role == "" || v.User.Can(role))
}

// RoleLabels lists the account's roles in French, for the sidebar.
func (v *viewer) RoleLabels() []string {
	if v == nil || v.Anonymous {
		return nil
	}
	var out []string
	for _, r := range store.Roles {
		if slices.Contains(v.User.Roles, r) {
			out = append(out, roleLabels[r])
		}
	}
	return out
}

func (v *viewer) IsAdmin() bool { return v.CanWrite(store.RoleAdmin) }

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
	pwHash  string // a password change ends the session
}

type sessions struct {
	mu sync.Mutex
	m  map[string]*session
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported systems
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (ss *sessions) create(user, pwHash string, now time.Time) *session {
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
	s := &session{id: randomToken(), user: user, csrf: randomToken(), created: now, seen: now, pwHash: pwHash}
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

// HasAccounts reports whether at least one account exists.
func (s *Server) HasAccounts(ctx context.Context) (bool, error) {
	us, ok := s.userStore()
	if !ok {
		return false, nil
	}
	list, err := us.ListUsers(ctx)
	return len(list) > 0, err
}

// identify puts the viewer in the request context, or sends to the login.
func (s *Server) identify(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connexion" || strings.HasPrefix(r.URL.Path, "/static/") {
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
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, &viewer{Anonymous: true})))
			return
		}
		v := s.sessionViewer(r)
		if v == nil {
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				http.Redirect(w, r, "/connexion?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
				return
			}
			http.Error(w, "session expirée, reconnecte-toi", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, v)))
	})
}

func (s *Server) sessionViewer(r *http.Request) *viewer {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	sess, ok := s.sessions.get(c.Value, s.Now())
	if !ok {
		return nil
	}
	us, ok := s.userStore()
	if !ok {
		return nil
	}
	u, err := us.UserByName(r.Context(), sess.user)
	if err != nil || u.DisabledAt != nil || subtle.ConstantTimeCompare([]byte(u.PasswordHash), []byte(sess.pwHash)) != 1 {
		s.sessions.drop(sess.id)
		return nil
	}
	return &viewer{User: u, CSRF: sess.csrf, sessionID: sess.id}
}

// space restricts a page to the accounts holding role.
func (s *Server) space(role string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !viewerOf(r).CanRead(role) {
			s.forbidden(w, r, role)
			return
		}
		h(w, r)
	}
}

// writer guards the pages and forms of an action: a logged-in account
// with the role ("" for any account). A POST must also come from the same
// origin, carry the session's CSRF token, and stay under 64 KB.
func (s *Server) writer(role string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v := viewerOf(r)
		if v == nil || v.Anonymous {
			s.render(w, r, http.StatusForbidden, "error", view{Title: "Action impossible", Data: errorData{
				Message: "Les actions demandent un compte : la console est en lecture seule tant qu'aucun compte n'existe.",
				Hint:    "Crée ton compte administrateur avec « cairn user add -name ton-nom -roles admin » (ou « start.bat compte » sous Windows), puis connecte-toi.",
			}})
			return
		}
		if !v.CanWrite(role) {
			s.forbidden(w, r, role)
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
		r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
		if err := r.ParseForm(); err != nil {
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

// sameOrigin checks Origin (or Referer) against Host. Browsers send
// Origin on POST; a missing header is refused.
func sameOrigin(r *http.Request) bool {
	src := r.Header.Get("Origin")
	if src == "" {
		src = r.Header.Get("Referer")
	}
	u, err := url.Parse(src)
	return err == nil && src != "" && u.Host == r.Host
}

var roleLabels = map[string]string{
	store.RoleBilling: "Facturation",
	store.RoleInfra:   "Infra",
	store.RoleNetwork: "Réseau",
	store.RoleAdmin:   "Administration",
}

func (s *Server) forbidden(w http.ResponseWriter, r *http.Request, role string) {
	msg := "Cet espace est réservé au rôle « " + roleLabels[role] + " »."
	if role == "" {
		msg = "Cette page demande un compte."
	}
	s.render(w, r, http.StatusForbidden, "error", view{Title: "Accès refusé", Data: errorData{
		Message: msg,
		Hint:    "Un administrateur peut te l'ajouter dans Système › Comptes.",
	}})
}

// --- login / logout ---------------------------------------------------------

type loginData struct {
	Next      string
	Name      string
	Error     string
	NoAccount bool
}

func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if has, err := s.HasAccounts(r.Context()); err == nil && !has {
		s.renderBare(w, r, http.StatusOK, loginData{Next: "/", NoAccount: true})
		return
	}
	if v := s.sessionViewer(r); v != nil {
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
	ip := clientIP(r)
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
	s.auditEvent(r.Context(), firstNonEmpty(name, "?"), "login", "user:"+firstNonEmpty(name, "?"), map[bool]store.AuditStep{true: store.StepDone, false: store.StepFailed}[good], "ip "+ip)
	if !good {
		s.renderBare(w, r, http.StatusUnauthorized, loginData{Next: next, Name: name, Error: "Nom ou mot de passe incorrect."})
		return
	}
	s.startSession(w, r, u)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u store.User) *session {
	sess := s.sessions.create(u.Name, u.PasswordHash, s.Now())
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
