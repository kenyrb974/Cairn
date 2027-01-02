package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kenyrb974/cairn/adapters/clientxcms"
	"github.com/kenyrb974/cairn/adapters/cloudflare"
	"github.com/kenyrb974/cairn/adapters/discord"
	"github.com/kenyrb974/cairn/adapters/fossbilling"
	"github.com/kenyrb974/cairn/adapters/gdrive"
	"github.com/kenyrb974/cairn/adapters/ipmi"
	"github.com/kenyrb974/cairn/adapters/localdir"
	"github.com/kenyrb974/cairn/adapters/loki"
	"github.com/kenyrb974/cairn/adapters/ovh"
	"github.com/kenyrb974/cairn/adapters/paymenter"
	"github.com/kenyrb974/cairn/adapters/pbs"
	"github.com/kenyrb974/cairn/adapters/powerdns"
	"github.com/kenyrb974/cairn/adapters/prometheus"
	"github.com/kenyrb974/cairn/adapters/proxmox"
	"github.com/kenyrb974/cairn/adapters/pterodactyl"
	"github.com/kenyrb974/cairn/adapters/pufferpanel"
	"github.com/kenyrb974/cairn/adapters/redfish"
	"github.com/kenyrb974/cairn/adapters/s3"
	"github.com/kenyrb974/cairn/adapters/snmp"
	"github.com/kenyrb974/cairn/adapters/whmcs"
	"github.com/kenyrb974/cairn/internal/backupcheck"
	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/cflink"
	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/distribution"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/mongostore"
	"github.com/kenyrb974/cairn/internal/tasks"
)

// collectFlags are shared by every command that reads the sources.
type collectFlags struct {
	config  string
	json    bool
	timeout time.Duration
}

func (f *collectFlags) bind(set *flag.FlagSet) {
	set.StringVar(&f.config, "config", defaultConfig, "configuration file (not needed when CAIRN_MONGO_URI is set and the rest is set in the console)")
	set.BoolVar(&f.json, "json", false, "JSON output")
	set.DurationVar(&f.timeout, "timeout", 2*time.Minute, "global timeout")
}

// session is a loaded configuration with its adapters.
type session struct {
	cfg     *config.Config
	mapping core.Mapping
	// linker reads the accounts linked from the console. Nil until attach:
	// a command that opens no store only knows cairn.json.
	linker *cflink.Linker
	// exts holds what the extensions bring, nil until attach.
	exts store.ExtensionStore
	// checks say which backups were read whole, nil until attach.
	checks store.BackupCheckStore
	// saved holds the previous readings, nil until attach.
	saved store.Store
	// books are the invoices given by extensions. Nil out of cairn web, the
	// only one that runs them.
	books func() []finance.PaymentSource
	// settings are those of the console, nil until attach.
	settings *settings.Manager
	// dist is the distribution in use, nil without one; brand is the look
	// in force, nil until attach.
	dist  *distribution.Distribution
	brand *brand.Live
	logf  func(string, ...any)

	mu   sync.RWMutex
	live sources
}

// sources are the adapters in use. They are replaced as a whole when a
// setting changes; an action under way keeps those it started with.
type sources struct {
	adapters map[string]core.Collector
	list     []core.Collector // what is collected: errors of console sources are explained
	mapping  core.Mapping     // links set in the console, over those of mapping.json
	manual   core.Manual      // typed in the console
}

func (s *session) sources() sources {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.live
}

func (s *session) use(v sources) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = v
}

func newSources(list []core.Collector, mapping core.Mapping) sources {
	v := sources{adapters: map[string]core.Collector{}, list: list, mapping: mapping}
	for _, c := range list {
		v.adapters[c.Name()] = c
	}
	return v
}

// attach adds what was set in the console: its settings, which win over
// the files, and the linked Cloudflare accounts. Every command that saves
// an inventory must call it, or their data would vanish from it.
func (s *session) attach(ctx context.Context, st store.Store, env Env, files settingsFiles) error {
	s.brand = liveBrand(s.dist, st, s.logf)
	if files.tasks == nil {
		files.tasks = s.dist.Tasks()
	}
	if es, ok := st.(store.ExtensionStore); ok {
		s.exts = es
	}
	box := &secret.Box{Env: env.Getenv(secret.KeyEnv), Path: s.cfg.KeyFile}
	s.checks, _ = st.(store.BackupCheckStore)
	s.saved = st
	if ns, ok := st.(store.NetworkStore); ok {
		s.linker = &cflink.Linker{Store: ns, Box: box}
		for _, src := range s.cfg.Sources {
			s.linker.Reserved = append(s.linker.Reserved, src.Name)
		}
	}
	ss, ok := st.(store.SettingsStore)
	if !ok {
		return nil
	}
	s.settings = &settings.Manager{Store: ss, Box: box, File: s.cfg, FileTasks: files.tasks, Refresh: files.refresh,
		FinancePath: files.finance, Build: buildCollector,
		OnChange: func(_ context.Context, state *settings.State) error { s.apply(state); return nil }}
	return s.settings.Reload(ctx)
}

// settingsFiles are the files a command was given besides cairn.json.
type settingsFiles struct {
	tasks   *tasks.Config
	finance string
	refresh time.Duration
}

// apply replaces the adapters by those of the settings in force.
func (s *session) apply(state *settings.State) {
	v := sources{adapters: map[string]core.Collector{}, mapping: maps.Clone(s.mapping), manual: state.Manual()}
	if v.mapping == nil {
		v.mapping = core.Mapping{}
	}
	maps.Copy(v.mapping, state.Links)
	names := []string{core.ManualSource}
	for _, src := range state.Sources {
		names = append(names, src.Name)
		if src.Paused {
			continue
		}
		err := src.Err
		var c core.Collector
		if err == nil {
			c, err = buildCollector(src.Source)
		}
		if err != nil {
			// One bad setting does not stop the others.
			v.list = append(v.list, settings.Explained(settings.Broken(src.Name, src.Type, err), s.logf))
			continue
		}
		v.adapters[src.Name] = c
		if src.Origin == settings.Console {
			c = settings.Explained(c, s.logf)
		}
		v.list = append(v.list, c)
	}
	if s.linker != nil {
		s.linker.Reserve(names)
	}
	s.use(v)
}

func (f *collectFlags) open(env Env) (*session, error) {
	cfg, err := config.Load(f.config, env.Getenv)
	if errors.Is(err, fs.ErrNotExist) && f.config == defaultConfig && env.Getenv(config.MongoEnv) != "" {
		cfg, err = config.Default(env.Getenv)
	}
	if err != nil {
		return nil, err
	}
	dist, err := openDistribution(env)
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
	return &session{cfg: cfg, mapping: mapping, dist: dist, live: newSources(list, mapping)}, nil
}

// defaultConfig may be missing: with CAIRN_MONGO_URI set, everything else
// is then set in the console.
const defaultConfig = "cairn.json"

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
	return s.collectOnly(ctx, nil)
}

// aside are the sources that say nothing of the link between a service and
// its server. Hypervisors are not among them: a service of a virtual
// machine is not the one of a server.
var aside = []core.Kind{core.KindNetwork, core.KindBackup, core.KindLogs, core.KindMetrics}

// collectServices reads what it takes to act on one service: a backup
// server that is off does not hold a suspension.
func (s *session) collectServices(ctx context.Context) *core.Inventory {
	return s.collectOnly(ctx, func(c core.Collector) bool { return !slices.Contains(aside, c.Kind()) })
}

// collectOnly reads the sources that pass keep (nil: all).
func (s *session) collectOnly(ctx context.Context, keep func(core.Collector) bool) *core.Inventory {
	src := s.sources()
	list := src.list
	if s.linker != nil {
		list = append(slices.Clone(list), s.linker.Collectors(ctx)...)
	}
	if s.exts != nil {
		list = append(slices.Clone(list), extension.Sources(ctx, s.exts)...)
	}
	if keep != nil {
		list = slices.DeleteFunc(slices.Clone(list), func(c core.Collector) bool { return !keep(c) })
	}
	inv := core.Collect(ctx, list, src.mapping, time.Now)
	if s.saved != nil {
		if prev, err := s.saved.LatestInventory(ctx); err == nil {
			core.Keep(inv, prev, src.mapping)
		} else if !errors.Is(err, store.ErrNotFound) {
			log.Printf("lecture précédente illisible : %v", err)
		}
	}
	if s.checks != nil {
		if checks, err := s.checks.BackupChecks(ctx); err != nil {
			log.Printf("vérifications des sauvegardes illisibles : %v", err)
		} else {
			backupcheck.Apply(inv, checks)
		}
	}
	return core.WithManual(inv, src.manual)
}

// collect loads the configuration and reads every source.
func (f *collectFlags) collect(env Env) (*core.Inventory, error) {
	s, err := f.open(env)
	if err != nil {
		return nil, err
	}
	ctx, cancel := f.context()
	defer cancel()
	defer s.withConsole(ctx, env, settingsFiles{})()
	return s.collect(ctx), nil
}

// withConsole adds the settings of the console for a command that only
// reads. Without its database, the command still works on cairn.json.
func (s *session) withConsole(ctx context.Context, env Env, files settingsFiles) (closeStore func()) {
	if s.cfg.Store == nil {
		return func() {}
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	st, err := openStore(c, env, s.cfg)
	if err == nil {
		if err = s.attach(c, st, env, files); err == nil {
			return func() { st.Close(context.WithoutCancel(ctx)) }
		}
		st.Close(c)
	}
	fmt.Fprintln(env.Err, "réglages de la console illisibles, seul cairn.json est utilisé :", err)
	return func() {}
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

// buildCollectors maps the sources of a configuration to adapters.
func buildCollectors(cfg *config.Config) ([]core.Collector, error) {
	var cs []core.Collector
	var errs []error
	for _, s := range cfg.Sources {
		c, err := buildCollector(s)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		cs = append(cs, c)
	}
	return cs, errors.Join(errs...)
}

// buildCollector maps a source type to its adapter.
func buildCollector(s config.Source) (core.Collector, error) {
	switch s.Type {
	case "pterodactyl", "pelican":
		a, err := pterodactyl.New(s.Name, s.Type, s.URL, s.Token, s.CA())
		if err == nil && s.ClientToken != "" {
			err = a.AllowPower(s.ClientToken, s.CA())
		}
		return collector(a, err)
	case "pufferpanel":
		return collector(pufferpanel.New(s.Name, s.URL, s.Identifier, s.Token, s.CA()))
	case "clientxcms":
		return clientxcms.New(s.Name, s.URL, s.Token), nil
	case "whmcs":
		return whmcs.New(s.Name, s.URL, s.Identifier, s.Token, s.PanelType), nil
	case "paymenter":
		return paymenter.New(s.Name, s.URL, s.Token, s.PanelType), nil
	case "fossbilling":
		return fossbilling.New(s.Name, s.URL, s.Token, s.PanelType), nil
	case "proxmox":
		return collector(proxmox.New(s.Name, s.URL, s.Token, s.CA()))
	case "cloudflare":
		return cloudflare.New(s.Name, s.URL, s.Token, s.Account), nil
	case "ovh":
		return ovh.New(s.Name, s.URL, s.Identifier, s.Token, s.ClientToken), nil
	case "powerdns":
		return collector(powerdns.New(s.Name, s.URL, s.Token, s.CA()))
	case "discord":
		return discord.New(s.Name, s.URL, s.Token, s.Guild, s.ChannelIDs()), nil
	case "loki":
		return collector(loki.New(loki.Options{Name: s.Name, URL: s.URL, User: s.Identifier, Token: s.Token, Tenant: s.Tenant,
			HostLabel: s.HostLabel, ServiceLabel: s.ServiceLabel, CA: s.CA()}))
	case "prometheus":
		return collector(prometheus.New(prometheus.Options{Name: s.Name, URL: s.URL, User: s.Identifier, Token: s.Token, Tenant: s.Tenant, CA: s.CA()}))
	case "redfish":
		return collector(redfish.New(redfish.Options{Name: s.Name, Hosts: s.HostList(), User: s.Identifier, Password: s.Token, CA: s.CA()}))
	case "ipmi":
		return collector(ipmi.New(ipmi.Options{Name: s.Name, Hosts: s.HostList(), User: s.Identifier, Password: s.Token}))
	case "snmp":
		return collector(snmp.New(snmp.Options{Name: s.Name, Hosts: s.HostList(), User: s.Identifier, Password: s.Token, Privacy: s.ClientToken}))
	case "proxmox-backups":
		return collector(proxmox.NewBackups(s.Name, s.URL, s.Token, s.CA(), s.Storage, s.Link, s.MaxAge))
	case "pbs":
		return collector(pbs.New(pbs.Options{Name: s.Name, URL: s.URL, Token: s.Token, CAFile: s.CA(), Datastore: s.Datastore, Link: s.Link, MaxAge: s.MaxAge}))
	case "pterodactyl-backups", "pelican-backups":
		return collector(pterodactyl.NewBackups(s.Name, strings.TrimSuffix(s.Type, "-backups"), s.URL, s.Token, s.CA(), s.Link, s.MaxAge))
	case "pufferpanel-backups":
		return collector(pufferpanel.NewBackups(s.Name, s.URL, s.Identifier, s.Token, s.CA(), s.Link, s.MaxAge))
	case "s3":
		return collector(s3.New(s3.Options{
			Name: s.Name, Endpoint: s.URL, Bucket: s.Bucket, Prefix: s.Prefix, Region: s.Region,
			AccessKey: s.Identifier, SecretKey: s.Token, Virtual: s.Addressing == "virtual", Link: s.Link, MaxAge: s.MaxAge,
		}))
	case "gdrive":
		return collector(gdrive.New(gdrive.Options{Name: s.Name, BaseURL: s.URL, Folder: s.Folder, Drive: s.Drive, Key: s.Token, Link: s.Link, MaxAge: s.MaxAge}))
	case "dir":
		return localdir.New(s.Name, s.Path, s.Link, s.MaxAge), nil
	}
	return nil, fmt.Errorf("source %q: type %q not supported yet", s.Name, s.Type)
}

// collector avoids a non-nil interface around a nil adapter.
func collector[T core.Collector](a T, err error) (core.Collector, error) {
	if err != nil {
		return nil, err
	}
	return a, nil
}
