package cli

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
	"github.com/kenyrb974/cairn/internal/transfer"
	"github.com/kenyrb974/cairn/internal/web"
)

func init() {
	register(command{
		name:    "web",
		summary: "serve the web console and API (spaces per role, confirmed and audited actions)",
		setup:   webSetup,
	})
}

func webSetup(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	listen := fs.String("listen", "127.0.0.1:8080", "address to listen on; anything but localhost needs -tls-cert, -tls-key and at least one account (cairn user add)")
	financePath := fs.String("finance", "finance.json", "finance settings file (optional)")
	tz := fs.String("tz", "Europe/Paris", "time zone used to display dates")
	refresh := fs.Duration("refresh", 15*time.Minute, "collect and save the inventory at this interval, unless a scheduled task does (0: only read what `cairn inventory -save` stored)")
	stale := fs.Duration("stale", 24*time.Hour, "warn when the inventory is older than this")
	certFile := fs.String("tls-cert", "", "TLS certificate (PEM)")
	keyFile := fs.String("tls-key", "", "TLS private key (PEM)")
	tasksFile := fs.String("tasks", "", "run the scheduled tasks of this file (e.g. tasks.json) next to the console; tasks set in the console win")
	lang := fs.String("lang", "fr", "default language of the console: fr or en (each user can switch at the bottom of the menu)")
	tlsProxy := fs.Bool("tls-proxy", false, "a reverse proxy in front of Cairn terminates TLS: allow plain HTTP on a network address (in a container, for example) and mark cookies Secure; accounts are still required")
	require2FA := fs.Bool("require-2fa", false, "every account must turn on two-factor login (Mon compte) before using the console")
	panelSource := fs.String("panel-gateway-source", "", "inventory source allowed to delegate extension pages; requires the other panel-gateway flags")
	panelExtension := fs.String("panel-gateway-extension", "", "single extension allowed through the panel gateway")
	panelCustomerSource := fs.String("panel-gateway-customer-source", "", "billing system:instance whose customer IDs match panel owners' external IDs")
	panelKeyEnv := fs.String("panel-gateway-key-env", "", "environment variable holding a dedicated gateway key (at least 32 bytes)")
	return func(env Env) error {
		var panelGateway *web.PanelGateway
		if *panelSource != "" || *panelExtension != "" || *panelKeyEnv != "" || *panelCustomerSource != "" {
			key := env.Getenv(*panelKeyEnv)
			if *panelSource == "" || *panelExtension == "" || *panelKeyEnv == "" || len(key) < 32 || len(strings.Split(*panelCustomerSource, ":")) != 2 || strings.HasPrefix(*panelCustomerSource, ":") || strings.HasSuffix(*panelCustomerSource, ":") {
				return errors.New("panel gateway requires source, customer-source (system:instance), extension and a dedicated key of at least 32 bytes")
			}
			panelGateway = &web.PanelGateway{Source: *panelSource, CustomerSource: *panelCustomerSource, Extension: *panelExtension, Key: key}
		}
		useTLS := *certFile != "" || *keyFile != ""
		if useTLS && (*certFile == "" || *keyFile == "") {
			return errors.New("-tls-cert and -tls-key go together")
		}
		if *lang != "fr" && *lang != "en" {
			return fmt.Errorf("-lang %q: fr or en", *lang)
		}
		if useTLS && *tlsProxy {
			return errors.New("-tls-proxy is for a reverse proxy that terminates TLS: drop -tls-cert and -tls-key, or drop -tls-proxy")
		}
		if err := checkListen(*listen, useTLS || *tlsProxy, true); err != nil {
			return err
		}
		if *refresh != 0 && *refresh < time.Minute {
			return errors.New("-refresh must be at least 1m: the sources have rate limits")
		}
		given := map[string]bool{}
		fs.Visit(func(fl *flag.Flag) { given[fl.Name] = true })
		var tasksCfg *tasks.Config
		var err error
		if *tasksFile != "" {
			if tasksCfg, err = tasks.LoadConfig(*tasksFile); err != nil {
				return err
			}
			if given["refresh"] && *refresh > 0 && tasksCfg.Inventory != nil && !tasksCfg.Inventory.Disabled {
				return errors.New("-refresh and the inventory task of -tasks do the same thing: keep one")
			}
		}
		sess, err := f.open(env)
		if err != nil {
			return err
		}
		if !given["tz"] {
			*tz = sess.dist.TimeZone(*tz)
		}
		if !given["lang"] {
			*lang = sess.dist.Lang(*lang)
		}
		loc, err := time.LoadLocation(*tz)
		if err != nil {
			return fmt.Errorf("time zone %q: %w", *tz, err)
		}
		if tasksCfg == nil {
			// An option of the command wins over the distribution.
			if tasksCfg = sess.dist.Tasks(); tasksCfg != nil && given["refresh"] {
				tasksCfg.Inventory = nil
			}
		}
		openCtx, cancelOpen := context.WithTimeout(context.Background(), 30*time.Second)
		st, err := openStore(openCtx, env, sess.cfg)
		cancelOpen()
		if err != nil {
			return err
		}
		defer st.Close(context.Background())

		logf := func(format string, args ...any) {
			fmt.Fprintf(env.Err, "%s "+format+"\n", append([]any{time.Now().Format("2006-01-02 15:04:05")}, args...)...)
		}
		if env.Getenv("CAIRN_WEB_PASSWORD") != "" {
			logf("CAIRN_WEB_PASSWORD n'est plus utilisé : la console a des comptes (cairn user add).")
		}
		sess.logf = logf
		loadCtx, cancelLoad := context.WithTimeout(context.Background(), 30*time.Second)
		err = sess.attach(loadCtx, st, env, settingsFiles{tasks: tasksCfg, finance: *financePath, refresh: *refresh})
		cancelLoad()
		if err != nil {
			return err
		}
		if sess.settings == nil {
			return errors.New("this store cannot hold the settings of the console")
		}
		busy := sharedTurn(st, logf) // one action or task on the sources at a time
		keys := sharedKeys(st, logf)
		// The monitor and the scheduler always exist: a channel or a task may
		// be added from the console at any time.
		alerts := &alert.Monitor{Now: time.Now, Logf: logf, App: sess.brand.Name}
		alerts.Memory, _ = st.(alert.Memory)
		runs, _ := st.(store.TaskRunStore)
		sched := &tasks.Scheduler{Store: st, Lock: busy, Timeout: 10 * time.Minute, Logf: logf, Alerts: alerts, Runs: runs}
		saver := sess.selfBackupService(env, st, selfBackupFlags{config: f.config, finance: *financePath, tasks: cmp.Or(*tasksFile, defaultTasks)})
		var ext *extension.Supervisor // set below, before anything reads a source
		sess.books = func() []finance.PaymentSource {
			if ext == nil {
				return nil
			}
			return ext.Books()
		}
		apply := func(_ context.Context, state *settings.State) error {
			sess.apply(state)
			c := state.AlertConfig()
			alerts.Configure(c.Notifiers(), c.RepeatEvery)
			for _, p := range state.Problems {
				logf("réglage illisible : %s", p)
			}
			deps := sessionDeps(sess, st, alerts, *financePath, 3*time.Second)
			if saver != nil {
				deps.SelfBackup = saver.Run
				deps.RestoreTest = func(ctx context.Context) (string, error) { return saver.Test(ctx, nil) }
			}
			list, err := tasks.Build(state.Tasks, deps)
			if err != nil {
				return err
			}
			sched.Set(list)
			return nil
		}
		if err := apply(context.Background(), sess.settings.State()); err != nil {
			return err
		}
		sess.settings.OnChange = apply
		srv := &web.Server{Store: st, Settings: sess.settings, Scheduler: sched, Loc: loc, Version: Version, StaleAfter: *stale,
			PanelGateway: panelGateway,
			Logf:         logf, Operator: liveOperator{sess}, Settle: 3 * time.Second, Busy: busy, Keys: keys, BehindTLSProxy: *tlsProxy, Lang: *lang,
			RequireTOTP: *require2FA, Alerts: alerts, Cloudflare: sess.linker,
			AccountBox: sess.settings.Box, Outside: outsideSources(transfer.PublicTransport()), PortalBox: portalBox(env, f.config), Brand: sess.brand, Distribution: sess.dist, SelfBackup: saver}
		if js, ok := st.(store.JobStore); ok {
			srv.Jobs = &jobs.Runner{Store: js, Lock: busy, Keys: keys, Now: time.Now, Logf: logf, Limits: srv.JobLimits}
		}
		base, cancelBase := context.WithCancel(context.Background())
		defer cancelBase()
		srv.Base = base
		sealCtx, cancelSeal := context.WithTimeout(base, 30*time.Second)
		if err := srv.SealAccounts(sealCtx); err != nil {
			logf("secrets de double authentification laissés en clair dans MongoDB : %v", err)
		}
		cancelSeal()
		if es, ok := st.(extension.Store); ok {
			srv.Extensions = sess.extensionAdmin(es, env)
			ext = &extension.Supervisor{Store: es, Dir: srv.Extensions.Dir, Version: Version, Secrets: srv.Extensions.Secrets,
				Alerts: srv.Alerts, Logf: logf, Zone: *tz, AllowUnconfined: sess.cfg.Extensions.AllowUnconfined}
			ext.Portal, _ = st.(extension.PortalStore)
			srv.Extensions.Wake, srv.Extensions.Cut = ext.Wake, ext.Cut
			srv.Running = ext
			instCtx, cancelInst := context.WithTimeout(context.Background(), 5*time.Minute)
			sess.dist.Install(instCtx, srv.Extensions, logf)
			cancelInst()
			if as, ok := st.(automate.Store); ok {
				srv.Automations = &automate.Engine{Store: as, Inventory: st.LatestInventory, Loc: loc, Logf: logf, Channels: alerts.Names, Issue: web.RuleText,
					Send: func(ctx context.Context, channel string, m automate.Message) error {
						return alerts.SendTo(ctx, channel, alert.Event{Kind: alert.KindRule, Title: m.Title, Lines: m.Lines, Resolved: m.Resolved})
					}}
				srv.Automations.Open = srv.OpenRunbook
				srv.Automations.Actions = srv.RuleActions()
				if ms, ok := st.(metrics.Store); ok {
					srv.Automations.Samples, srv.Automations.Metrics = automate.FromUsage(ms, time.Now), automate.UsageMetrics
				}
				ext.Listen = srv.Automations.Publish
			}
		}
		if srv.Jobs != nil {
			srv.RegisterJobs() // once the extensions are known
		}
		hasCtx, cancelHas := context.WithTimeout(context.Background(), 30*time.Second)
		hasAccounts, err := srv.HasAccounts(hasCtx)
		cancelHas()
		if err != nil {
			return fmt.Errorf("accounts: %w", err)
		}
		if err := checkListen(*listen, useTLS || *tlsProxy, hasAccounts); err != nil {
			return err
		}
		srv.Account = accountRights(st, logf)
		turn := newDuty(st, logf)
		srv.Active = turn.Active
		h, err := srv.Handler()
		if err != nil {
			return err
		}

		defer keepBeat(st, turn, logf)()
		defer turn.release() // the loops below have ended
		ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
		defer stop()
		var loops sync.WaitGroup
		loops.Go(func() {
			sess.settings.Follow(ctx, followEvery, func(err error) {
				if err != nil {
					logf("réglages : changements non lus : %v", err)
					return
				}
				logf("réglages : changement fait ailleurs, appliqué ici")
			})
		})
		loops.Go(func() {
			if !turn.take(ctx) {
				return
			}
			loops.Go(func() { turn.keep(ctx) })
			// What was set on the other one a moment ago counts here too.
			if _, err := sess.settings.CatchUp(ctx); err != nil && ctx.Err() == nil {
				logf("réglages : changements non lus : %v", err)
			}
			if turn.after != "" && turn.after != turn.host {
				srv.Alerts.Takeover(ctx, turn.after, turn.host)
			}
			reportInterrupted(st, srv.Alerts, logf)
			if ps, ok := st.(interface{ PublishPortal(context.Context) error }); ok { // an update may change what the portal reads
				if err := ps.PublishPortal(ctx); err != nil && ctx.Err() == nil {
					logf("espace client : données non préparées, nouvel essai à la prochaine lecture de l'inventaire : %v", err)
				}
			}
			loops.Go(func() { srv.WatchStatus(ctx) }) // availability shown on the status page
			loops.Go(func() { srv.WatchChecks(ctx) })
			loops.Go(func() { srv.WatchGrowth(ctx) })
			if ms, ok := st.(metrics.Store); ok {
				players := srv.PlayerMeter()
				rec := &metrics.Recorder{Store: ms, Meters: func() map[string]core.Meter {
					all := sess.meters()
					if ext != nil {
						maps.Copy(all, ext.Meters())
					}
					if m := srv.AgentMeter(); m != nil {
						all["agents (machines)"] = m
					}
					maps.Copy(all, srv.PlaceMeters(all))
					all["joueurs (serveurs de jeux)"] = players
					return all
				}, Now: time.Now, Logf: logf, After: func(ctx context.Context) {
					srv.AlertUsage(ctx)
					srv.PublishUsage(ctx)
				}}
				loops.Go(func() { rec.Run(ctx) })
			}
			loops.Go(func() { sched.Loop(ctx) })
			if srv.Jobs != nil {
				loops.Go(func() { srv.Jobs.Loop(ctx) })
				loops.Go(func() { srv.WatchClientActions(ctx) })
			}
			loops.Go(func() { srv.WatchClientTickets(ctx) })
			if ext != nil {
				loops.Go(func() { ext.Run(ctx) })
			}
			if srv.Automations != nil {
				loops.Go(func() { srv.Automations.Run(ctx) })
			}
		})

		hs := &http.Server{
			Addr:              *listen,
			Handler:           h,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      3 * time.Minute, // actions read the sources twice
			IdleTimeout:       2 * time.Minute,
			MaxHeaderBytes:    64 << 10,
		}
		if useTLS {
			hs.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		errc := make(chan error, 1)
		go func() {
			if useTLS {
				errc <- hs.ListenAndServeTLS(*certFile, *keyFile)
				return
			}
			errc <- hs.ListenAndServe()
		}()
		scheme := "http"
		if useTLS {
			scheme = "https"
		}
		logf("console Cairn sur %s://%s (Ctrl-C pour arrêter)", scheme, *listen)
		state := sess.settings.State()
		if n := len(state.AlertConfig().Channels); n > 0 {
			logf("alertes : %d canal(aux) configuré(s)", n)
			if !state.Tasks.SavesInventory() {
				logf("alertes : sans -refresh ni tâche qui relit l'inventaire, seules les actualisations et actions faites dans la console les déclenchent")
			}
		}
		if !hasAccounts {
			logf("aucun compte : console en lecture seule, réservée à cette machine. Pour agir : cairn user add -name ton-nom -roles admin")
		}
		var ended error
		select {
		case err := <-errc:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ctx.Done():
		case <-turn.lost:
			ended = errDutyLost
		}
		stop() // a second signal stops at once
		logf("arrêt demandé : fin des actions en cours")
		// Actions first get the time to end normally, then stop at their
		// next step. A write already sent is always followed to its result.
		grace, cancel := context.WithTimeout(context.Background(), stopGrace)
		err = hs.Shutdown(grace)
		cancel()
		cancelBase()
		last, cancel := context.WithTimeout(context.Background(), stopMax-stopGrace)
		defer cancel()
		if err != nil {
			err = hs.Shutdown(last)
		}
		srv.Wait(last)
		waitFor(last, &loops)
		if last.Err() != nil {
			logf("arrêt forcé : une action ou une tâche ne s'est pas terminée à temps, vérifie le journal")
		}
		return cmp.Or(ended, err)
	}
}

// Stopping takes at most stopMax: the systemd unit and the Compose file
// leave a little more before killing Cairn.
const (
	stopGrace = 10 * time.Second
	stopMax   = 60 * time.Second
)

// accountRights says what is weak in the MongoDB account. Nothing stops
// Cairn: an installation that worked goes on.
func accountRights(st store.Store, logf func(string, ...any)) *store.AccountRights {
	m, ok := st.(interface {
		AccountRights(context.Context) (store.AccountRights, error)
	})
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := m.AccountRights(ctx)
	if err != nil { // some hosted databases do not answer
		logf("droits du compte MongoDB non lus : %v", err)
		return nil
	}
	if r.Open {
		logf("MongoDB ne contrôle pas les mots de passe : voir docs/MONGODB.md")
	}
	if r.Clear {
		logf("la connexion à MongoDB part vers une autre machine sans chiffrement : voir docs/MONGODB.md")
	}
	if n := len(r.Missing); n > 0 {
		logf("il manque %d droit(s) au compte MongoDB (%s) : relance deploy/mongo-console.js", n, strings.Join(r.Missing[:min(3, n)], ", "))
	}
	return &r
}

// followEvery is how long a setting changed on another Cairn may wait.
const followEvery = 15 * time.Second

// reportInterrupted tells which actions a brutal stop left without a result.
func reportInterrupted(st store.Store, alerts *alert.Monitor, logf func(string, ...any)) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	open, err := action.CloseInterrupted(ctx, st, time.Now())
	if err != nil {
		logf("actions interrompues : journal illisible : %v", err)
	}
	if len(open) == 0 {
		return
	}
	var list []string
	for _, e := range open {
		list = append(list, e.Action+" "+e.Target)
	}
	detail := "Résultat inconnu, à vérifier à la main : " + strings.Join(list, ", ")
	logf("%d action(s) interrompue(s) par un arrêt brutal. %s", len(open), detail)
	alerts.ActionFailed(ctx, "cairn", "restart", fmt.Sprintf("%d action(s) interrompue(s)", len(open)), detail)
}

func waitFor(ctx context.Context, wg *sync.WaitGroup) {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// checkListen refuses to expose the console beyond this machine without
// TLS and accounts: it shows customers, invoices and infrastructure, and
// it can act on them.
func checkListen(addr string, useTLS, hasAccounts bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("-listen %q: %w", addr, err)
	}
	if isLoopback(host) {
		return nil
	}
	var missing []string
	if !useTLS {
		missing = append(missing, "-tls-cert/-tls-key")
	}
	if !hasAccounts {
		missing = append(missing, "an account (cairn user add -name NAME -roles admin)")
	}
	if len(missing) > 0 {
		return fmt.Errorf("-listen %s is reachable from the network: it needs %s (behind a reverse proxy that adds TLS: -tls-proxy, or listen on 127.0.0.1)", addr, strings.Join(missing, " and "))
	}
	return nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// liveOperator gives the web console the adapters of cairn.json.
type liveOperator struct{ s *session }

func (o liveOperator) Collect(ctx context.Context) *core.Inventory { return o.s.collect(ctx) }

func (o liveOperator) Adapter(name string) (any, bool) {
	a, ok := o.s.sources().adapters[name]
	return a, ok
}

// meters are the sources that measure machines.
func (s *session) meters() map[string]core.Meter {
	out := map[string]core.Meter{}
	for name, a := range s.sources().adapters {
		if m, ok := a.(core.Meter); ok {
			out[name] = m
		}
	}
	return out
}

// TicketReaders are the systems that hold support tickets.
func (o liveOperator) TicketReaders() []core.TicketReader {
	var out []core.TicketReader
	live := o.s.sources()
	for _, name := range slices.Sorted(maps.Keys(live.adapters)) {
		if tr, ok := live.adapters[name].(core.TicketReader); ok {
			out = append(out, tr)
		}
	}
	return out
}

// PaymentSources are the billing systems, then the extensions that give
// invoices.
func (o liveOperator) PaymentSources() []finance.PaymentSource {
	var out []finance.PaymentSource
	live := o.s.sources()
	for _, name := range slices.Sorted(maps.Keys(live.adapters)) {
		c := live.adapters[name]
		if ps, ok := c.(finance.PaymentSource); ok {
			out = append(out, ps)
		}
	}
	if o.s.books != nil {
		out = append(out, o.s.books()...)
	}
	return out
}
