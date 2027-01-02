// Package config loads cairn.json. Secrets never live in the file: each
// source names the environment variable that holds its token.
package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/gear"
)

type Source struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // "pterodactyl", "pelican", ...
	URL      string `json:"url"`
	TokenEnv string `json:"token_env"`
	// ClientTokenEnv names the variable with a client key (ptlc_, pacc_) of
	// a panel administrator: Pterodactyl and Pelican only restart servers
	// through their Client API. Optional; without it Cairn cannot restart.
	// For ovh, the consumer key (identifier_env: the application key).
	ClientTokenEnv string `json:"client_token_env,omitempty"`
	// Account is the Cloudflare account id, needed to list tunnels.
	Account string `json:"account,omitempty"`
	// IdentifierEnv holds the WHMCS API identifier (token_env holds the secret).
	IdentifierEnv string `json:"identifier_env,omitempty"`
	// PanelType tells which panel the services of a billing source live on,
	// when the billing system does not say it (WHMCS).
	PanelType string `json:"panel_type,omitempty"`
	// CAFile is an extra PEM CA for this source (Proxmox, PBS,
	// Pterodactyl or Pelican with a self-signed or private certificate).
	CAFile string `json:"ca_file,omitempty"`

	// CAPEM is that certificate itself, when it was pasted in the console.
	CAPEM string `json:"ca_pem,omitempty"`

	// Loki (see docs/LOGS.md). HostLabel and ServiceLabel name the labels
	// that hold the machine and the service; empty: found by Cairn.
	Tenant       string `json:"tenant,omitempty"`
	HostLabel    string `json:"host_label,omitempty"`
	ServiceLabel string `json:"service_label,omitempty"`

	// Hosts lists the devices of redfish, ipmi and snmp sources, which have
	// no url: see gear.Parse for a line. With SNMP v3, identifier_env holds
	// the user, token_env the password that signs and client_token_env the
	// one that encrypts.
	Hosts []string `json:"hosts,omitempty"`

	// Backup sources (see docs/BACKUPS.md).
	Bucket     string `json:"bucket,omitempty"`     // s3
	Prefix     string `json:"prefix,omitempty"`     // s3
	Region     string `json:"region,omitempty"`     // s3, default us-east-1
	Addressing string `json:"addressing,omitempty"` // s3: "path" (default) or "virtual"
	Folder     string `json:"folder,omitempty"`     // gdrive: folder id
	Drive      string `json:"drive,omitempty"`      // gdrive: shared drive id
	Path       string `json:"path,omitempty"`       // dir: local or mounted folder
	Datastore  string `json:"datastore,omitempty"`  // pbs: one datastore, default all
	Storage    string `json:"storage,omitempty"`    // proxmox-backups: one storage, default all
	Link       string `json:"link,omitempty"`       // name of the source that owns the targets
	MaxAgeRaw  string `json:"max_age,omitempty"`    // e.g. "48h", "8d"

	// Support tickets (discord): the server, and the categories or channels
	// that hold the tickets, separated by commas.
	Guild    string `json:"guild,omitempty"`
	Channels string `json:"channels,omitempty"`

	Token      string `json:"-"` // resolved from TokenEnv, never serialised
	Identifier string `json:"-"` // resolved from IdentifierEnv
	// ClientToken is resolved from ClientTokenEnv.
	ClientToken string        `json:"-"`
	MaxAge      time.Duration `json:"-"`
}

// BackupTypes are the source types that list backups.
var BackupTypes = []string{"proxmox-backups", "pbs", "pterodactyl-backups", "pelican-backups", "pufferpanel-backups", "s3", "gdrive", "dir"}

// IsBackup reports whether a source type lists backups.
func IsBackup(typ string) bool {
	for _, t := range BackupTypes {
		if t == typ {
			return true
		}
	}
	return false
}

// DiscordAPI is the only address of a discord source.
const DiscordAPI = "https://discord.com/api/v10"

// GoogleAPI is the default url of a gdrive source.
const GoogleAPI = "https://www.googleapis.com"

type Store struct {
	Type         string `json:"type"` // "mongo"
	URIEnv       string `json:"uri_env"`
	Database     string `json:"database"`
	InventoryTTL string `json:"inventory_ttl,omitempty"` // e.g. "720h"; empty keeps forever

	URI string        `json:"-"` // resolved from URIEnv, never serialised
	TTL time.Duration `json:"-"`
}

type Config struct {
	Sources []Source `json:"sources"`
	Store   *Store   `json:"store,omitempty"`
	Mapping string   `json:"mapping,omitempty"` // path to mapping.json
	// Alerts sends anomalies, failed actions and unreachable sources to
	// Discord, Telegram, ntfy, e-mail or a webhook.
	Alerts *alert.Config `json:"alerts,omitempty"`
	// KeyFile seals the tokens entered in the console; default: cairn.key
	// next to this file. The CAIRN_SECRET_KEY variable replaces it.
	KeyFile string `json:"key_file,omitempty"`
	// BackupDirs are the folders of this machine that the console may list
	// as backup sources, from CAIRN_BACKUP_DIRS.
	BackupDirs []string `json:"-"`
	// SelfBackupDir is where Cairn keeps the backups of itself, from
	// CAIRN_SELF_BACKUP_DIR; default: the folder "backups" next to that of
	// the extensions, which Cairn can already write.
	SelfBackupDir string `json:"-"`
	// Extensions says where the extensions are kept.
	Extensions Extensions `json:"extensions,omitzero"`
}

type Extensions struct {
	// Dir holds their programs and journals; default: the folder
	// "extensions" next to this file. The account that runs Cairn owns it.
	Dir string `json:"dir,omitempty"`
	// AllowUnconfined runs them even where the system cannot isolate them:
	// they can then read what Cairn reads.
	AllowUnconfined bool `json:"allow_unconfined,omitempty"`
}

// Load reads the file, resolves secrets from the environment and validates.
func Load(path string, getenv func(string) string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := c.resolve(getenv); err != nil {
		return nil, err
	}
	if c.KeyFile == "" {
		c.KeyFile = filepath.Join(filepath.Dir(path), "cairn.key")
	}
	if c.Extensions.Dir == "" {
		c.Extensions.Dir = filepath.Join(filepath.Dir(path), "extensions")
	}
	c.selfBackupDir(getenv)
	return &c, nil
}

// SelfBackupDirEnv moves the backups of Cairn, e.g. to a mounted disk.
const SelfBackupDirEnv = "CAIRN_SELF_BACKUP_DIR"

func (c *Config) selfBackupDir(getenv func(string) string) {
	c.SelfBackupDir = cmp.Or(strings.TrimSpace(getenv(SelfBackupDirEnv)), filepath.Join(filepath.Dir(c.Extensions.Dir), "backups"))
}

// Paths are what the restore of a backup needs to know of cairn.json. It
// runs on a new machine, where the tokens of the sources may be missing.
func Paths(path string, getenv func(string) string) (*Config, error) {
	raw, err := os.ReadFile(path)
	c := &Config{Store: defaultStore()}
	if err != nil && (!errors.Is(err, fs.ErrNotExist) || getenv(MongoEnv) == "") {
		return nil, fmt.Errorf("read config: %w (without it, set %s)", err, MongoEnv)
	}
	if err == nil {
		c.Store = nil
		if err := json.Unmarshal(raw, c); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
		if c.Store == nil {
			return nil, fmt.Errorf(`no "store" in %s: there is no database to restore`, path)
		}
	}
	if err := errors.Join(c.Store.resolve(getenv)...); err != nil {
		return nil, err
	}
	c.KeyFile = cmp.Or(c.KeyFile, filepath.Join(filepath.Dir(path), "cairn.key"))
	c.Extensions.Dir = cmp.Or(c.Extensions.Dir, filepath.Join(filepath.Dir(path), "extensions"))
	c.selfBackupDir(getenv)
	return c, nil
}

// SecretNames lists the variables this configuration reads, never their
// values: after a restore on a new machine, they must be set again.
func (c *Config) SecretNames() []string {
	seen := map[string]bool{}
	add := func(names ...string) {
		for _, n := range names {
			if n != "" {
				seen[n] = true
			}
		}
	}
	if c.Store != nil {
		add(c.Store.URIEnv)
	}
	for _, s := range c.Sources {
		add(s.TokenEnv, s.ClientTokenEnv, s.IdentifierEnv)
	}
	if c.Alerts != nil {
		for _, ch := range c.Alerts.Channels {
			add(ch.SecretNames()...)
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// BackupDirsEnv lists the folders the console may use, separated like PATH
// (":" on Linux, ";" on Windows). Only who runs Cairn can set it: an
// account of the console never chooses a path of the machine.
const BackupDirsEnv = "CAIRN_BACKUP_DIRS"

func (c *Config) resolve(getenv func(string) string) error {
	var errs []error
	c.BackupDirs = nil
	for _, d := range filepath.SplitList(getenv(BackupDirsEnv)) {
		// Only the full path of a folder, never a whole disk.
		if d = filepath.Clean(strings.TrimSpace(d)); filepath.IsAbs(d) && filepath.Dir(d) != d {
			c.BackupDirs = append(c.BackupDirs, d)
		}
	}
	seen := map[string]bool{}
	for i := range c.Sources {
		s := &c.Sources[i]
		if s.Name == "" {
			errs = append(errs, fmt.Errorf("source #%d: missing name", i+1))
			continue
		}
		if seen[s.Name] {
			errs = append(errs, fmt.Errorf("source %q: duplicate name", s.Name))
		}
		seen[s.Name] = true
		errs = append(errs, s.Resolve(getenv))
	}
	for _, s := range c.Sources {
		if s.Link != "" && (!seen[s.Link] || s.Link == s.Name) {
			errs = append(errs, fmt.Errorf("source %q: link %q is not another source", s.Name, s.Link))
		}
	}
	if c.Store != nil {
		errs = append(errs, c.Store.resolve(getenv)...)
	}
	if c.Alerts != nil {
		if err := c.Alerts.Resolve(getenv); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (st *Store) resolve(getenv func(string) string) []error {
	var errs []error
	switch {
	case st.Type != "mongo":
		errs = append(errs, fmt.Errorf("store: unsupported type %q", st.Type))
	case st.URIEnv == "":
		errs = append(errs, errors.New("store: missing uri_env"))
	default:
		st.URI = getenv(st.URIEnv)
		if st.URI == "" {
			errs = append(errs, fmt.Errorf("store: environment variable %s is empty", st.URIEnv))
		}
	}
	if st.InventoryTTL != "" {
		d, err := time.ParseDuration(st.InventoryTTL)
		if err != nil || d < 0 {
			errs = append(errs, fmt.Errorf("store: invalid inventory_ttl %q", st.InventoryTTL))
		}
		st.TTL = d
	}
	return errs
}

// PortalURIEnv is the MongoDB address of the customer portal, with its own
// user (deploy/mongo-portal.js). It wins over uri_env.
const PortalURIEnv = "CAIRN_PORTAL_MONGO_URI"

// LoadStore reads only the "store" part of the file. The customer portal
// starts with it: it must not need, nor hold, the tokens of the sources.
func LoadStore(path string, getenv func(string) string) (*Store, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c struct {
		Store *Store `json:"store"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if c.Store == nil {
		return nil, fmt.Errorf(`no "store" in %s: the portal needs MongoDB`, path)
	}
	return c.Store.forPortal(getenv)
}

// DefaultStore is that of an installation without cairn.json (see Default).
func DefaultStore(getenv func(string) string) (*Store, error) {
	return defaultStore().forPortal(getenv)
}

func defaultStore() *Store { return &Store{Type: "mongo", URIEnv: MongoEnv, Database: "cairn"} }

func (st *Store) forPortal(getenv func(string) string) (*Store, error) {
	return st, errors.Join(st.resolve(func(name string) string {
		return cmp.Or(getenv(PortalURIEnv), getenv(name))
	})...)
}

// Resolve validates one source on its own and reads its secrets with getenv.
func (s *Source) Resolve(getenv func(string) string) error {
	errs := s.checkBackup()
	if s.Type == "dir" {
		return errors.Join(errs...) // a local folder: no url, no secret
	}
	if s.Type == "gdrive" && s.URL == "" {
		s.URL = GoogleAPI
	}
	if s.Type == "discord" {
		if s.URL == "" {
			s.URL = DiscordAPI
		}
		if !s.DiscordIDs() {
			errs = append(errs, fmt.Errorf("source %q: guild and channels must be the numeric ids of the Discord server and of its ticket categories or channels", s.Name))
		}
	}
	if s.HasDevices() {
		if _, err := gear.Parse(s.HostList()); err != nil {
			errs = append(errs, fmt.Errorf("source %q: hosts: %w", s.Name, err))
		}
	} else if err := checkURL(s.URL); err != nil {
		errs = append(errs, fmt.Errorf("source %q: %w", s.Name, err))
	}
	if s.OptionalSignIn() {
		errs = append(errs, s.CheckLabels())
		if s.TokenEnv == "" && s.IdentifierEnv == "" {
			return errors.Join(errs...) // it has no sign-in of its own
		}
	}
	if s.TokenEnv == "" {
		return errors.Join(append(errs, fmt.Errorf("source %q: missing token_env", s.Name))...)
	}
	s.Token = getenv(s.TokenEnv)
	if s.Token == "" {
		errs = append(errs, fmt.Errorf("source %q: environment variable %s is empty", s.Name, s.TokenEnv))
	}
	if s.ClientTokenEnv != "" {
		if !s.TakesClientToken() && (s.Type != "snmp" || s.IdentifierEnv == "") {
			errs = append(errs, fmt.Errorf("source %q: client_token_env is only for pterodactyl, pelican, ovh and SNMP v3", s.Name))
		} else if s.ClientToken = getenv(s.ClientTokenEnv); s.ClientToken == "" {
			errs = append(errs, fmt.Errorf("source %q: environment variable %s is empty", s.Name, s.ClientTokenEnv))
		}
	}
	if s.NeedsClientToken() && s.ClientTokenEnv == "" {
		errs = append(errs, fmt.Errorf("source %q: %s needs client_token_env", s.Name, s.Type))
	}
	if s.NeedsIdentifier() || (s.OptionalSignIn() || s.Type == "snmp") && s.IdentifierEnv != "" {
		if s.IdentifierEnv == "" {
			errs = append(errs, fmt.Errorf("source %q: %s needs identifier_env", s.Name, s.Type))
		} else if s.Identifier = getenv(s.IdentifierEnv); s.Identifier == "" {
			errs = append(errs, fmt.Errorf("source %q: environment variable %s is empty", s.Name, s.IdentifierEnv))
		}
	}
	return errors.Join(errs...)
}

// NeedsIdentifier: this type signs in with two values, not one token.
func (s *Source) NeedsIdentifier() bool {
	return slices.Contains([]string{"whmcs", "pufferpanel", "pufferpanel-backups", "s3", "ovh", "redfish", "ipmi"}, s.Type)
}

// NeedsClientToken: this type signs in with a third value, the consumer key.
func (s *Source) NeedsClientToken() bool { return s.Type == "ovh" }

// TakesClientToken: ClientToken has a use for this type.
func (s *Source) TakesClientToken() bool { return s.CanRestart() || s.NeedsClientToken() }

// HasDevices: this type reads a list of devices instead of one address.
func (s *Source) HasDevices() bool {
	return s.Type == "redfish" || s.Type == "ipmi" || s.Type == "snmp"
}

// HostList is Hosts as gear.Parse reads it.
func (s *Source) HostList() string { return strings.Join(s.Hosts, "\n") }

// OptionalSignIn: this type has no sign-in of its own; a proxy in front of it
// may ask for one.
func (s *Source) OptionalSignIn() bool { return s.Type == "loki" || s.Type == "prometheus" }

// ChannelIDs splits Channels.
func (s *Source) ChannelIDs() []string {
	return strings.FieldsFunc(s.Channels, func(r rune) bool { return r == ',' || r == ';' || unicode.IsSpace(r) })
}

// DiscordIDs checks the identifiers of a discord source.
func (s *Source) DiscordIDs() bool {
	ids := s.ChannelIDs()
	return isSnowflake(s.Guild) && len(ids) > 0 && !slices.ContainsFunc(ids, func(id string) bool { return !isSnowflake(id) })
}

// isSnowflake: a Discord identifier.
func isSnowflake(id string) bool {
	return len(id) >= 15 && len(id) <= 20 && !strings.ContainsFunc(id, func(r rune) bool { return r < '0' || r > '9' })
}

var labelRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,99}$`)

// CheckLabels validates what only Loki and Prometheus sources have.
func (s *Source) CheckLabels() error {
	var errs []error
	for _, l := range []string{s.HostLabel, s.ServiceLabel} {
		if l != "" && !labelRe.MatchString(l) {
			errs = append(errs, fmt.Errorf("source %q: invalid label name %q", s.Name, l))
		}
	}
	if len(s.Tenant) > 150 || strings.ContainsFunc(s.Tenant, func(r rune) bool { return r <= ' ' || r > '~' }) {
		errs = append(errs, fmt.Errorf("source %q: invalid tenant", s.Name))
	}
	return errors.Join(errs...)
}

// CanRestart: this type restarts servers once it has a client key.
func (s *Source) CanRestart() bool { return s.Type == "pterodactyl" || s.Type == "pelican" }

// CA is what the adapters trust on top of the system: a path or a PEM.
func (s *Source) CA() string { return cmp.Or(s.CAPEM, s.CAFile) }

// MongoEnv is enough to start without any cairn.json: everything else is
// then set in the console.
const MongoEnv = "CAIRN_MONGO_URI"

// Default is the configuration of an installation without cairn.json.
func Default(getenv func(string) string) (*Config, error) {
	c := &Config{Store: defaultStore(), KeyFile: "cairn.key",
		Extensions: Extensions{Dir: "extensions"}}
	c.selfBackupDir(getenv)
	return c, c.resolve(getenv)
}

// checkBackup validates the backup options and parses max_age.
func (s *Source) checkBackup() []error {
	var errs []error
	bad := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("source %q: "+format, append([]any{s.Name}, a...)...))
	}
	if !IsBackup(s.Type) {
		if s.MaxAgeRaw != "" || s.Link != "" {
			bad("max_age and link are only for backup sources")
		}
		return errs
	}
	if s.MaxAgeRaw != "" {
		d, err := ParseAge(s.MaxAgeRaw)
		if err != nil || d < time.Hour {
			bad("invalid max_age %q (at least 1h, e.g. \"48h\" or \"8d\")", s.MaxAgeRaw)
		}
		s.MaxAge = d
	}
	switch s.Type {
	case "s3":
		if s.Bucket == "" {
			bad("s3 needs bucket")
		}
		if s.Region == "" {
			s.Region = "us-east-1"
		}
		if s.Addressing != "" && s.Addressing != "path" && s.Addressing != "virtual" {
			bad(`addressing must be "path" or "virtual"`)
		}
	case "gdrive":
		if s.Folder == "" {
			bad("gdrive needs folder (the id at the end of the folder url)")
		}
	case "dir":
		if s.Path == "" {
			bad("dir needs path")
		}
	}
	return errs
}

// ParseAge accepts Go durations plus a day suffix ("8d").
func ParseAge(v string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(v, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days <= 0 || days > 3650 {
			return 0, fmt.Errorf("invalid days %q", v)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	return time.ParseDuration(v)
}

// checkURL refuses plain http except on localhost.
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid url %q", raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		h := u.Hostname()
		if h == "localhost" || h == "127.0.0.1" || h == "::1" {
			return nil
		}
		return fmt.Errorf("url %q must use https", raw)
	default:
		return fmt.Errorf("url %q: unsupported scheme", raw)
	}
}

// LoadMapping reads an optional mapping file: {"service-ref": "server-ref"}.
func LoadMapping(path string) (map[string]string, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read mapping: %w", err)
	}
	m := map[string]string{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse mapping: %w", err)
	}
	return m, nil
}
