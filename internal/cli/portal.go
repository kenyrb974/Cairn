package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os/signal"
	"path/filepath"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/portal"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store/mongostore"
)

func init() {
	register(command{
		name:    "portal",
		summary: "serve the customer portal and its API, apart from the console (docs/PORTAL.md)",
		setup:   portalSetup,
	})
}

// portalBox opens what the console seals for the portal. Its key is not
// that of the console: portal.key, next to cairn.json.
func portalBox(env Env, configPath string) *secret.Box {
	return &secret.Box{Env: env.Getenv(secret.PortalKeyEnv), Path: filepath.Join(filepath.Dir(configPath), "portal.key"), Name: secret.PortalKeyEnv}
}

func portalSetup(flags *flag.FlagSet) func(Env) error {
	path := flags.String("config", defaultConfig, "configuration file; only its \"store\" part is read, no source token is needed")
	listen := flags.String("listen", "127.0.0.1:8081", "address to listen on; anything but localhost needs TLS")
	certFile := flags.String("tls-cert", "", "TLS certificate (PEM)")
	keyFile := flags.String("tls-key", "", "TLS private key (PEM)")
	tlsProxy := flags.Bool("tls-proxy", false, "a reverse proxy in front of the portal terminates TLS: allow plain HTTP on a network address, mark cookies Secure and read the visitor's address from X-Forwarded-For")
	tz := flags.String("tz", "Europe/Paris", "time zone used to display dates")
	lang := flags.String("lang", "fr", "language when the browser asks for neither: fr or en")
	unsafe := flags.Bool("allow-unsafe", false, "serve the network although the check of docs/PORTAL.md found the portal too close to the secrets of the console; for the time of a repair")
	return func(env Env) error {
		useTLS := *certFile != "" || *keyFile != ""
		switch {
		case useTLS && (*certFile == "" || *keyFile == ""):
			return errors.New("-tls-cert and -tls-key go together")
		case useTLS && *tlsProxy:
			return errors.New("-tls-proxy is for a reverse proxy that terminates TLS: drop -tls-cert and -tls-key, or drop -tls-proxy")
		case *lang != "fr" && *lang != "en":
			return fmt.Errorf("-lang %q: fr or en", *lang)
		}
		if err := checkListen(*listen, useTLS || *tlsProxy, true); err != nil {
			return err
		}
		dist, err := openDistribution(env)
		if err != nil {
			return err
		}
		given := map[string]bool{}
		flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
		if !given["tz"] {
			*tz = dist.TimeZone(*tz)
		}
		if !given["lang"] {
			*lang = dist.Lang(*lang)
		}
		loc, err := time.LoadLocation(*tz)
		if err != nil {
			return fmt.Errorf("time zone %q: %w", *tz, err)
		}
		logf := func(format string, args ...any) {
			fmt.Fprintf(env.Err, "%s "+format+"\n", append([]any{time.Now().Format("2006-01-02 15:04:05")}, args...)...)
		}
		sc, err := config.LoadStore(*path, env.Getenv)
		if errors.Is(err, fs.ErrNotExist) && *path == defaultConfig && (env.Getenv(config.PortalURIEnv) != "" || env.Getenv(config.MongoEnv) != "") {
			sc, err = config.DefaultStore(env.Getenv)
		}
		if err != nil {
			return err
		}
		st, closeStore, err := openPortalStore(env, sc)
		if err != nil {
			return err
		}
		defer closeStore()
		host, _, _ := net.SplitHostPort(*listen)
		public := useTLS || *tlsProxy || !isLoopback(host)
		if err := portalSafety(env, *path, st, public && !*unsafe, logf); err != nil {
			return err
		}

		srv := &portal.Server{Store: st, Loc: loc, Version: Version, Lang: *lang, BehindTLSProxy: *tlsProxy, Box: portalBox(env, *path), Logf: logf,
			Brand: liveBrand(dist, st, logf), Defaults: dist.Portal()}
		h, err := srv.Handler()
		if err != nil {
			return err
		}
		hs := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: time.Minute,
			IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
		defer stop()
		scheme, errc := "http", make(chan error, 1)
		if useTLS {
			scheme = "https"
			hs.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
			go func() { errc <- hs.ServeTLS(ln, *certFile, *keyFile) }()
		} else {
			go func() { errc <- hs.Serve(ln) }()
		}
		logf("espace client Cairn sur %s://%s (Ctrl-C pour arrêter)", scheme, ln.Addr())
		if set, err := st.PortalSettings(ctx); err == nil && !set.Open {
			logf("espace client fermé : ouvre-le dans la console, Réglages, Espace client")
		}
		var mails sync.WaitGroup
		mails.Go(func() { srv.Run(ctx) })
		defer mails.Wait() // before the store closes
		defer stop()
		select {
		case err := <-errc:
			return err
		case <-ctx.Done():
		}
		stop() // a second signal stops at once
		grace, cancel := context.WithTimeout(context.Background(), stopGrace)
		defer cancel()
		return hs.Shutdown(grace)
	}
}

func openPortalStore(env Env, sc *config.Store) (portal.Store, func(), error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if env.OpenStore != nil {
		st, err := env.OpenStore(ctx, &config.Config{Store: sc})
		if err != nil {
			return nil, nil, err
		}
		ps, ok := st.(portal.Store)
		if !ok {
			return nil, nil, errors.New("this store has no customer accounts")
		}
		return ps, func() { st.Close(context.Background()) }, nil
	}
	st, err := mongostore.Open(ctx, mongostore.Options{URI: sc.URI, Database: sc.Database, Portal: true})
	if err != nil {
		return nil, nil, err
	}
	return st, func() { st.Close(context.Background()) }, nil
}
