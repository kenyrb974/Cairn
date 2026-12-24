package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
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
	settings := fs.String("finance", "finance.json", "finance settings file (optional)")
	tz := fs.String("tz", "Europe/Paris", "time zone used to display dates")
	refresh := fs.Duration("refresh", 0, "collect and save the inventory at this interval, e.g. 15m (0: only read what `cairn inventory -save` stored)")
	stale := fs.Duration("stale", 24*time.Hour, "warn when the inventory is older than this")
	certFile := fs.String("tls-cert", "", "TLS certificate (PEM)")
	keyFile := fs.String("tls-key", "", "TLS private key (PEM)")
	tasksFile := fs.String("tasks", "", "run the scheduled tasks of this file (e.g. tasks.json) next to the console")
	lang := fs.String("lang", "fr", "default language of the console: fr or en (each user can switch at the bottom of the menu)")
	tlsProxy := fs.Bool("tls-proxy", false, "a reverse proxy in front of Cairn terminates TLS: allow plain HTTP on a network address (in a container, for example) and mark cookies Secure; accounts are still required")
	require2FA := fs.Bool("require-2fa", false, "every account must turn on two-factor login (Mon compte) before using the console")
	return func(env Env) error {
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
		loc, err := time.LoadLocation(*tz)
		if err != nil {
			return fmt.Errorf("time zone %q: %w", *tz, err)
		}
		var tasksCfg *tasks.Config
		if *tasksFile != "" {
			if tasksCfg, err = tasks.LoadConfig(*tasksFile); err != nil {
				return err
			}
			if *refresh > 0 && tasksCfg.Inventory != nil && !tasksCfg.Inventory.Disabled {
				return errors.New("-refresh and the inventory task of -tasks do the same thing: keep one")
			}
		}
		sess, err := f.open(env)
		if err != nil {
			return err
		}
		openCtx, cancelOpen := context.WithTimeout(context.Background(), 30*time.Second)
		st, err := openStore(openCtx, env, sess.cfg)
		cancelOpen()
		if err != nil {
			return err
		}
		defer st.Close(context.Background())
		sess.attach(st, env)

		logf := func(format string, args ...any) {
			fmt.Fprintf(env.Err, "%s "+format+"\n", append([]any{time.Now().Format("2006-01-02 15:04:05")}, args...)...)
		}
		if env.Getenv("CAIRN_WEB_PASSWORD") != "" {
			logf("CAIRN_WEB_PASSWORD n'est plus utilisé : la console a des comptes (cairn user add).")
		}
		busy := &sync.Mutex{} // one action or task on the sources at a time
		srv := &web.Server{Store: st, SettingsPath: *settings, Loc: loc, Version: Version, StaleAfter: *stale, RefreshEvery: *refresh,
			Logf: logf, Operator: liveOperator{sess}, Settle: 3 * time.Second, Busy: busy, BehindTLSProxy: *tlsProxy, Lang: *lang,
			RequireTOTP: *require2FA, Alerts: sess.monitor(logf), Cloudflare: sess.linker}
		base, cancelBase := context.WithCancel(context.Background())
		defer cancelBase()
		srv.Base = base
		var ext *extension.Supervisor
		if es, ok := st.(extension.Store); ok {
			srv.Extensions = sess.extensionAdmin(es, env)
			ext = &extension.Supervisor{Store: es, Dir: srv.Extensions.Dir, Version: Version, Secrets: srv.Extensions.Secrets,
				Alerts: srv.Alerts, Logf: logf, Zone: *tz, AllowUnconfined: sess.cfg.Extensions.AllowUnconfined}
			srv.Extensions.Wake, srv.Extensions.Cut = ext.Wake, ext.Cut
			srv.Running = ext
		}
		var sched *tasks.Scheduler
		if tasksCfg != nil {
			list, err := tasks.Build(tasksCfg, sessionDeps(sess, st, srv.Alerts, *settings, 3*time.Second))
			if err != nil {
				return err
			}
			sched = &tasks.Scheduler{Tasks: list, Store: st, Lock: busy, Timeout: 10 * time.Minute, Logf: logf, Alerts: srv.Alerts}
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
		h, err := srv.Handler()
		if err != nil {
			return err
		}

		reportInterrupted(st, srv.Alerts, logf)
		ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
		defer stop()
		var loops sync.WaitGroup
		loops.Go(func() { srv.WatchStatus(ctx) }) // availability shown on the status page
		if *refresh > 0 {
			loops.Go(func() { refreshLoop(ctx, sess, st, srv.Alerts, *refresh, f.timeout, logf) })
		}
		if ext != nil {
			loops.Go(func() { ext.Run(ctx) })
		}
		if sched != nil {
			loops.Go(func() { sched.Loop(ctx) })
		}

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
		if srv.Alerts.Enabled() {
			logf("alertes : %d canal(aux) configuré(s)", len(srv.Alerts.Notifiers))
			if *refresh == 0 && (tasksCfg == nil || !tasksCfg.SavesInventory()) {
				logf("alertes : sans -refresh ni tâche qui relit l'inventaire, seules les actualisations et actions faites dans la console les déclenchent")
			}
		}
		if !hasAccounts {
			logf("aucun compte : console en lecture seule, réservée à cette machine. Pour agir : cairn user add -name ton-nom -roles admin")
		}
		select {
		case err := <-errc:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ctx.Done():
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
		return err
	}
}

// Stopping takes at most stopMax: the systemd unit and the Compose file
// leave a little more before killing Cairn.
const (
	stopGrace = 10 * time.Second
	stopMax   = 60 * time.Second
)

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
	a, ok := o.s.adapters[name]
	return a, ok
}

func (o liveOperator) PaymentSources() []finance.PaymentSource {
	var out []finance.PaymentSource
	for _, c := range o.s.list {
		if ps, ok := c.(finance.PaymentSource); ok {
			out = append(out, ps)
		}
	}
	return out
}

// refreshLoop collects every source and saves the inventory, now and then
// at each tick. Collecting only reads the sources.
func refreshLoop(ctx context.Context, sess *session, st store.Store, alerts *alert.Monitor, every, timeout time.Duration, logf func(string, ...any)) {
	run := func() {
		defer func() {
			if v := recover(); v != nil {
				logf("actualisation : erreur interne : %v\n%s", v, debug.Stack())
			}
		}()
		c, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		inv := sess.collect(c)
		if err := st.SaveInventory(c, inv); err != nil {
			logf("actualisation : enregistrement impossible : %v", err)
			return
		}
		logf("inventaire actualisé : %d services, %d serveurs, %d source(s) en erreur", len(inv.Services), len(inv.Servers), len(inv.Errors))
		alerts.Inventory(c, inv)
	}
	run()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}
