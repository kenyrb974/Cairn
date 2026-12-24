package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kenyrb974/cairn/adapters/clientxcms"
	"github.com/kenyrb974/cairn/adapters/cloudflare"
	"github.com/kenyrb974/cairn/adapters/gdrive"
	"github.com/kenyrb974/cairn/adapters/localdir"
	"github.com/kenyrb974/cairn/adapters/pbs"
	"github.com/kenyrb974/cairn/adapters/proxmox"
	"github.com/kenyrb974/cairn/adapters/pterodactyl"
	"github.com/kenyrb974/cairn/adapters/s3"
	"github.com/kenyrb974/cairn/adapters/whmcs"
	"github.com/kenyrb974/cairn/internal/cflink"
	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/mongostore"
)

// collectFlags are shared by every command that reads the sources.
type collectFlags struct {
	config  string
	json    bool
	timeout time.Duration
}

func (f *collectFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&f.config, "config", "cairn.json", "configuration file")
	fs.BoolVar(&f.json, "json", false, "JSON output")
	fs.DurationVar(&f.timeout, "timeout", 2*time.Minute, "global timeout")
}

// session is a loaded configuration with its adapters.
type session struct {
	cfg      *config.Config
	mapping  core.Mapping
	adapters map[string]core.Collector
	list     []core.Collector
	// linker reads the accounts linked from the console. Nil until attach:
	// a command that opens no store only knows cairn.json.
	linker *cflink.Linker
}

// attach adds the Cloudflare accounts linked from the console to what the
// session collects. Every command that saves an inventory must call it, or
// their zones would vanish from the saved inventory.
func (s *session) attach(st store.Store, env Env) {
	ns, ok := st.(store.NetworkStore)
	if !ok {
		return
	}
	s.linker = &cflink.Linker{Store: ns, Box: &secret.Box{Env: env.Getenv(secret.KeyEnv), Path: s.cfg.KeyFile}}
	for _, src := range s.cfg.Sources {
		s.linker.Reserved = append(s.linker.Reserved, src.Name)
	}
}

func (f *collectFlags) open(env Env) (*session, error) {
	cfg, err := config.Load(f.config, env.Getenv)
	if err != nil {
		return nil, err
	}
	mapping, err := config.LoadMapping(cfg.Mapping)
	if err != nil {
		return nil, err
	}
	list, err := buildCollectors(cfg)
	if err != nil {
		return nil, err
	}
	s := &session{cfg: cfg, mapping: mapping, adapters: map[string]core.Collector{}, list: list}
	for _, c := range list {
		s.adapters[c.Name()] = c
	}
	return s, nil
}

// stopSignals ask Cairn to stop: Ctrl-C, and SIGTERM, sent by systemd and
// Docker, so that an action under way is finished and written down.
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

// context returns a context cancelled on a stop signal or after the timeout.
func (f *collectFlags) context() (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	return ctx, func() { cancel(); stop() }
}

func (s *session) collect(ctx context.Context) *core.Inventory {
	list := s.list
	if s.linker != nil {
		list = append(slices.Clone(list), s.linker.Collectors(ctx)...)
	}
	return core.Collect(ctx, list, s.mapping, time.Now)
}

// collect loads the configuration and reads every source.
func (f *collectFlags) collect(env Env) (*core.Inventory, error) {
	s, err := f.open(env)
	if err != nil {
		return nil, err
	}
	ctx, cancel := f.context()
	defer cancel()
	return s.collect(ctx), nil
}

// openStore opens the configured store. Tests replace Env.OpenStore.
func openStore(ctx context.Context, env Env, cfg *config.Config) (store.Store, error) {
	if cfg.Store == nil {
		return nil, errors.New(`no "store" in the configuration: the audit log needs MongoDB`)
	}
	if env.OpenStore != nil {
		return env.OpenStore(ctx, cfg)
	}
	return mongostore.Open(ctx, mongostore.Options{URI: cfg.Store.URI, Database: cfg.Store.Database, InventoryTTL: cfg.Store.TTL})
}

// buildCollectors maps configuration types to adapters.
func buildCollectors(cfg *config.Config) ([]core.Collector, error) {
	var cs []core.Collector
	var errs []error
	for _, s := range cfg.Sources {
		switch s.Type {
		case "pterodactyl", "pelican":
			a, err := pterodactyl.New(s.Name, s.Type, s.URL, s.Token, s.CAFile)
			if err == nil && s.ClientToken != "" {
				err = a.AllowPower(s.ClientToken, s.CAFile)
			}
			if err != nil {
				errs = append(errs, err)
				continue
			}
			cs = append(cs, a)
		case "clientxcms":
			cs = append(cs, clientxcms.New(s.Name, s.URL, s.Token))
		case "whmcs":
			cs = append(cs, whmcs.New(s.Name, s.URL, s.Identifier, s.Token, s.PanelType))
		case "proxmox":
			a, err := proxmox.New(s.Name, s.URL, s.Token, s.CAFile)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			cs = append(cs, a)
		case "cloudflare":
			cs = append(cs, cloudflare.New(s.Name, s.URL, s.Token, s.Account))
		case "proxmox-backups":
			a, err := proxmox.NewBackups(s.Name, s.URL, s.Token, s.CAFile, s.Storage, s.Link, s.MaxAge)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			cs = append(cs, a)
		case "pbs":
			a, err := pbs.New(pbs.Options{Name: s.Name, URL: s.URL, Token: s.Token, CAFile: s.CAFile, Datastore: s.Datastore, Link: s.Link, MaxAge: s.MaxAge})
			if err != nil {
				errs = append(errs, err)
				continue
			}
			cs = append(cs, a)
		case "pterodactyl-backups", "pelican-backups":
			a, err := pterodactyl.NewBackups(s.Name, strings.TrimSuffix(s.Type, "-backups"), s.URL, s.Token, s.CAFile, s.Link, s.MaxAge)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			cs = append(cs, a)
		case "s3":
			a, err := s3.New(s3.Options{
				Name: s.Name, Endpoint: s.URL, Bucket: s.Bucket, Prefix: s.Prefix, Region: s.Region,
				AccessKey: s.Identifier, SecretKey: s.Token, Virtual: s.Addressing == "virtual", Link: s.Link, MaxAge: s.MaxAge,
			})
			if err != nil {
				errs = append(errs, err)
				continue
			}
			cs = append(cs, a)
		case "gdrive":
			a, err := gdrive.New(gdrive.Options{Name: s.Name, BaseURL: s.URL, Folder: s.Folder, Drive: s.Drive, Key: s.Token, Link: s.Link, MaxAge: s.MaxAge})
			if err != nil {
				errs = append(errs, err)
				continue
			}
			cs = append(cs, a)
		case "dir":
			cs = append(cs, localdir.New(s.Name, s.Path, s.Link, s.MaxAge))
		default:
			errs = append(errs, fmt.Errorf("source %q: type %q not supported yet", s.Name, s.Type))
		}
	}
	return cs, errors.Join(errs...)
}
