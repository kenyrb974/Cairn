// Package settings holds what administrators set in the console: sources,
// alert channels, scheduled tasks and finance settings.
//
// One rule decides between the console and the files (cairn.json,
// tasks.json, finance.json): what was set in the console wins, and the
// file applies to everything else. Files are never written. Removing a
// console setting gives its place back to the file.
//
// Secrets are sealed before they reach the store, and never come back to
// the pages: a form left empty keeps the stored one, unless the address it
// would be sent to changes.
package settings

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/assistant"
	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/monthly"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/selfbackup"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
)

// Keys of the store.
const (
	sourcePrefix  = "source:"
	channelPrefix = "channel:"
	pausePrefix   = "pause:"
	KeyAlerts     = "alerts"
	KeyTasks      = "tasks"
	KeyFinance    = "finance"
	KeySignIn     = "signin"
)

func SourceKey(name string) string  { return sourcePrefix + name }
func ChannelKey(name string) string { return channelPrefix + name }

// Origin tells where a setting comes from.
type Origin string

const (
	File    Origin = "file"
	Console Origin = "console"
	Default Origin = "default" // set nowhere
)

// UserError is a sentence written for the person who fills the form.
type UserError string

func (e UserError) Error() string { return string(e) }

// Errors shown on the forms. They never repeat what was typed.
var (
	ErrName        = UserError("Nom invalide : 32 caractères au plus, en minuscules, chiffres, tirets ou soulignés.")
	ErrExists      = UserError("Ce nom est déjà pris : choisis-en un autre.")
	ErrUnknown     = UserError("Ce réglage n'existe plus.")
	ErrType        = UserError("Ce type de système ne se règle pas dans la console.")
	ErrAddress     = UserError("Adresse invalide : elle commence par https:// et ne contient ni identifiant, ni « ? », ni « # ».")
	ErrHTTPS       = UserError("L'adresse doit commencer par https://, sauf pour un système installé sur la même machine que Cairn.")
	ErrSecret      = UserError("Il manque le jeton ou le mot de passe.")
	ErrSecretAgain = UserError("L'adresse a changé : retape le jeton ou le mot de passe. Cairn n'envoie jamais un secret enregistré à une nouvelle adresse.")
	ErrSecretChars = UserError("Le jeton contient un espace ou un caractère impossible : recopie-le en entier.")
	ErrGoogleKey   = UserError("Colle le contenu du fichier JSON de la clé Google, pas son chemin.")
	ErrPVEToken    = UserError("Le jeton Proxmox s'écrit utilisateur@domaine!nom=secret : recopie-le en entier.")
	ErrPBSToken    = UserError("Le jeton Proxmox Backup Server s'écrit utilisateur@domaine!nom:secret : recopie-le en entier.")
	ErrCA          = UserError("Le certificat doit commencer par « -----BEGIN CERTIFICATE----- ».")
	ErrLabel       = UserError("Étiquette ou espace Loki invalide : une étiquette s'écrit sans accent ni espace, par exemple host.")
	ErrLink        = UserError("Le système lié n'existe pas.")
	ErrMaxAge      = UserError("Âge maximal invalide : écris par exemple 48h ou 8d, une heure au moins.")
	ErrBucket      = UserError("Il manque le nom du bucket.")
	ErrDir         = UserError("Ce dossier n'est pas dans la liste autorisée sur la machine de Cairn (variable CAIRN_BACKUP_DIRS).")
	ErrFolder      = UserError("Il manque l'identifiant du dossier Google Drive.")
	ErrDevices     = UserError("Liste d'appareils invalide : une adresse par ligne, sans https://, puis le nom de la machine si besoin. 60 lignes au plus.")
	ErrSNMPShort   = UserError("En SNMP v3, chaque mot de passe a au moins 8 caractères.")
	ErrDiscord     = UserError("Identifiants Discord invalides : colle les numéros du serveur et des catégories ou salons de tickets, pas leurs noms.")
	ErrEvents      = UserError("Choisis au moins un type d'alerte.")
	ErrChat        = UserError("Il manque l'identifiant de la conversation Telegram.")
	ErrSMTP        = UserError("Serveur d'envoi invalide : écris son nom et son port, par exemple smtp.exemple.fr:587.")
	ErrNtfy        = UserError("Adresse ntfy invalide : elle commence par https:// et finit par le nom du sujet, par exemple https://ntfy.example.com/cairn.")
	ErrEmail       = UserError("Adresse e-mail invalide.")
	ErrUnreadable  = UserError("Le secret enregistré est illisible : la clé de chiffrement a changé. Retape-le.")
)

// Source is a source and where it was set.
type Source struct {
	config.Source
	Origin Origin
	InFile bool // a source of cairn.json has this name
	Paused bool
	Err    error // it cannot be used as it is stored
	Meta   store.Setting
}

// Channel is an alert channel and where it was set.
type Channel struct {
	alert.Channel
	Origin Origin
	InFile bool
	Err    error
	Meta   store.Setting
}

// State is the effective configuration. It is never changed once built.
type State struct {
	mark string // of what was read, see markOf

	Sources  []Source
	Channels []Channel

	Repeat       string
	RepeatEvery  time.Duration
	RepeatOrigin Origin
	RepeatMeta   store.Setting

	Tasks       *tasks.Config // never nil
	TasksOrigin Origin
	TasksMeta   store.Setting

	Customers []Entry[ManualCustomer] // typed in the console, sorted by name
	Machines  []Entry[ManualMachine]
	Services  []Entry[ManualService]
	Links     core.Mapping // service -> server, set by an administrator
	// TicketLinks ties a contact or a ticket to a customer, by hand.
	TicketLinks map[string]string
	// Own are the servers nobody pays for, by reference.
	Own map[string]core.OwnUse

	Ranges       []Entry[IPRange]       // sorted by address
	Reservations []Entry[IPReservation] // the ID is the address

	SignIn     SignIn // external sign-in of the team
	SignInMeta store.Setting

	finance     *finance.Settings
	FinanceMeta store.Setting

	SelfBackup     *selfbackup.Setting // backups of Cairn itself, nil: not chosen
	SelfBackupMeta store.Setting

	UsageLimits     metrics.Limits // when a machine is to be watched
	UsageLimitsMeta store.Setting
	OwnLimits       map[string]OwnLimits // of some machines, by reference
	Checks          []Check              // addresses to look at, by name
	JobLimits       JobLimits            // operations at once
	JobLimitsMeta   store.Setting
	Players         Players // counted on the game servers
	PlayersMeta     store.Setting
	Monthly         monthly.Choice // what the file of the month holds
	MonthlyMeta     store.Setting

	// Catalogues are the addresses of the lists of extensions to read.
	Catalogues     []string
	CataloguesMeta store.Setting

	// GitHubToken reads private repositories, "" without one.
	GitHubToken string
	GitHubMeta  store.Setting
	Menu        *Menu // nil: that of the distribution, or everything
	MenuMeta    store.Setting

	Assistant     *assistant.Config // nil: off
	AssistantMeta store.Setting

	Problems []string // settings that could not be read
}

func (st *State) Source(name string) (Source, bool) {
	for _, s := range st.Sources {
		if s.Name == name {
			return s, true
		}
	}
	return Source{}, false
}

func (st *State) Channel(name string) (Channel, bool) {
	for _, c := range st.Channels {
		if c.Name == name {
			return c, true
		}
	}
	return Channel{}, false
}

// AlertConfig returns the channels that work, resolved.
func (st *State) AlertConfig() *alert.Config {
	c := &alert.Config{RepeatEvery: st.RepeatEvery}
	for _, ch := range st.Channels {
		if ch.Err == nil {
			c.Channels = append(c.Channels, ch.Channel)
		}
	}
	return c
}

// Manager reads and changes the settings. It is safe for concurrent use.
type Manager struct {
	Store store.SettingsStore
	Box   *secret.Box

	File        *config.Config // cairn.json, resolved
	FileTasks   *tasks.Config  // tasks.json, nil without
	Refresh     time.Duration  // inventory interval when no task sets it; 0: never
	FinancePath string         // finance.json, may not exist
	Now         func() time.Time

	// Build turns a source into its adapter.
	Build func(config.Source) (core.Collector, error)
	// OnChange applies a new state to what is running.
	OnChange func(context.Context, *State) error

	mu    sync.Mutex // one change at a time
	state atomic.Pointer[State]
}

// State returns the current settings; Reload must have run once.
func (m *Manager) State() *State { return m.state.Load() }

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Reload reads the settings and applies them.
func (m *Manager) Reload(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reload(ctx)
}

func (m *Manager) reload(ctx context.Context) error {
	st, err := m.build(ctx)
	if err != nil {
		return err
	}
	m.state.Store(st)
	if m.OnChange != nil {
		return m.OnChange(ctx, st)
	}
	return nil
}

// markOf changes with any setting, whoever wrote it.
func markOf(list []store.Setting) string {
	h := sha256.New()
	for _, v := range list {
		fmt.Fprintf(h, "%q %d %d %q %q\n", v.Key, v.Version, v.UpdatedAt.UnixNano(), v.Value, v.Sealed)
	}
	return string(h.Sum(nil))
}

// Follow applies what another Cairn, or a command, wrote in the database,
// and tells each change and failure.
func (m *Manager) Follow(ctx context.Context, every time.Duration, tell func(error)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if changed, err := m.CatchUp(ctx); ctx.Err() == nil && (changed || err != nil) {
			tell(err)
		}
	}
}

// CatchUp reads the settings again if they changed.
func (m *Manager) CatchUp(ctx context.Context) (changed bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := m.Store.Settings(ctx)
	if err != nil {
		return false, err
	}
	if st := m.state.Load(); st != nil && st.mark == markOf(list) {
		return false, nil
	}
	return true, m.reload(ctx)
}

type secrets map[string]string

func (s secrets) get(k string) string { return s[k] }

func (m *Manager) open(v store.Setting) (secrets, error) {
	if v.Sealed == "" {
		return secrets{}, nil
	}
	raw, err := m.Box.Open(v.Sealed, "setting:"+v.Key)
	if err != nil {
		return nil, ErrUnreadable
	}
	out := secrets{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, ErrUnreadable
	}
	return out, nil
}

func (m *Manager) build(ctx context.Context) (*State, error) {
	list, err := m.Store.Settings(ctx)
	if err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	set := map[string]store.Setting{}
	for _, v := range list {
		set[v.Key] = v
	}
	st := &State{mark: markOf(list), RepeatOrigin: Default, RepeatEvery: 6 * time.Hour, Repeat: "6h"}
	bad := func(what string, err error) {
		st.Problems = append(st.Problems, what+" : "+err.Error())
	}

	for _, s := range m.File.Sources {
		if _, ok := set[SourceKey(s.Name)]; !ok {
			st.Sources = append(st.Sources, Source{Source: s, Origin: File, InFile: true})
		}
	}
	for _, v := range list { // sorted by key
		name, ok := strings.CutPrefix(v.Key, sourcePrefix)
		if !ok {
			continue
		}
		s := Source{Origin: Console, Meta: v, InFile: slices.ContainsFunc(m.File.Sources, func(f config.Source) bool { return f.Name == name })}
		sec, err := m.open(v)
		if jerr := json.Unmarshal([]byte(v.Value), &s.Source); jerr != nil {
			err = jerr
		}
		s.Name = name
		nameSecrets(&s.Source, sec)
		if err == nil {
			err = s.Source.Resolve(sec.get)
		}
		if s.Type == "dir" && !slices.Contains(m.File.BackupDirs, s.Path) {
			err = ErrDir // no longer allowed
		}
		s.Err = err
		st.Sources = append(st.Sources, s)
	}
	for i := range st.Sources {
		_, st.Sources[i].Paused = set[pausePrefix+SourceKey(st.Sources[i].Name)]
	}
	slices.SortStableFunc(st.Sources, func(a, b Source) int { return strings.Compare(a.Name, b.Name) })

	if a := m.File.Alerts; a != nil {
		if a.Repeat != "" {
			st.Repeat, st.RepeatEvery, st.RepeatOrigin = a.Repeat, a.RepeatEvery, File
		}
		for _, ch := range a.Channels {
			if _, ok := set[ChannelKey(ch.Name)]; !ok {
				st.Channels = append(st.Channels, Channel{Channel: ch, Origin: File, InFile: true})
			}
		}
	}
	for _, v := range list {
		name, ok := strings.CutPrefix(v.Key, channelPrefix)
		if !ok {
			continue
		}
		c := Channel{Origin: Console, Meta: v}
		if a := m.File.Alerts; a != nil {
			c.InFile = slices.ContainsFunc(a.Channels, func(f alert.Channel) bool { return f.Name == name })
		}
		sec, err := m.open(v)
		if jerr := json.Unmarshal([]byte(v.Value), &c.Channel); jerr != nil {
			err = jerr
		}
		c.Name = name
		if err == nil {
			c.Channel, err = resolveChannel(c.Channel, sec["secret"])
		}
		c.Err = err
		st.Channels = append(st.Channels, c)
	}
	slices.SortStableFunc(st.Channels, func(a, b Channel) int { return strings.Compare(a.Name, b.Name) })
	if v, ok := set[KeyAlerts]; ok {
		var a alert.Config
		err := json.Unmarshal([]byte(v.Value), &a)
		if err == nil {
			err = a.Resolve(secrets{}.get)
		}
		if err != nil {
			bad(KeyAlerts, err)
		} else {
			st.Repeat, st.RepeatEvery, st.RepeatOrigin = a.Repeat, a.RepeatEvery, Console
		}
		st.RepeatMeta = v
	}

	st.Tasks, st.TasksOrigin = m.fileTasks()
	if v, ok := set[KeyTasks]; ok {
		c, err := parseTasks([]byte(v.Value))
		if err != nil {
			// Nothing runs rather than something else than what was asked.
			bad(KeyTasks, err)
			c, _ = parseTasks([]byte("{}"))
		}
		st.Tasks, st.TasksOrigin, st.TasksMeta = c, Console, v
	}
	if v, ok := set[KeyFinance]; ok {
		f, err := finance.ParseSettings([]byte(v.Value), KeyFinance)
		if err != nil {
			bad(KeyFinance, err)
			f = nil
		}
		st.finance, st.FinanceMeta = f, v
	}
	if v, ok := set[KeySignIn]; ok {
		var err error
		if st.SignIn, err = m.signIn(v); err != nil {
			bad(KeySignIn, err)
		}
		st.SignInMeta = v
	}
	if v, ok := set[KeyAssistant]; ok {
		if err := m.readAssistant(st, v); err != nil {
			bad(KeyAssistant, err)
		}
	}
	if v, ok := set[KeyGitHub]; ok {
		if err := m.readGitHub(st, v); err != nil {
			bad(KeyGitHub, err)
		}
	}
	st.manual(list, bad)
	st.selfBackup(set, bad)
	st.usageLimits(list, set, bad)
	st.checks(list, bad)
	st.jobLimits(set, bad)
	st.players(set, bad)
	st.monthly(set, bad)
	st.menu(set, bad)
	st.catalogues(set, bad)
	st.addresses(list, bad)
	return st, nil
}

func parseTasks(raw []byte) (*tasks.Config, error) {
	var dir struct {
		ReportsDir string `json:"reports_dir"`
	}
	c, err := tasks.ParseConfig(raw, "console")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &dir); err != nil {
		return nil, err
	}
	c.NoFiles, c.QuietInventory = dir.ReportsDir == "", true
	return c, nil
}

// fileTasks is what runs when the console sets nothing: tasks.json, or
// the watch of the expiry dates, and the inventory every Refresh.
func (m *Manager) fileTasks() (*tasks.Config, Origin) {
	origin := Default
	c, _ := tasks.ParseConfig([]byte("{}"), "default")
	c.NoFiles = true
	if m.FileTasks != nil {
		cp := *m.FileTasks
		c, origin = &cp, File
	} else if m.Refresh > 0 {
		c.Expiry = &tasks.ExpirySpec{Spec: tasks.Spec{Schedule: tasks.DefaultExpiry}}
		c.Expiry.Options.Defaults()
	}
	if m.Refresh > 0 && (c.Inventory == nil || c.Inventory.Disabled) {
		c.Inventory, c.QuietInventory = &tasks.Spec{Schedule: "every " + shortDuration(m.Refresh)}, true
	}
	return c, origin
}

// shortDuration writes "15m", not "15m0s".
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// Finance returns the finance settings in force. Without any, the error
// is os.ErrNotExist.
func (m *Manager) Finance() (*finance.Settings, error) {
	st := m.State()
	if st.finance != nil {
		return st.finance, nil
	}
	if st.FinanceMeta.Key != "" {
		return nil, errors.New("les réglages de la console sont illisibles : enregistre-les à nouveau")
	}
	if m.FinancePath == "" {
		return nil, os.ErrNotExist
	}
	return finance.LoadSettings(m.FinancePath)
}

func (m *Manager) FinanceOrigin() Origin {
	if m.State().FinanceMeta.Key != "" {
		return Console
	}
	if m.FinancePath != "" {
		if _, err := os.Stat(m.FinancePath); err == nil {
			return File
		}
	}
	return Default
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// --- writing ----------------------------------------------------------------

// save seals the secrets, writes one setting and applies the result.
func (m *Manager) save(ctx context.Context, key string, value any, sec secrets, version int, by string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.put(ctx, key, value, sec, version, by); err != nil {
		return err
	}
	return m.reload(ctx)
}

func (m *Manager) put(ctx context.Context, key string, value any, sec secrets, version int, by string) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	v := store.Setting{Key: key, Value: string(raw), Version: version, UpdatedAt: m.now().UTC(), UpdatedBy: by}
	if len(sec) > 0 {
		plain, err := json.Marshal(sec)
		if err != nil {
			return err
		}
		if v.Sealed, err = m.Box.Seal(string(plain), "setting:"+key); err != nil {
			return err
		}
	}
	return m.Store.SaveSetting(ctx, v)
}

// Remove deletes a console setting: the file applies again, if it has one.
func (m *Manager) Remove(ctx context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.Store.DeleteSetting(ctx, key); err != nil {
		return err
	}
	if err := m.Store.DeleteSetting(ctx, pausePrefix+key); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return m.reload(ctx)
}

// PauseSource stops or resumes reading a source, whatever its origin.
func (m *Manager) PauseSource(ctx context.Context, name string, paused bool, by string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.State().Source(name)
	if !ok {
		return store.ErrNotFound
	}
	if s.Paused == paused {
		return nil
	}
	key := pausePrefix + SourceKey(name)
	var err error
	if paused {
		err = m.put(ctx, key, struct{}{}, nil, 0, by)
	} else {
		err = m.Store.DeleteSetting(ctx, key)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrSettingChanged) {
		return err
	}
	return m.reload(ctx)
}

// SaveTasks replaces the scheduled tasks.
func (m *Manager) SaveTasks(ctx context.Context, c *tasks.Config, version int, by string) error {
	c = storedTasks(c)
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if _, err := parseTasks(raw); err != nil {
		return err
	}
	return m.save(ctx, KeyTasks, c, nil, version, by)
}

// storedTasks drops the default folder when no report goes to a file.
func storedTasks(c *tasks.Config) *tasks.Config {
	cp := *c
	if cp.NoFiles {
		cp.ReportsDir = ""
	}
	return &cp
}

// SaveFinance replaces the finance settings.
func (m *Manager) SaveFinance(ctx context.Context, f *finance.Settings, version int, by string) error {
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if _, err := finance.ParseSettings(raw, KeyFinance); err != nil {
		return err
	}
	return m.save(ctx, KeyFinance, f, nil, version, by)
}

// SaveRepeat sets how often a lasting problem is reported again.
func (m *Manager) SaveRepeat(ctx context.Context, repeat string, version int, by string) error {
	c := alert.Config{Repeat: repeat}
	if err := c.Resolve(secrets{}.get); err != nil {
		return err
	}
	return m.save(ctx, KeyAlerts, c, nil, version, by)
}

// --- importing the files ------------------------------------------------------

// Importable lists the settings that still come from the files and can be
// copied into the console. A "dir" source cannot: a path of the machine
// is only ever set by who has access to the machine.
func (m *Manager) Importable() []string {
	st := m.State()
	var out []string
	for _, s := range st.Sources {
		if s.Origin == File && s.Type != "dir" {
			out = append(out, SourceKey(s.Name))
		}
	}
	for _, c := range st.Channels {
		if c.Origin == File {
			out = append(out, ChannelKey(c.Name))
		}
	}
	if st.RepeatOrigin == File {
		out = append(out, KeyAlerts)
	}
	if st.TasksOrigin == File {
		out = append(out, KeyTasks)
	}
	if m.FinanceOrigin() == File {
		out = append(out, KeyFinance)
	}
	return out
}

// Import copies one of Importable into the console, secrets included. The
// file is left as it is.
func (m *Manager) Import(ctx context.Context, key, by string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.State()
	var err error
	name := key[strings.Index(key, ":")+1:]
	switch {
	case key == KeyAlerts:
		err = m.put(ctx, key, alert.Config{Repeat: st.Repeat}, nil, 0, by)
	case key == KeyTasks:
		err = m.put(ctx, key, storedTasks(st.Tasks), nil, 0, by)
	case key == KeyFinance:
		var f *finance.Settings
		if f, err = m.Finance(); err == nil {
			err = m.put(ctx, key, f, nil, 0, by)
		}
	case strings.HasPrefix(key, sourcePrefix):
		s, ok := st.Source(name)
		if !ok || s.Origin != File || s.Type == "dir" {
			return ErrUnknown
		}
		src := s.Source
		if src.CAPEM, err = caText(src); err != nil {
			return err
		}
		if src.Type == "gdrive" && !strings.HasPrefix(strings.TrimSpace(src.Token), "{") {
			raw, rerr := os.ReadFile(src.Token)
			if rerr != nil {
				return rerr
			}
			src.Token = string(raw)
		}
		err = m.put(ctx, key, storedSource(src), sourceSecrets(src), 0, by)
	case strings.HasPrefix(key, channelPrefix):
		c, ok := st.Channel(name)
		if !ok || c.Origin != File {
			return ErrUnknown
		}
		err = m.put(ctx, key, storedChannel(c.Channel), channelSecrets(c.Channel.Secret()), 0, by)
	default:
		return ErrUnknown
	}
	if err != nil {
		return err
	}
	return m.reload(ctx)
}
