// Package web serves the Cairn console and its API: server-rendered HTML,
// one stylesheet, one small script for the search suggestions. Each page asks for a permission, which
// the account's roles give or not (store/perms.go). Actions
// need an account, a same-origin form with a CSRF token, and are written
// to the audit log.
package web

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/assistant"
	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/cflink"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/distribution"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/oidc"
	"github.com/kenyrb974/cairn/internal/probe"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/selfbackup"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
	"github.com/kenyrb974/cairn/internal/transfer"
	"github.com/kenyrb974/cairn/internal/turn"
	static "github.com/kenyrb974/cairn/internal/web/assets"
	"github.com/kenyrb974/cairn/internal/webkit"
)

//go:embed assets/templates assets/public
var assets embed.FS

// Server holds what the pages read. It is safe for concurrent use.
type Server struct {
	Store        store.Store
	SettingsPath string // finance.json, without Settings; empty hides the finance pages' figures
	Loc          *time.Location
	Now          func() time.Time
	Version      string
	Account      *store.AccountRights // nil: unknown
	Active       func() bool          // the background work is done here, see /activez
	// Operator reaches the live sources. Nil: the console only reads what
	// is stored, and the actions that need the sources are unavailable.
	Operator Operator
	// Settle is the wait before checking that a panel followed the billing.
	Settle time.Duration
	// RestartWatch is how long a restart is watched for; default 45 s,
	// under the usual minute of a reverse proxy.
	RestartWatch time.Duration
	// RestartSettle is how long a server must then stay up; default 25 s,
	// since a panel may give the same answer for 20 s.
	RestartSettle time.Duration
	// StaleAfter marks the inventory as old in the header.
	StaleAfter time.Duration
	// RefreshEvery is shown in the header when a background refresh runs.
	RefreshEvery time.Duration
	// Busy, when set, is shared with the scheduled tasks so that a task and
	// an action never touch the sources at the same time.
	Busy turn.Lock
	// Keys, shared the same way, reserves the servers a long operation works
	// on: no action on them meanwhile.
	Keys *turn.Keys
	// BehindTLSProxy: a reverse proxy terminates TLS in front of Cairn, so
	// cookies are marked Secure although the request arrives in plain HTTP,
	// and the visitor's address is the last one of X-Forwarded-For.
	BehindTLSProxy bool
	// Lang is the default language of the console, "fr" when empty; each
	// user can switch with the link at the bottom of the menu.
	Lang string
	Logf func(format string, args ...any)
	// RequireTOTP sends every account without two-factor login to the
	// page that turns it on, and refuses everything else until it is on.
	RequireTOTP bool
	// Alerts receives failed actions and each saved inventory (nil: none).
	Alerts *alert.Monitor
	// Settings changes the configuration (nil: only the files).
	Settings *settings.Manager
	// Scheduler runs the scheduled tasks (nil: none).
	Scheduler *tasks.Scheduler
	// Cloudflare links accounts from the network space (nil: it cannot).
	Cloudflare *cflink.Linker
	// AccountBox seals the two-factor secrets of the accounts, and the
	// access to a server that is imported. Nil keeps the first as they are
	// and refuses the second: only for the demo and the tests.
	AccountBox *secret.Box
	// Outside opens a server of another provider (nil: no import).
	Outside OutsideSource
	// Copier replaces the copy of databases (nil: the real one).
	Copier transfer.DatabaseCopier
	// PortalBox seals the client secrets of the customer portal, with a key
	// apart from that of the console (nil: no provider can be added).
	PortalBox *secret.Box
	// PortalOIDC checks a provider before it is saved.
	PortalOIDC *oidc.Client
	// Brand is how the console looks (nil: Cairn as it comes), Distribution
	// what this Cairn was packaged with (nil: nothing).
	Brand        *brand.Live
	Distribution *distribution.Distribution
	// Extensions installs and configures them; Running shows those that
	// run. Nil: none.
	Extensions *extension.Admin
	Running    *extension.Supervisor
	// SelfBackup saves Cairn itself (nil: it cannot).
	SelfBackup *selfbackup.Service
	// Automations applies the rules of the team (nil: none).
	Automations *automate.Engine
	// GitHub publishes extensions (nil: api.github.com).
	GitHub *extension.GitHub
	// CatalogueClient reads the catalogues (nil: the public Internet).
	CatalogueClient *http.Client
	// Jobs does the long works in the background (nil: the few that exist
	// run while the page waits).
	Jobs *jobs.Runner

	// Assistant calls the AI provider set in the console (nil: the real ones).
	Assistant *assistant.Client
	// Base, when it ends, makes the actions stop at their next step: Cairn
	// is being stopped. Nil: never.
	Base context.Context

	// Prober looks at the addresses to watch. Nil: over the network.
	Prober     probe.Prober
	checksOnce sync.Once
	checker    *probe.Runner

	watchOnce sync.Once
	watcher   *metrics.Watcher
	listening time.Time // when AlertUsage first looked at the agents
	netHeld   sync.Map  // the last certain state of each link between servers, by id

	pages        map[string]func() (*template.Template, error) // by language and name, see parseTemplates
	limiter      *limiter
	loginLimiter *limiter
	testLimiter  *limiter // tests of an address from the settings
	logLimiter   *limiter // searches in the logs
	sessions     sessions
	pulse        *webkit.Pulse // nil: this store has none
	challenges   challenges
	external     external
	busy         sync.Mutex // one action on the sources at a time
	status       statusState
	indexes      indexCache
	bg           sync.WaitGroup
	hadAccounts  atomic.Bool
	extUpdates   extUpdates
	catalogues   catalogueCache
	ticketCache  ticketCache
	explains     explains
}

// actionLock is held while an action touches the sources.
func (s *Server) actionLock() turn.Lock {
	if s.Busy != nil {
		return s.Busy
	}
	return &s.busy
}

// take reserves things for an action (nil: nothing else can use them).
func (s *Server) take() func(context.Context, ...string) (func(), error) {
	if s.Keys == nil {
		return nil
	}
	return s.Keys.Take
}

// Handler builds the HTTP handler. It fails if a template does not parse.
func (s *Server) Handler() (http.Handler, error) {
	s.sessions.store, _ = s.Store.(store.ConsoleSessionStore)
	s.pulse = webkit.PulseOf(s.Store)
	if s.Loc == nil {
		s.Loc = time.UTC
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.StaleAfter == 0 {
		s.StaleAfter = 24 * time.Hour
	}
	if s.RestartWatch == 0 {
		s.RestartWatch = 45 * time.Second
	}
	s.RestartSettle = cmp.Or(s.RestartSettle, 25*time.Second)
	if s.Logf == nil {
		s.Logf = func(string, ...any) {}
	}
	if bs, ok := s.Store.(brand.Store); ok && s.Brand == nil {
		s.Brand = &brand.Live{Store: bs, Logf: s.Logf}
	}
	if err := s.parseTemplates(); err != nil {
		return nil, err
	}
	if s.limiter == nil {
		s.limiter = newLimiter(10, 40)
	}
	if s.loginLimiter == nil {
		s.loginLimiter = newLimiter(5.0/60, 5) // 5 attempts, then one every 12 s
	}

	if s.logLimiter == nil {
		s.logLimiter = newLimiter(0.5, 20)
	}
	if s.testLimiter == nil {
		s.testLimiter = newLimiter(6.0/60, 10)
	}

	if s.external.client.Now == nil {
		s.external.client.Now = s.Now
	}

	const (
		cust = store.PermCustomers
		fin  = store.PermFinance
		infr = store.PermInfra
		netw = store.PermNetwork
	)
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static.Files()))))
	mux.HandleFunc("GET /connexion", s.loginPage)
	mux.HandleFunc("POST /connexion", s.login)
	mux.HandleFunc("POST /deconnexion", s.logout)
	mux.HandleFunc("GET /langue/{lang}", s.setLang)
	mux.HandleFunc("GET /compte", s.writer("", s.account))
	mux.HandleFunc("POST /compte", s.writer("", s.changePassword))
	mux.HandleFunc("POST /connexion/code", s.loginCode)
	mux.HandleFunc("GET /compte/2fa", s.writer("", s.totpSetup))
	mux.HandleFunc("POST /compte/2fa/nouveau", s.writer("", s.totpNew))
	mux.HandleFunc("POST /compte/2fa/activer", s.writer("", s.totpEnable))
	mux.HandleFunc("POST /compte/2fa/desactiver", s.writer("", s.totpDisable))
	mux.HandleFunc("POST /compte/2fa/codes", s.writer("", s.totpNewCodes))

	// Every account; each block of the dashboard asks for its permission.
	mux.HandleFunc("GET /{$}", s.dashboard)
	mux.HandleFunc("GET /changements", s.changes) // filtered by role
	mux.HandleFunc("GET /recherche", s.search)    // results filtered by role
	mux.HandleFunc("GET /recherche/suggestions", s.suggest)
	mux.HandleFunc("GET /anomalies", s.space(store.PermIssues, s.anomalies))
	s.jobRoutes(mux)
	s.transferRoutes(mux)
	s.runbookRoutes(mux)
	s.handoverRoutes(mux)
	mux.HandleFunc("GET "+proposalsPath, s.writer("", s.proposalsPage)) // filtered by role
	mux.HandleFunc("POST "+proposalsPath+"/{id}/approuver", s.writer("", s.proposalApprove))
	mux.HandleFunc("POST "+proposalsPath+"/{id}/refuser", s.writer("", s.proposalRefuse))

	// Facturation.
	mux.HandleFunc("GET /facturation/clients", s.space(cust, s.customers))
	mux.HandleFunc("GET /facturation/clients/{ref}", s.space(cust, s.customer))
	mux.HandleFunc("POST /facturation/clients/{ref}/espace/inviter", s.writer(cust, s.portalInvite))
	mux.HandleFunc("POST /facturation/clients/{ref}/espace/{id}/retirer", s.writer(cust, s.portalRevoke))
	mux.HandleFunc("POST /facturation/clients/{ref}/espace/{id}/mot-de-passe", s.writer(cust, s.portalPassword))
	mux.HandleFunc("POST /facturation/clients/{ref}/espace/{id}/2fa/retirer", s.writer(cust, s.portalTOTPOff))
	mux.HandleFunc("POST /facturation/clients/{ref}/espace/{id}/annuler", s.writer(cust, s.portalUninvite))
	mux.HandleFunc("GET /systeme/espace-client", s.space(store.PermUsers, s.portalPage))
	mux.HandleFunc("POST /systeme/espace-client", s.writer(store.PermUsers, s.portalSave))
	mux.HandleFunc("POST /systeme/espace-client/connexions", s.writer(store.PermUsers, s.portalAddProvider))
	s.portalThemeRoutes(mux)
	s.portalLetterRoutes(mux)
	mux.HandleFunc("POST /systeme/espace-client/mail", s.writer(store.PermUsers, s.portalMail))
	mux.HandleFunc("POST /systeme/espace-client/mail/retirer", s.writer(store.PermUsers, s.portalMailOff))
	mux.HandleFunc("POST /systeme/espace-client/site", s.writer(store.PermUsers, s.portalAddSite))
	mux.HandleFunc("POST /systeme/espace-client/connexions/{id}", s.writer(store.PermUsers, s.portalChangeProvider))
	mux.HandleFunc("POST /systeme/espace-client/connexions/{id}/retirer", s.writer(store.PermUsers, s.portalRemoveProvider))
	mux.HandleFunc("GET /facturation/services", s.space(cust, s.services))
	mux.HandleFunc("GET /facturation/services/{ref}", s.space(cust, s.service))
	mux.HandleFunc("GET /facturation/services/{ref}/{op}", s.writer(cust, s.actionPlan))
	mux.HandleFunc("POST /facturation/services/{ref}/{op}", s.writer(cust, s.actionRun))
	mux.HandleFunc("GET /facturation/croissance", s.space(cust, s.growth)) // amounts: finance only
	mux.HandleFunc("GET /facturation/rentabilite", s.space(fin, s.financeReport))
	mux.HandleFunc("GET /facturation/rentabilite.csv", s.space(fin, s.financeReportCSV))
	mux.HandleFunc("GET /facturation/livre", s.space(fin, s.ledger))
	mux.HandleFunc("GET /facturation/livre.csv", s.space(fin, s.ledgerCSV))
	mux.HandleFunc("GET /facturation/livre/nouvelle", s.writer(fin, s.entryForm))
	mux.HandleFunc("POST /facturation/livre/nouvelle", s.writer(fin, s.entryAdd))
	mux.HandleFunc("GET /facturation/livre/{seq}/annuler", s.writer(fin, s.cancelForm))
	mux.HandleFunc("POST /facturation/livre/{seq}/annuler", s.writer(fin, s.cancelEntry))
	s.refundRoutes(mux)
	mux.HandleFunc("GET "+invoicesPath, s.space(fin, s.invoices))
	s.billRoutes(mux) // à payer, impayés, règlements
	s.bankRoutes(mux)
	s.pricingRoutes(mux) // offres et prix, cotisations
	s.cashRoutes(mux)    // trésorerie, contrôles
	s.monthlyRoutes(mux)
	s.churnRoutes(mux) // résiliations, simulation
	s.needsRoutes(mux) // rentabilité par machine, besoins en matériel
	mux.HandleFunc("POST /facturation/import", s.writer(fin, s.syncPayments))

	// Infra.
	s.manualRoutes(mux)
	mux.HandleFunc("GET /infra/capacite", s.space(infr, s.capacity))
	mux.HandleFunc("GET "+performancePath, s.space(infr, s.performance))
	mux.HandleFunc("GET "+stopsPath, s.space(infr, s.stopsPage))
	mux.HandleFunc("GET "+agentsPath, s.space(infr, s.agents))
	mux.HandleFunc("POST "+agentsPath, s.writer(infr, s.agentCreate))
	mux.HandleFunc("POST "+agentsPath+"/{id}/revoquer", s.writer(infr, s.agentRevoke))
	s.netguardRoutes(mux)
	mux.HandleFunc("GET "+performancePath+"/{ref}", s.space(infr, s.performanceOf))
	mux.HandleFunc("GET /infra/serveurs", s.space(infr, s.servers))
	mux.HandleFunc("GET /infra/serveurs/{ref}", s.space(infr, s.server))
	mux.HandleFunc("GET /infra/serveurs/{ref}/redemarrer", s.writer(infr, s.restartPlan))
	mux.HandleFunc("POST /infra/serveurs/{ref}/redemarrer", s.writer(infr, s.restartRun))
	mux.HandleFunc("GET /infra/nodes", s.space(infr, s.infrastructure))
	mux.HandleFunc("GET /infra/nodes/{ref}", s.space(infr, s.nodeImpact))
	mux.HandleFunc("GET "+mapPath, s.space(infr, s.dependMap))
	mux.HandleFunc("GET /infra/nodes/{ref}/clients.csv", s.space(infr, s.nodeImpactCSV))
	mux.HandleFunc("GET /infra/sauvegardes", s.space(infr, s.backups))
	mux.HandleFunc("GET "+logsPath, s.space(store.PermLogs, s.logsPage))
	mux.HandleFunc("POST /infra/actualiser", s.writer(infr, s.refresh))

	// Réseau.
	mux.HandleFunc("GET /reseau", s.space(netw, s.network))
	mux.HandleFunc("GET /reseau/domaines/{host}", s.space(netw, s.hostPage))
	mux.HandleFunc("POST /reseau/domaines/{host}", s.writer(netw, s.hostAssign))
	mux.HandleFunc("GET /reseau/tunnels/{ref}", s.space(netw, s.tunnelPage))
	mux.HandleFunc("GET /reseau/expirations", s.space(netw, s.expiries))
	mux.HandleFunc("GET /reseau/cloudflare", s.space(netw, s.cloudflarePage))
	mux.HandleFunc("POST /reseau/cloudflare", s.writer(netw, s.cloudflareLink))
	mux.HandleFunc("POST /reseau/cloudflare/{name}/retirer", s.writer(netw, s.cloudflareUnlink))

	s.addressRoutes(mux)
	s.checkRoutes(mux)

	// Système.
	mux.HandleFunc("GET /systeme/journal", s.space(store.PermAudit, s.audit))
	mux.HandleFunc("GET /systeme/sources", s.space(store.PermSources, s.sources))
	mux.HandleFunc("GET /systeme/api", s.space(store.PermTokens, s.apiDocs))
	mux.HandleFunc("GET /systeme/jetons", s.space(store.PermTokens, s.tokens))
	mux.HandleFunc("POST /systeme/jetons", s.writer(store.PermTokens, s.tokenCreate))
	mux.HandleFunc("POST /systeme/jetons/{id}/revoquer", s.writer(store.PermTokens, s.tokenRevoke))
	mux.HandleFunc("GET /systeme/comptes", s.space(store.PermUsers, s.users))
	mux.HandleFunc("POST /systeme/comptes", s.writer(store.PermUsers, s.userCreate))
	mux.HandleFunc("GET /systeme/comptes/{name}/roles", s.writer(store.PermUsers, s.userRoles))
	mux.HandleFunc("POST /systeme/comptes/{name}/roles", s.writer(store.PermUsers, s.userSetRoles))
	mux.HandleFunc("POST /systeme/comptes/{name}/desactiver", s.writer(store.PermUsers, s.userDisable))
	mux.HandleFunc("POST /systeme/comptes/{name}/mot-de-passe", s.writer(store.PermUsers, s.userReset))
	mux.HandleFunc("POST /systeme/comptes/{name}/2fa/retirer", s.writer(store.PermUsers, s.userTOTPOff))

	s.ticketRoutes(mux)   // Support
	s.externalRoutes(mux) // connexion par un fournisseur
	s.settingsRoutes(mux) // Configuration
	s.appearanceRoutes(mux)
	s.selfBackupRoutes(mux)
	s.statusRoutes(mux) // Communication
	s.incidentRoutes(mux)
	s.slaRoutes(mux)
	s.extensionRoutes(mux)
	s.automationRoutes(mux)
	s.assistantRoutes(mux)

	// Addresses of earlier versions, for bookmarks.
	for old, now := range legacyPaths {
		mux.Handle("GET "+old, legacyRedirect(old, now))
		mux.Handle("GET "+old+"/", legacyRedirect(old, now))
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "méthode non permise", http.StatusMethodNotAllowed)
			return
		}
		s.notFound(w, r)
	})

	root := http.NewServeMux()
	root.Handle("/api/", s.apiHandler()) // bearer tokens, not console sessions
	root.Handle("GET "+brand.Prefix, s.Brand.Handler())
	root.HandleFunc("GET "+manifestPath, s.manifest)
	root.HandleFunc("GET "+appIconPath+"{size}", s.appIcon)
	root.HandleFunc("POST /hooks/{id}/{name}/{token}", s.extensionHook) // the address is the secret
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})
	// /healthz: the process answers. /readyz: its database does too.
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if p, ok := s.Store.(interface{ Ping(context.Context) error }); ok {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			if err := p.Ping(ctx); err != nil {
				s.Logf("web: readyz: %v", err)
				http.Error(w, "store unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		w.Write([]byte("ok\n"))
	})
	// /activez: this Cairn does the background work. A load balancer sends
	// visitors here first, because extensions only run on this one.
	root.HandleFunc("GET /activez", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if s.Active != nil && !s.Active() {
			http.Error(w, "standby", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok\n"))
	})
	console, err := s.statusHandler(s.identify(mux)) // /statut, open when published
	if err != nil {
		return nil, err
	}
	root.Handle("/", console)
	return mounted(securityHeaders(s.recoverer(root))), nil
}

// legacyPaths: old address prefix -> new one.
var legacyPaths = map[string]string{
	"/clients":        "/facturation/clients",
	"/services":       "/facturation/services",
	"/finance/livre":  "/facturation/livre",
	"/finance":        "/facturation/rentabilite",
	"/serveurs":       "/infra/serveurs",
	"/infrastructure": "/infra/nodes",
	"/journal":        "/systeme/journal",
	"/sources":        "/systeme/sources",
	"/api-docs":       "/systeme/api",
}

func legacyRedirect(old, now string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := *r.URL
		u.Path = now + strings.TrimPrefix(r.URL.Path, old)
		u.RawPath = ""
		if r.URL.RawPath != "" {
			u.RawPath = now + strings.TrimPrefix(r.URL.RawPath, old)
		}
		switch u.Path { // the two CSV exports were renamed too
		case "/facturation/rentabilite/rapport.csv":
			u.Path, u.RawPath = "/facturation/rentabilite.csv", ""
		}
		http.Redirect(w, r, u.RequestURI(), http.StatusMovedPermanently)
	})
}

const csp = "default-src 'none'; style-src 'self'; font-src 'self'; img-src 'self' data:; manifest-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

// cspSuggest also lets static/suggest.js run and ask Cairn. Only the pages
// of a logged-in account have it: the login page, the status page and a
// console without accounts run no script.
const cspSuggest = csp + "; script-src 'self'; connect-src 'self'"

// securityHeaders: no script may run, nothing may frame the console.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.Logf("web: panic on %s: %v", r.URL.Path, v)
				http.Error(w, "erreur interne", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		next.ServeHTTP(w, r)
	})
}

// --- rendering -------------------------------------------------------------

// view is what every template receives.
type view struct {
	Title    string
	Desc     string // one plain sentence under the title of a menu page
	Needs    string // what connecting a system would add here, when none is
	Nav      string // active menu entry
	Crumbs   []crumb
	Snapshot snapshotInfo
	Version  string
	Refresh  string
	Year     int
	Viewer   *viewer
	Flash    *flash
	Adds     []pageAdd         // what can be added from this page
	Back     string            // this page's path, for forms that come back to it
	Path     string            // the address asked for
	Blocks   []extensionWidget // of extensions, on the page of one thing
	Data     any
}

// flash is the outcome of an action, shown once on the next page.
type flash struct {
	Tone   string // ok, warn, error
	Title  string
	Lines  []string
	Secret string // a token or password shown once
}

type crumb struct {
	Label string
	URL   string
}

type snapshotInfo struct {
	Present bool
	At      time.Time
	Age     string
	Stale   bool
	Errors  int
	Kept    []core.SourceInfo  // sources in error, shown as they were
	Kinds   map[core.Kind]bool // areas with at least one source
}

func (s *Server) parseTemplates() error {
	s.pages = map[string]func() (*template.Template, error){}
	entries, err := fs.Glob(assets, "assets/templates/*.html")
	if err != nil {
		return err
	}
	const login = "login" // standalone page, without the sidebar
	sources := map[string]string{}
	shared, pages := []string{"layout"}, []string{}
	for _, path := range entries {
		b, err := fs.ReadFile(assets, path)
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(strings.TrimPrefix(path, "assets/templates/"), ".html")
		sources[name] = string(b)
		switch {
		case strings.HasPrefix(name, "inc_"):
			shared = append(shared, name)
		case name != "layout" && name != login:
			pages = append(pages, name)
		}
	}
	for _, lang := range languages {
		parse := func(t *template.Template, names ...string) (*template.Template, error) {
			for _, name := range names {
				if _, err := t.New(name + ".html").Parse(translatedTemplate(sources[name], lang)); err != nil {
					return nil, fmt.Errorf("template %s (%s): %w", name, lang, err)
				}
			}
			return t, nil
		}
		// What every page has is parsed once, then copied. Each page is made
		// the first time it is asked for: a copy of all of them, in every
		// language, costs a tenth of a second and memory that few pages use.
		// TestEveryTemplate makes them all.
		base := sync.OnceValues(func() (*template.Template, error) {
			return parse(template.New("base").Funcs(s.funcsFor(lang)), shared...)
		})
		s.pages[lang+"/"+login] = sync.OnceValues(func() (*template.Template, error) {
			t, err := parse(template.New("base").Funcs(s.funcsFor(lang)), login, "inc_lang")
			if err != nil {
				return nil, err
			}
			return t.Lookup(login + ".html"), nil
		})
		for _, name := range pages {
			s.pages[lang+"/"+name] = sync.OnceValues(func() (*template.Template, error) {
				b, err := base()
				if err != nil {
					return nil, err
				}
				t, err := b.Clone()
				if err != nil {
					return nil, err
				}
				if _, err := parse(t, name); err != nil {
					return nil, err
				}
				return t.Lookup("layout.html"), nil
			})
		}
	}
	return nil
}

// page gives a template ready to use.
func (s *Server) page(lang, name string) (*template.Template, error) {
	build, ok := s.pages[lang+"/"+name]
	if !ok {
		return nil, fmt.Errorf("no template %q", name)
	}
	return build()
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, v view) {
	t, err := s.page(s.langOf(r), page)
	if err != nil {
		s.Logf("web: %v", err)
		http.Error(w, "erreur interne", http.StatusInternalServerError)
		return
	}
	v.Version = s.Version
	v.Path = r.URL.Path
	v.Year = s.Now().In(s.Loc).Year()
	if v.Back == "" {
		v.Back = r.URL.Path
	}
	v.Viewer = viewerOf(r)
	if v.Viewer == nil {
		v.Viewer = &viewer{Anonymous: true}
	}
	v.Viewer.hidden, v.Viewer.Links = s.menuOf(v.Viewer)
	v.Viewer.screens = s.extensionNav(v.Viewer, s.langOf(r))
	if open, past, err := s.proposals(r.Context(), v.Viewer); err != nil {
		s.Logf("web: demandes : %v", err)
	} else {
		v.Viewer.Asks, v.Viewer.asked = len(open), len(open)+len(past) > 0
	}
	if v.Desc == "" && status == http.StatusOK {
		v.Desc = navDesc(r.URL.Path)
	}
	if status == http.StatusOK {
		v.Needs = s.needs(v.Nav, v.Snapshot.Kinds)
		v.Adds = s.pageAdds(r.URL.Path, v.Viewer)
	}
	if v.Viewer.sessionID != "" && v.Flash == nil {
		v.Flash = s.sessions.takeFlash(v.Viewer.sessionID)
	}
	if every := s.refreshEvery(); every > 0 {
		v.Refresh = humanDuration(every)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, v); err != nil {
		s.Logf("web: render %s: %v", page, err)
		http.Error(w, "erreur interne", http.StatusInternalServerError)
		return
	}
	if !v.Viewer.Anonymous {
		w.Header().Set("Content-Security-Policy", cspSuggest)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		w.Write(labelTables(buf.Bytes()))
	}
}

// storeDown says that the database does not answer. The page asks again by
// itself, except in the middle of a sign-in, which only works once.
func (s *Server) storeDown(w http.ResponseWriter, r *http.Request) {
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !strings.HasPrefix(r.URL.Path, "/connexion/") {
		w.Header().Set("Refresh", "5")
	}
	s.renderBare(w, r, http.StatusServiceUnavailable, loginData{Down: true})
}

// renderBare renders the login page.
func (s *Server) renderBare(w http.ResponseWriter, r *http.Request, status int, d loginData) {
	if !d.NoAccount && !d.Down && d.Challenge == "" && d.Continue == "" {
		d.External = s.externalLinks(d.Next)
	}
	var buf bytes.Buffer
	t, err := s.page(s.langOf(r), "login")
	if err == nil {
		err = t.Execute(&buf, view{Title: "Connexion", Path: r.URL.Path, Version: s.Version, Data: d})
	}
	if err != nil {
		s.Logf("web: render login: %v", err)
		http.Error(w, "erreur interne", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		w.Write(buf.Bytes())
	}
}

type errorData struct {
	Message string
	Hint    string
	Roles   []string // roles that open the page
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusNotFound, "error", view{Title: "Page introuvable", Data: errorData{
		Message: "Cette page n'existe pas, ou l'objet n'est plus dans le dernier inventaire.",
	}})
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.Logf("web: %s: %v", r.URL.Path, err)
	s.render(w, r, http.StatusInternalServerError, "error", view{Title: "Erreur", Data: errorData{
		Message: "La page n'a pas pu être construite.",
		Hint:    "Le détail est dans le journal du serveur cairn web.",
	}})
}

// --- data access -----------------------------------------------------------

// loadInventory returns the last saved inventory, or an empty one.
func (s *Server) loadInventory(ctx context.Context) (*core.Inventory, snapshotInfo, error) {
	inv, err := s.Store.LatestInventory(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return s.withManual(&core.Inventory{}), snapshotInfo{}, nil
	}
	if err != nil {
		return nil, snapshotInfo{}, err
	}
	inv = s.indexes.complete(inv, s) // an entry shows at once, without reading the sources again
	age := s.Now().Sub(inv.CollectedAt)
	return inv, snapshotInfo{
		Present: true,
		At:      inv.CollectedAt,
		Age:     humanDuration(age),
		Stale:   age > s.StaleAfter,
		Errors:  len(inv.Errors),
		Kept:    keptSources(inv),
		Kinds:   kindsOf(inv),
	}, nil
}

func keptSources(inv *core.Inventory) (out []core.SourceInfo) {
	for _, src := range inv.Sources {
		if !src.KeptAt.IsZero() {
			out = append(out, src)
		}
	}
	return out
}

// refreshEvery is the interval between two readings of the sources; 0 when
// it is not regular.
func (s *Server) refreshEvery() time.Duration {
	if s.Settings == nil {
		return s.RefreshEvery
	}
	if inv := s.Settings.State().Tasks.Inventory; inv != nil && !inv.Disabled {
		return tasks.Interval(inv.Schedule)
	}
	return 0
}

func (s *Server) ledgerStore() (finance.LedgerStore, bool) {
	ls, ok := s.Store.(finance.LedgerStore)
	return ls, ok
}

// settings is read on each request so that edits to finance.json show
// without a restart.
func (s *Server) settings() (*finance.Settings, error) {
	if s.Settings != nil {
		f, err := s.Settings.Finance()
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return s.Settings.State().WithMachineCosts(f), nil
	}
	if s.SettingsPath == "" {
		return nil, nil
	}
	if _, err := os.Stat(s.SettingsPath); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return finance.LoadSettings(s.SettingsPath)
}
