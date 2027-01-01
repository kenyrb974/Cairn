// Package portal serves the customers of a hoster: their pages and their
// API. It runs in its own process (cairn portal), apart from the console,
// which then never needs to be public. It knows nothing of the sources and
// their tokens: it reads what the console saved, and every request goes
// through tenant.Index.View, which only holds what belongs to the customer.
//
// This package must not import internal/web, internal/action or an
// adapter: TestPortalImports checks it.
package portal

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	branding "github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	static "github.com/kenyrb974/cairn/internal/web/assets"
	"github.com/kenyrb974/cairn/internal/webkit"
	"github.com/kenyrb974/cairn/internal/webpush"
)

//go:embed templates
var templates embed.FS

// Store is all the portal can do with the database.
type Store interface {
	tenant.Store
	// PortalCustomer is what the console prepared of the last inventory for
	// one customer. The portal never reads the inventory itself, nor all the
	// customers at once. store.ErrNotFound when there is none yet.
	PortalCustomer(ctx context.Context, customer string) (*tenant.Index, error)
	// PortalCustomerByEmail: "" when no customer, or several, have it.
	PortalCustomerByEmail(ctx context.Context, email string) (string, error)
	StatusPage(ctx context.Context) (status.Page, error)
	Notices(ctx context.Context) ([]status.Notice, error)
	AppendAudit(ctx context.Context, e store.AuditEvent) error
}

// Server is the portal. It is safe for concurrent use.
type Server struct {
	Store   Store
	Loc     *time.Location
	Now     func() time.Time
	Version string
	Lang    string // when the browser asks for none of ours; "fr" when empty
	// BehindTLSProxy: see web.Server.
	BehindTLSProxy bool
	// Box opens the client secrets of the sign-in providers.
	Box  *secret.Box
	OIDC *oidc.Client
	Logf func(format string, args ...any)
	// Brand is how the portal looks (nil: Cairn as it comes).
	Brand *branding.Live
	// Push sends the notifications; its zero value is ready.
	Push webpush.Client
	// Defaults are those of the distribution, under the settings of the console.
	Defaults tenant.Defaults

	pages    map[string]*template.Template // "fr/services"
	sessions sessions
	flows    flows
	factors  factors
	asked    asked
	posting  chan struct{}   // e-mails on their way
	resets   *webkit.Limiter // forgotten passwords, per address
	invites  *webkit.Limiter // invitations by e-mail, per account
	visits   *webkit.Limiter // per address
	logins   *webkit.Limiter // per address
	targets  *webkit.Limiter // sign-in attempts per account
	calls    *webkit.Limiter // per API token
	entries  *webkit.Limiter // forms of extensions, per customer
	tries    *webkit.Limiter // notifications asked for to try, per account
	patience time.Duration   // for the answer of the console to an entry
	hashing  chan struct{}   // checking a password is slow on purpose
	cache    struct {
		sync.Mutex
		m map[string]cachedIndex // by customer
	}
}

type cachedIndex struct {
	ix    *tenant.Index
	until time.Time
}

const (
	maxCached    = 1000
	indexTTL     = 15 * time.Second
	maxFormBytes = 64 << 10
)

// Handler builds the HTTP handler.
func (s *Server) Handler() (http.Handler, error) {
	if s.Loc == nil {
		s.Loc = time.UTC
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.Logf == nil {
		s.Logf = func(string, ...any) {}
	}
	if s.OIDC == nil {
		s.OIDC = &oidc.Client{}
	}
	s.visits, s.calls = webkit.NewLimiter(10, 60), webkit.NewLimiter(5, 30)
	if s.logins == nil {
		s.logins = webkit.NewLimiter(5.0/60, 5) // 5 attempts, then one every 12 s
	}
	s.targets = webkit.NewLimiter(1.0/30, 20)
	s.hashing, s.posting = make(chan struct{}, 4), make(chan struct{}, 20)
	if s.patience == 0 {
		s.patience = entryPatience
	}
	s.tries = webkit.NewLimiter(1.0/20, 3)
	s.entries = webkit.NewLimiter(1.0/30, 10)
	s.resets, s.invites = webkit.NewLimiter(1.0/600, 3), webkit.NewLimiter(1.0/300, 10)
	s.sessions.store, s.sessions.logf = s.Store, s.Logf
	if bs, ok := s.Store.(branding.Store); ok && s.Brand == nil {
		s.Brand = &branding.Live{Store: bs, Logf: s.Logf}
	}
	if err := s.parse(); err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /connexion", s.open(s.loginPage))
	mux.HandleFunc("POST /connexion", s.open(s.login))
	mux.HandleFunc("POST /connexion/code", s.open(s.loginCode))
	mux.HandleFunc("POST "+unlockPath, s.open(s.unlockOpen))
	mux.HandleFunc("POST /deconnexion", s.open(s.logout))
	mux.HandleFunc("GET /langue/{lang}", s.setLang)
	mux.HandleFunc("GET /affichage/{mode}", s.setMode)
	mux.HandleFunc("GET /mot-de-passe-oublie", s.open(s.forgotPage))
	mux.HandleFunc("POST /mot-de-passe-oublie", s.open(s.forgot))
	mux.HandleFunc("GET /nouveau-mot-de-passe/{key}", s.open(s.resetPage))
	mux.HandleFunc("POST /nouveau-mot-de-passe/{key}", s.open(s.reset))
	mux.HandleFunc("GET /invitation/{secret}", s.open(s.invitePage))
	mux.HandleFunc("POST /invitation/{secret}", s.open(s.inviteAccept))
	mux.HandleFunc("GET /connexion/externe/{provider}", s.open(s.externalStart))
	mux.HandleFunc("GET /connexion/externe/{provider}/retour", s.open(s.externalReturn))
	mux.HandleFunc("POST /connexion/externe/{provider}/lien", s.siteTicket)
	mux.HandleFunc("POST /connexion/externe/{provider}/deconnexion", s.externalLogout)

	mux.HandleFunc("GET /{$}", s.member("", s.home))
	mux.HandleFunc("GET /services", s.member(tenant.SecServices, s.services))
	mux.HandleFunc("GET /services/{id}", s.member(tenant.SecServices, s.service))
	mux.HandleFunc("POST /services/{id}/redemarrer", s.member(tenant.SecRestart, s.serviceRestart))
	mux.HandleFunc("GET /statistiques", s.member(tenant.SecStatistics, s.statistics))
	mux.HandleFunc("GET /statistiques/{id}", s.member(tenant.SecStatistics, s.serviceUsage))
	mux.HandleFunc("POST /statistiques/{id}/alertes", s.member(tenant.SecStatistics, s.alertsSave))
	mux.HandleFunc("GET "+incidentsPath, s.member(tenant.SecServices, s.incidents))
	mux.HandleFunc("GET "+ticketsPath, s.member(ownerOnly, s.tickets))
	mux.HandleFunc("GET /historique", s.member(tenant.SecHistory, s.history))
	mux.HandleFunc("GET /sauvegardes", s.member(tenant.SecBackups, s.backups))
	mux.HandleFunc("POST /sauvegardes/{id}", s.member(tenant.SecBackupMake, s.backupMake))
	mux.HandleFunc("GET /sauvegardes/{id}/{backup}", s.member(tenant.SecBackups, s.backupPage))
	mux.HandleFunc("POST /sauvegardes/{id}/{backup}/restaurer", s.member(tenant.SecBackupRestore, s.backupAct(tenant.ActionRestore)))
	mux.HandleFunc("GET /sauvegardes/{id}/export", s.member(tenant.SecBackupDownload, s.exportPage))
	mux.HandleFunc("POST /sauvegardes/{id}/export", s.member(tenant.SecBackupDownload, s.exportAct))
	mux.HandleFunc("POST /sauvegardes/{id}/export/telecharger", s.member(tenant.SecBackupDownload, s.exportFetch))
	mux.HandleFunc("POST /sauvegardes/{id}/{backup}/telecharger", s.member(tenant.SecBackupDownload, s.backupAct(tenant.ActionDownload)))
	mux.HandleFunc("POST /sauvegardes/{id}/{backup}/proteger", s.member(tenant.SecBackupMake, s.backupAct(tenant.ActionLock)))
	mux.HandleFunc("POST /sauvegardes/{id}/{backup}/deproteger", s.member(tenant.SecBackupMake, s.backupAct(tenant.ActionUnlock)))
	mux.HandleFunc("POST /sauvegardes/{id}/{backup}/demander", s.member(ownerOnly, s.backupAsk))
	mux.HandleFunc("GET /protections", s.member(tenant.SecProtections, s.protections))
	mux.HandleFunc("GET /notifications", s.member("", s.notifications))
	mux.HandleFunc("POST /notifications", s.member("", s.markRead))
	// The handlers only find what tenant.Page.For opens to this access.
	mux.HandleFunc("GET /pages/{extension}", s.member("", s.extensionPage))
	mux.HandleFunc("POST /pages/{extension}", s.member("", s.extensionSend))
	mux.HandleFunc("GET /pages/{extension}/{path...}", s.member("", s.extensionPage))
	mux.HandleFunc("POST /pages/{extension}/{path...}", s.member("", s.extensionSend))
	mux.HandleFunc("GET /collaborateurs", s.member(ownerOnly, s.members))
	mux.HandleFunc("POST /collaborateurs", s.member(ownerOnly, s.invite))
	mux.HandleFunc("GET /collaborateurs/{id}", s.member(ownerOnly, s.memberPage))
	mux.HandleFunc("POST /collaborateurs/{id}", s.member(ownerOnly, s.memberSave))
	mux.HandleFunc("POST /collaborateurs/{id}/retirer", s.member(ownerOnly, s.memberRemove))
	mux.HandleFunc("POST /collaborateurs/invitations/{id}/annuler", s.member(ownerOnly, s.inviteCancel))
	mux.HandleFunc("GET /demandes", s.member(ownerOnly, s.requests))
	mux.HandleFunc("POST /demandes", s.member(ownerOnly, s.requestSend))
	mux.HandleFunc("POST /demandes/{id}/annuler", s.member(ownerOnly, s.requestCancel))
	mux.HandleFunc("GET /cessions", s.member(ownerOnly, s.handovers))
	mux.HandleFunc("POST /cessions", s.member(ownerOnly, s.handoverOffer))
	mux.HandleFunc("POST /cessions/{id}/confirmer", s.member(ownerOnly, s.handoverConfirm))
	mux.HandleFunc("POST /cessions/{id}/annuler", s.member(ownerOnly, s.handoverCancel))
	mux.HandleFunc("GET /cession/{secret}", s.member("", s.handoverPage))
	mux.HandleFunc("POST /cession/{secret}", s.member("", s.handoverAccept))
	mux.HandleFunc("GET /securite", s.member("", s.security))
	mux.HandleFunc("POST /securite/sessions", s.member("", s.sessionEnd))
	mux.HandleFunc("GET "+appPath, s.member("", s.appPage))
	mux.HandleFunc("POST "+appPath, s.member("", s.deviceAdd))
	mux.HandleFunc("POST "+appPath+"/choix", s.member("", s.pushChoice))
	mux.HandleFunc("POST "+appPath+"/essai", s.member("", s.deviceTry))
	mux.HandleFunc("POST "+appPath+"/retirer", s.member("", s.deviceRemove))
	mux.HandleFunc("POST "+passkeyPath, s.member("", s.passkeyAdd))
	mux.HandleFunc("POST "+passkeyPath+"/retirer", s.member("", s.passkeyRemove))
	mux.HandleFunc("GET /compte", s.member("", s.account))
	mux.HandleFunc("POST /compte/mot-de-passe", s.member("", s.changePassword))
	mux.HandleFunc("POST /compte/mail", s.member("", s.mailChoice))
	mux.HandleFunc("GET /compte/2fa", s.member("", s.factorPage))
	mux.HandleFunc("POST /compte/2fa/nouveau", s.member("", s.factorRedraw))
	mux.HandleFunc("POST /compte/2fa/activer", s.member("", s.factorEnable))
	mux.HandleFunc("POST /compte/2fa/codes", s.member("", s.factorCodes))
	mux.HandleFunc("POST /compte/2fa/retirer", s.member("", s.factorDisable))
	mux.HandleFunc("GET /compte/externe/{provider}", s.member("", s.externalLink))
	mux.HandleFunc("POST /compte/externe/{provider}/retirer", s.member("", s.externalUnlink))
	mux.HandleFunc("POST /compte/jetons", s.member("", s.tokenCreate))
	mux.HandleFunc("POST /compte/jetons/{id}/revoquer", s.member("", s.tokenRevoke))
	mux.HandleFunc("POST /espace", s.member("", s.switchAccess))
	mux.HandleFunc("/", s.open(func(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
		s.message(w, r, set, http.StatusNotFound, "Page introuvable", "Cette page n'existe pas.")
	}))

	root := http.NewServeMux()
	root.Handle("GET /static/", http.StripPrefix("/static/", cached(http.FileServerFS(static.Files()))))
	root.Handle("GET "+branding.Prefix, s.Brand.Handler())
	root.Handle("GET "+themePrefix+"{theme}/{mode}", cached(http.HandlerFunc(s.themeCSS)))
	root.HandleFunc("GET "+manifestPath, s.app(s.manifest))
	root.HandleFunc("GET "+workerPath, s.app(s.script("service-worker.js", "no-cache")))
	root.HandleFunc("GET "+scriptPath, s.app(s.script("app.js", "public, max-age=3600")))
	root.HandleFunc("GET "+iconPath+"{name}", s.app(s.appIcon))
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if _, err := s.Store.PortalSettings(ctx); err != nil {
			s.Logf("portal: readyz: %v", err)
			http.Error(w, "store unavailable", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	root.Handle("/api/", s.api())
	root.Handle("/", s.awake(mux))
	return s.guard(root), nil
}

func cached(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		next.ServeHTTP(w, r)
	})
}

// policy lets nothing run: see also look.allow.
const policy = "default-src 'none'; style-src 'self'; font-src 'self'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

// guard sets the security headers, limits each address and keeps a panic
// inside its request.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", policy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		if s.secure(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.Logf("portal: panic on %s: %v\n%s", r.Pattern, v, debug.Stack())
				http.Error(w, "erreur interne", http.StatusInternalServerError)
			}
		}()
		if !strings.HasPrefix(r.URL.Path, "/static/") && !strings.HasPrefix(r.URL.Path, branding.Prefix) &&
			!strings.HasPrefix(r.URL.Path, themePrefix) && !s.visits.Allow(s.clientIP(r), s.Now()) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "trop de requêtes, réessayez dans un instant", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) secure(r *http.Request) bool { return r.TLS != nil || s.BehindTLSProxy }

func (s *Server) clientIP(r *http.Request) string { return webkit.ClientIP(r, s.BehindTLSProxy) }

type openHandler func(w http.ResponseWriter, r *http.Request, set tenant.Settings)

// awake says at once that the database does not answer, on a page that asks
// again by itself. A form waits: what was typed must not be lost.
func (s *Server) awake(next http.Handler) http.Handler {
	pulse := webkit.PulseOf(s.Store)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if err := pulse.Check(r.Context()); err != nil {
				w.Header().Set("Refresh", "5")
				s.fail(w, r, tenant.Settings{}.With(s.Defaults), err)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// open serves a page that needs no account, while the portal is open.
func (s *Server) open(h openHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		set, err := s.Store.PortalSettings(r.Context())
		if err != nil {
			s.fail(w, r, set, err)
			return
		}
		set = set.With(s.Defaults)
		if !set.Open {
			s.message(w, r, set, http.StatusServiceUnavailable, "Espace client fermé", "Cet espace n'est pas ouvert pour le moment.")
			return
		}
		if r.Method == http.MethodPost && !s.form(w, r) {
			return
		}
		h(w, r, set)
	}
}

// form reads a form sent from our own pages.
func (s *Server) form(w http.ResponseWriter, r *http.Request) bool {
	if !webkit.SameOrigin(r) {
		http.Error(w, "origine refusée", http.StatusForbidden)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "formulaire invalide", http.StatusBadRequest)
		return false
	}
	return true
}

// visit is one request of a signed-in customer. Everything in it was read
// again for this very request.
type visit struct {
	set      tenant.Settings
	acc      tenant.Account
	sess     session
	accesses []tenant.Access // valid ones
	access   tenant.Access   // the one being looked at
	view     *tenant.View    // nil: their file could not be read, see missing
	spaces   []space
}

type space struct {
	ID, Name string
	Current  bool
}

type memberHandler func(w http.ResponseWriter, r *http.Request, v *visit)

// ownerOnly is the section of what a collaborator never does.
const ownerOnly = "owner"

// member serves a page or a form to a signed-in customer whose access
// opens the section ("" for any access).
func (s *Server) member(section string, h memberHandler) http.HandlerFunc {
	return s.open(func(w http.ResponseWriter, r *http.Request, set tenant.Settings) {
		sess, acc, err := s.signedIn(r, set)
		if err != nil {
			s.fail(w, r, set, err)
			return
		}
		if sess == nil {
			if r.Method == http.MethodPost {
				s.message(w, r, set, http.StatusForbidden, "Session expirée", "Reconnectez-vous, puis recommencez.")
				return
			}
			toLogin(w, r)
			return
		}
		if r.Method == http.MethodPost && !sess.checks(r.PostFormValue("csrf")) {
			s.message(w, r, set, http.StatusForbidden, "Formulaire expiré", "Rechargez la page, puis recommencez.")
			return
		}
		v := &visit{set: set, acc: acc, sess: *sess}
		if err := s.load(r.Context(), v); err != nil {
			s.fail(w, r, set, err)
			return
		}
		if len(v.accesses) == 0 {
			s.bare(w, r, http.StatusForbidden, set, "noaccess", barePage{Title: "Aucun accès", CSRF: sess.csrf, Email: acc.Email})
			return
		}
		if s.owesFactor(v) && !factorPath(r.URL.Path) {
			if r.Method == http.MethodPost {
				s.message(w, r, set, http.StatusForbidden, "Double authentification", "Activez-la d'abord : elle est obligatoire sur cet espace.")
				return
			}
			http.Redirect(w, r, factorURL, http.StatusSeeOther)
			return
		}
		s.proveDevice(r, v)
		if section == ownerOnly && !v.access.Owner || section != "" && section != ownerOnly && !v.access.Can(section) {
			s.render(w, r, http.StatusForbidden, "error", v, page{Title: "Accès refusé", Data: "Cette page n'est pas comprise dans votre accès. Le titulaire du compte peut le changer."})
			return
		}
		h(w, r, v)
	})
}

// load reads the accesses of the account and what the current one opens.
func (s *Server) load(ctx context.Context, v *visit) error {
	now := s.Now()
	var err error
	if v.accesses, err = tenant.ValidAccesses(ctx, s.Store, v.acc.ID, now); err != nil || len(v.accesses) == 0 {
		return err
	}
	i := max(0, slices.IndexFunc(v.accesses, func(a tenant.Access) bool { return a.ID == v.sess.access }))
	v.access = v.accesses[i]
	for _, a := range v.accesses {
		sp := space{ID: a.ID, Current: a.ID == v.access.ID}
		ix, err := s.index(ctx, a.Customer)
		if err != nil {
			return err
		}
		view, err := ix.View(a, now)
		if err == nil {
			sp.Name = view.Name
		} else if !errors.Is(err, tenant.ErrNoCustomer) {
			return err
		}
		if sp.Current && err == nil {
			v.view = view
		}
		v.spaces = append(v.spaces, sp)
	}
	return nil
}

// index reads what the console prepared for a customer, at most once per
// indexTTL.
func (s *Server) index(ctx context.Context, customer string) (*tenant.Index, error) {
	now := s.Now()
	s.cache.Lock()
	c, ok := s.cache.m[customer]
	s.cache.Unlock()
	if ok && now.Before(c.until) {
		return c.ix, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ix, err := s.Store.PortalCustomer(ctx, customer)
	if errors.Is(err, store.ErrNotFound) {
		ix, err = &tenant.Index{}, nil
	}
	if err != nil {
		return nil, err
	}
	s.cache.Lock()
	defer s.cache.Unlock()
	if len(s.cache.m) >= maxCached {
		maps.DeleteFunc(s.cache.m, func(_ string, c cachedIndex) bool { return !now.Before(c.until) })
	}
	if s.cache.m == nil || len(s.cache.m) >= maxCached {
		s.cache.m = map[string]cachedIndex{}
	}
	s.cache.m[customer] = cachedIndex{ix, now.Add(indexTTL)}
	return ix, nil
}

// audit writes to the same log as the console. Customers are named by
// their account id: an address can be asked to be erased, the log cannot.
func (s *Server) audit(r *http.Request, account, action, target string, step store.AuditStep, detail string) error {
	return s.auditOp(r, webkit.Token()[:12], account, action, target, step, detail)
}

// auditOp also takes the id shared by the entries of one operation.
func (s *Server) auditOp(r *http.Request, op, account, action, target string, step store.AuditStep, detail string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	err := s.Store.AppendAudit(ctx, store.AuditEvent{Time: s.Now().UTC(), Actor: "client:" + account, Action: action, Target: target, Step: step,
		OpID: op, Detail: detail})
	if err != nil {
		s.Logf("portal: audit: %v", err)
	}
	return err
}

// audited writes the intent, does the change, then writes its result.
// Without an audit log nothing is changed. Both entries have the same id:
// at the next start, an intent without a result is reported as interrupted.
func (s *Server) audited(r *http.Request, account, action, target, detail string, change func(context.Context) error) error {
	op := webkit.Token()[:12]
	if err := s.auditOp(r, op, account, action, target, store.StepIntent, detail); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
	defer cancel()
	step := store.StepDone
	err := change(ctx)
	if err != nil {
		step = store.StepFailed
	}
	s.auditOp(r, op, account, action, target, step, detail)
	return err
}

// --- rendering -----------------------------------------------------------------

type menuItem struct {
	Key, URL, Icon, Label, Section string
	Literal                        bool // Label comes from an extension: never translated
	Sub                            bool // under the entry before
}

var menu = []menuItem{
	{Key: "home", URL: "/", Icon: "dashboard", Label: "Accueil", Section: ""},
	{Key: "services", URL: "/services", Icon: "server", Label: "Mes services", Section: tenant.SecServices},
	{Key: "statistics", URL: "/statistiques", Icon: "chart", Label: "Mes statistiques", Section: tenant.SecStatistics},
	{Key: "backups", URL: "/sauvegardes", Icon: "archive", Label: "Mes sauvegardes", Section: tenant.SecBackups},
	{Key: "protections", URL: "/protections", Icon: "shield", Label: "Mes protections", Section: tenant.SecProtections},
	{Key: incidentsKey, URL: incidentsPath, Icon: "alert", Label: "Incidents", Section: tenant.SecServices},
	{Key: ticketsKey, URL: ticketsPath, Icon: "chat", Label: "Mes tickets", Section: ownerOnly},
	{Key: "members", URL: "/collaborateurs", Icon: "users", Label: "Mes collaborateurs", Section: ownerOnly},
	{Key: requestsKey, URL: "/demandes", Icon: "arrow", Label: "Mes demandes", Section: ownerOnly},
	{Key: handoversKey, URL: "/cessions", Icon: "arrow", Label: "Céder un service", Section: ownerOnly},
	{Key: historyKey, URL: "/historique", Icon: "clock", Label: "Historique", Section: tenant.SecHistory},
	{Key: securityKey, URL: "/securite", Icon: "lock", Label: "Sécurité", Section: ""},
	{Key: "notifications", URL: "/notifications", Icon: "megaphone", Label: "Mes notifications", Section: ""},
	{Key: appKey, URL: appPath, Icon: "phone", Label: "Application mobile", Section: ""},
}

func (v *visit) menu() []menuItem {
	return slices.DeleteFunc(slices.Clone(menu), func(m menuItem) bool {
		return m.Key == securityKey && !v.set.Security || m.Key == appKey && !v.set.App || m.Key == historyKey && !v.set.History || m.Key == ticketsKey && len(v.set.Tickets) == 0 || m.Key == incidentsKey && !v.set.Incidents || m.Key == requestsKey && !v.set.Requests && !v.set.BackupRequests || m.Key == handoversKey && !v.set.Handovers || m.Section == ownerOnly && !v.access.Owner || m.Section != "" && m.Section != ownerOnly && !v.access.Can(m.Section)
	})
}

// page is what the templates of signed-in pages receive.
type page struct {
	Title   string
	Desc    string
	Nav     string
	Literal bool // Title was written by someone: never translated
	Flash   *flash
	Data    any

	// filled by render
	Brand, Support, Version, CSRF, Path string
	Space                               string // the access open, see sameSpace
	Account                             tenant.Account
	Owner                               bool
	Menu                                []menuItem
	Links                               []tenant.Shortcut
	Spaces                              []space
	Unread                              int
	View                                *tenant.View
	look
}

// flash is the outcome of a form, shown once on the next page.
type flash struct {
	Tone   string // ok, bad
	Text   msg
	Secret string // a link or a token, shown once
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, code int, name string, v *visit, p page) {
	p.Brand, p.Support, p.Version, p.CSRF, p.Path = s.brand(v.set), v.set.Support, s.Version, v.sess.csrf, r.URL.Path
	p.Account, p.Owner, p.Spaces, p.View, p.look = v.acc, v.access.Owner, v.spaces, v.view, s.look(r, v.set)
	p.Space = v.access.ID
	p.Menu = append(v.menu(), s.extensionMenu(r.Context(), v, s.langOf(r))...)
	p.Links = v.set.Links
	if s.owesFactor(v) {
		p.Menu = nil // nothing in it would open
	}
	list, err := s.notices(r.Context(), v)
	if err != nil {
		s.Logf("portal: notices: %v", err)
	}
	for _, n := range list {
		if !n.Read {
			p.Unread++
		}
	}
	if p.Flash == nil {
		p.Flash = s.sessions.takeFlash(v.sess.id)
	}
	p.look.allow(w)
	s.execute(w, r, code, name, p)
}

func (s *Server) execute(w http.ResponseWriter, r *http.Request, code int, name string, data any) {
	var buf bytes.Buffer
	if err := s.pages[s.langOf(r)+"/"+name].Execute(&buf, data); err != nil {
		s.Logf("portal: render %s: %v", name, err)
		http.Error(w, "erreur interne", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", "Accept-Language, Cookie")
	w.WriteHeader(code)
	if r.Method != http.MethodHead {
		w.Write(buf.Bytes())
	}
}

// barePage is a page without the menu: sign-in, invitation, messages.
type barePage struct {
	Title, Text string
	Error       msg
	Email       string
	Next        string
	Challenge   string // sign-in waiting for its second factor
	Invite      string // secret of the link
	Exists      bool   // the invited address has an account already
	Name        string
	CSRF        string // set when signed in
	Providers   []tenant.Provider
	Unlock      *unlock // this phone may open its account by itself
	Mails       bool    // a forgotten password can be changed by e-mail

	Brand, Support, Version, Path string
	look
}

func (s *Server) bare(w http.ResponseWriter, r *http.Request, code int, set tenant.Settings, name string, p barePage) {
	p.Brand, p.Support, p.Version, p.Path, p.Providers = s.brand(set), set.Support, s.Version, r.URL.Path, set.Providers
	p.Mails = s.mails(set)
	p.look = s.look(r, set)
	p.look.allow(w)
	s.execute(w, r, code, name, p)
}

func (s *Server) message(w http.ResponseWriter, r *http.Request, set tenant.Settings, code int, title, text string) {
	s.bare(w, r, code, set, "message", barePage{Title: title, Text: text})
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, set tenant.Settings, err error) {
	s.Logf("portal: %s: %v", r.Pattern, err) // the pattern: an address may hold the secret of an invitation
	s.message(w, r, set, http.StatusServiceUnavailable, "Service indisponible", "Réessayez dans quelques instants.")
}

// brand is the name shown to customers: the title of the portal, otherwise
// the name of the hoster.
func (s *Server) brand(set tenant.Settings) string {
	return cmp.Or(set.Title, s.Brand.Current().Name, tenant.DefaultTitle)
}

func (s *Server) redirect(w http.ResponseWriter, r *http.Request, v *visit, to string, f *flash) {
	if f != nil {
		s.sessions.setFlash(v.sess.id, f, s.Now())
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}
