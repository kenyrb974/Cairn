// Package extension installs, runs and watches Cairn's extensions: separate
// programs that talk to Cairn over their standard input and output (package
// sdk/protocol) and only reach what an administrator approved.
//
// What an operator wants is written in the store (Admin). `cairn web`
// applies it (Supervisor), so the console and the command line share one path.
package extension

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

const (
	ManifestFile    = "cairn-extension.json"
	ManifestVersion = 1
	maxManifest     = 64 << 10
)

// Manifest describes an extension. docs/extension-manifest.schema.json is
// the same contract for editors.
type Manifest struct {
	Schema          string        `json:"$schema,omitempty"`
	ManifestVersion int           `json:"manifest_version"`
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Description     string        `json:"description"`
	Version         string        `json:"version"`
	Author          string        `json:"author"`
	License         string        `json:"license"`
	Homepage        string        `json:"homepage,omitempty"`
	Repository      string        `json:"repository,omitempty"` // GitHub "owner/name", for updates
	Compatibility   Compatibility `json:"compatibility"`
	Runtime         Runtime       `json:"runtime"`
	Permissions     []string      `json:"permissions,omitempty"`
	Events          []string      `json:"events,omitempty"`
	Publishes       []string      `json:"publishes,omitempty"` // events for other extensions
	Webhooks        []HookDecl    `json:"webhooks,omitempty"`
	Dependencies    []Dependency  `json:"dependencies,omitempty"`
	Conflicts       []Conflict    `json:"conflicts,omitempty"`
	Config          []ConfigField `json:"config,omitempty"`
	Tasks           []TaskDecl    `json:"tasks,omitempty"`
	Jobs            []JobDecl     `json:"jobs,omitempty"`     // long works it may start
	Commands        []CommandDecl `json:"commands,omitempty"` // cairn extensions run
	Rights          []RightDecl   `json:"rights,omitempty"`   // of the team, inside this extension
	UI              *UI           `json:"ui,omitempty"`
	// Themes are looks an administrator may add to the customer portal.
	Themes []brand.ThemeFile `json:"themes,omitempty"`
	// Identity are sign-in providers an administrator may offer to the
	// customers.
	Identity []Identity `json:"identity,omitempty"`
	// Translations: by language ("en"), a text of this manifest and what to
	// show instead.
	Translations map[string]map[string]string `json:"translations,omitempty"`
}

type Compatibility struct {
	APIVersion string `json:"api_version"`     // "v1"
	Cairn      string `json:"cairn,omitempty"` // e.g. ">=0.3.0"
}

type Runtime struct {
	Type     string `json:"type"`     // "process"
	Protocol string `json:"protocol"` // "jsonrpc-stdio"
	// Commands maps a platform ("linux/amd64", or "any") to the program,
	// a file of the archive.
	Commands map[string]string `json:"commands"`
	// Interpreter runs the program: "python3" or "node". Empty: the
	// program runs by itself.
	Interpreter string    `json:"interpreter,omitempty"`
	Resources   Resources `json:"resources,omitzero"`
}

type Resources struct {
	MemoryMB   int `json:"memory_mb,omitempty"`   // default 128, at most 1024
	CPUPercent int `json:"cpu_percent,omitempty"` // of one core over a minute; default 50, at most 100
}

// ConfigField is a setting the administrator fills in the console.
type ConfigField struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Help     string `json:"help,omitempty"`
	Type     string `json:"type"` // string, secret, number, bool, url
	Default  string `json:"default,omitempty"`
	Required bool   `json:"required,omitempty"`
}

type TaskDecl struct {
	Name  string `json:"name"`
	Every string `json:"every"` // Go duration, at least 1m
}

// JobDecl is a long work, shown and stopped in the operations of the console.
type JobDecl struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	// Resume: run it again by itself when Cairn or the extension stopped in
	// the middle. Only for a work that does nothing twice.
	Resume bool `json:"resume,omitempty"`
}

// CommandDecl is a command of `cairn extensions run`.
type CommandDecl struct {
	Name  string `json:"name"`
	Label string `json:"label"` // what it does, and what it expects
}

// HookDecl is an address where other programs send messages.
type HookDecl struct {
	Name  string `json:"name"`
	Label string `json:"label"` // which program is expected, for the administrator
}

// RightDecl is something not everyone of the team may do in the extension.
// An administrator gives it to roles; until then only administrators have it.
type RightDecl struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Help  string `json:"help,omitempty"`
}

// PageDecl is another entry of the menu.
type PageDecl struct {
	Path  string `json:"path"` // what "page" receives
	Label string `json:"label"`
	Right string `json:"right,omitempty"` // in rights: who lacks it has neither the entry nor the pages below Path
	Under string `json:"under,omitempty"` // "/" or the path of an entry: a tab of that page, not an entry of the menu
}

// PortalPageDecl is another page in the customer portal.
type PortalPageDecl struct {
	Path  string `json:"path"` // what "portal" receives
	Label string `json:"label"`
	Under string `json:"under,omitempty"` // as in PageDecl
	// OwnerOnly, with portal_shared: not for the collaborators.
	OwnerOnly bool `json:"owner_only,omitempty"`
}

// WidgetDecl is a block in a page of the console.
type WidgetDecl struct {
	Name  string `json:"name"` // what "widget" receives
	Label string `json:"label"`
	On    string `json:"on"` // dashboard, server, service or customer
	Right string `json:"right,omitempty"`
}

// Where a block may be.
const (
	OnDashboard = "dashboard"
	OnServer    = "server"
	OnService   = "service"
	OnCustomer  = "customer"
)

type UI struct {
	Menu   string     `json:"menu,omitempty"`   // label of the page; needs ui:page
	Widget string     `json:"widget,omitempty"` // title of the dashboard block; needs ui:widget
	Portal string     `json:"portal,omitempty"` // label of the page in the customer portal; needs portal:page
	Pages  []PageDecl `json:"pages,omitempty"`  // more entries of the menu, under the one of menu
	// PortalPages are more pages for the customers, under the one of portal.
	PortalPages []PortalPageDecl `json:"portal_pages,omitempty"`
	// Widgets are more blocks, also in the page of a server, a service or a
	// customer; they need ui:widget. PortalWidget is the title of a block on
	// the home page of the customers; it needs portal.
	Widgets      []WidgetDecl `json:"widgets,omitempty"`
	PortalWidget string       `json:"portal_widget,omitempty"`
	// PortalShared lets the owner of a customer account give the pages and the
	// block of the customers to a collaborator who has all the services.
	PortalShared bool `json:"portal_shared,omitempty"`
}

// maxRights keeps the settings of the roles readable.
const maxRights = 20

// maxPages keeps the menu readable.
const maxPages = 6

const (
	maxTabs    = 6 // of one page
	maxWidgets = 6
)

// checkTabs checks the pages of one menu. under gives where each page is, by
// path.
func checkTabs(what string, paths, under []string) error {
	tabs, entries := map[string]int{}, 0
	for i, p := range paths {
		u := under[i]
		if u == "" {
			entries++
			continue
		}
		if tabs[u]++; tabs[u] > maxTabs {
			return fmt.Errorf("%s : %d onglets au plus sous %q", what, maxTabs, cut(u, 60))
		}
		if j := slices.Index(paths, u); u != "/" && (j < 0 || under[j] != "") {
			return fmt.Errorf("%s : %q est sous %q, qui n'est pas une entrée du menu", what, cut(p, 60), cut(u, 60))
		}
	}
	if entries > maxPages {
		return fmt.Errorf("%s : %d entrées au plus dans le menu, le reste en onglets (under)", what, maxPages)
	}
	return nil
}

var pageRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}(/[a-z0-9][a-z0-9-]{0,40}){0,3}$`)

const (
	defaultMemoryMB = 128
	maxMemoryMB     = 1024
	minMemoryMB     = 16
	defaultCPU      = 50
	maxCPU          = 100
)

var (
	idRE     = regexp.MustCompile(`^[a-z][a-z0-9-]*(\.[a-z0-9][a-z0-9-]*){2,}$`)
	langRE   = regexp.MustCompile(`^[a-z]{2}$`)
	keyRE    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
	repoRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)
	platRE   = regexp.MustCompile(`^(linux|windows|darwin|freebsd)/(amd64|arm64)$`)
	fieldTyp = []string{"string", "secret", "number", "bool", "url"}
	interps  = []string{"python3", "node"}
)

// CheckID refuses anything but a reverse domain name: ids become folder
// names, so nothing else may get in.
func CheckID(id string) error {
	if len(id) > 100 || !idRE.MatchString(id) || strings.HasSuffix(id, "-") {
		return fmt.Errorf("identifiant %q invalide : attendu un nom inversé en minuscules, par exemple org.exemple.mon-extension", id)
	}
	return nil
}

// ParseManifest reads and checks a manifest. Unknown fields are refused:
// a typo in "permissions" must not go unnoticed.
func ParseManifest(raw []byte) (*Manifest, error) {
	if len(raw) > maxManifest {
		return nil, errors.New("manifeste trop grand")
	}
	if err := noDuplicateKeys(raw); err != nil {
		return nil, fmt.Errorf("manifeste : %w", err)
	}
	var v struct {
		ManifestVersion int `json:"manifest_version"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("manifeste illisible : %w", err)
	}
	if v.ManifestVersion != ManifestVersion {
		return nil, fmt.Errorf("%w : manifest_version %d, cette version de Cairn lit la version %d", ErrIncompatible, v.ManifestVersion, ManifestVersion)
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("manifeste invalide : %w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("manifeste invalide : %w", err)
	}
	return &m, nil
}

// noDuplicateKeys: two tools could read a different value of the same key.
func noDuplicateKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var walk func(depth int) error
	walk = func(depth int) error {
		if depth > 20 {
			return errors.New("trop de niveaux")
		}
		t, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		seen := map[string]bool{}
		for dec.More() {
			if d == '{' {
				k, err := dec.Token()
				if err != nil {
					return err
				}
				if s := strings.ToLower(k.(string)); seen[s] { // encoding/json ignores case
					return fmt.Errorf("champ %q en double", k)
				} else {
					seen[s] = true
				}
			}
			if err := walk(depth + 1); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	if err := walk(0); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("un seul objet JSON attendu")
	}
	return nil
}

func (m *Manifest) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	check := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	text := func(name, s string, max int, required bool) {
		switch {
		case required && strings.TrimSpace(s) == "":
			bad("%s manque", name)
		case utf8.RuneCountInString(s) > max:
			bad("%s dépasse %d caractères", name, max)
		case strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }):
			bad("%s contient un caractère invisible", name)
		}
	}
	check(CheckID(m.ID))
	text("name", m.Name, 60, true)
	text("description", m.Description, 300, true)
	text("author", m.Author, 100, true)
	text("license", m.License, 60, true)
	_, err := ParseSemver(m.Version)
	check(err)
	if m.Homepage != "" && (!strings.HasPrefix(m.Homepage, "https://") || strings.ContainsAny(m.Homepage, " \"<>\\")) {
		bad("homepage : adresse https attendue")
	}
	text("homepage", m.Homepage, 300, false)
	if m.Repository != "" && (!repoRE.MatchString(m.Repository) || strings.Contains(m.Repository, "..")) {
		bad("repository : attendu propriétaire/dépôt")
	}

	if m.Compatibility.APIVersion == "" {
		bad("compatibility.api_version manque")
	}
	if m.Compatibility.Cairn != "" {
		_, err := ParseConstraint(m.Compatibility.Cairn)
		check(err)
	}

	r := m.Runtime
	if r.Type != "process" {
		bad("runtime.type : seul \"process\" existe")
	}
	if r.Protocol != "jsonrpc-stdio" {
		bad("runtime.protocol : seul \"jsonrpc-stdio\" existe")
	}
	if r.Interpreter != "" && !slices.Contains(interps, r.Interpreter) {
		bad("runtime.interpreter : attendu %s", strings.Join(interps, " ou "))
	}
	if len(r.Commands) == 0 {
		bad("runtime.commands manque")
	}
	for plat, cmd := range r.Commands {
		if plat != "any" && !platRE.MatchString(plat) {
			bad("runtime.commands : plateforme %q inconnue", plat)
		}
		if plat == "any" && r.Interpreter == "" {
			bad("runtime.commands : \"any\" demande un interpreter")
		}
		if err := checkRelPath(cmd); err != nil {
			bad("runtime.commands : %w", err)
		}
	}
	if q := r.Resources.MemoryMB; q != 0 && (q < minMemoryMB || q > maxMemoryMB) {
		bad("runtime.resources.memory_mb : entre %d et %d", minMemoryMB, maxMemoryMB)
	}
	if q := r.Resources.CPUPercent; q < 0 || q > maxCPU {
		bad("runtime.resources.cpu_percent : entre 1 et %d", maxCPU)
	}

	if len(m.Permissions) > 40 {
		bad("trop de permissions")
	}
	seen := map[string]bool{}
	once := func(kind, s string) {
		if seen[kind+s] {
			bad("%s %q en double", kind, s)
		}
		seen[kind+s] = true
	}
	for _, p := range m.Permissions {
		check(CheckPermission(p))
		once("permission", p)
	}
	need := func(perm, why string) {
		if !slices.Contains(m.Permissions, perm) {
			bad("%s demande la permission %s", why, perm)
		}
	}
	for _, e := range m.Events {
		if strings.Contains(e, ":") {
			check(checkForeign(e, m.ID))
		} else if !slices.Contains(protocol.EventTypes, e) {
			bad("événement %q inconnu", e)
		}
		once("événement", e)
	}
	if len(m.Events) > 0 {
		need(PermEvents, "events")
	}
	if len(m.Events) > 100 || len(m.Publishes) > 40 || len(m.Webhooks) > 5 {
		bad("trop d'événements reçus (100) ou publiés (40), ou d'adresses (5)")
	}
	for _, e := range m.Publishes {
		if !topicRE.MatchString(e) {
			bad("événement publié %q : nom invalide", e)
		}
		once("événement publié", e)
	}
	if len(m.Publishes) > 0 {
		need(PermPublish, "publishes")
	}
	for _, h := range m.Webhooks {
		if !keyRE.MatchString(h.Name) {
			bad("adresse %q : nom invalide", h.Name)
		}
		once("adresse", h.Name)
		text("label de l'adresse "+h.Name, h.Label, 80, true)
	}
	if len(m.Webhooks) > 0 {
		need(PermWebhook, "webhooks")
	}
	for _, d := range m.Dependencies {
		check(CheckID(d.ID))
		if d.ID == m.ID {
			bad("une extension ne peut pas dépendre d'elle-même")
		}
		_, err := ParseConstraint(d.Version)
		check(err)
		once("dépendance", d.ID)
	}
	for _, c := range m.Conflicts {
		check(CheckID(c.ID))
		if c.ID == m.ID {
			bad("une extension ne peut pas être incompatible avec elle-même")
		}
		if c.Version != "" {
			_, err := ParseConstraint(c.Version)
			check(err)
		} else if slices.ContainsFunc(m.Dependencies, func(d Dependency) bool { return d.ID == c.ID }) {
			bad("%s est à la fois dans dependencies et dans conflicts", c.ID)
		}
		once("incompatibilité", c.ID)
		text("reason de l'incompatibilité avec "+c.ID, c.Reason, 200, false)
	}
	if len(m.Conflicts) > 20 {
		bad("conflicts : 20 au plus")
	}
	if len(m.Dependencies) > 20 || len(m.Config) > 40 || len(m.Tasks) > 10 {
		bad("trop de dépendances (20), de réglages (40) ou de tâches (10)")
	}
	for _, f := range m.Config {
		if !keyRE.MatchString(f.Key) {
			bad("réglage %q : clé invalide", f.Key)
		}
		once("réglage", f.Key)
		text("label du réglage "+f.Key, f.Label, 80, true)
		text("help du réglage "+f.Key, f.Help, 300, false)
		if !slices.Contains(fieldTyp, f.Type) {
			bad("réglage %q : type attendu parmi %s", f.Key, strings.Join(fieldTyp, ", "))
			continue
		}
		if f.Default != "" && (f.Type == "secret" || f.Type == "url") {
			bad("réglage %q : pas de valeur par défaut pour ce type, l'administrateur la choisit", f.Key)
		} else if f.Default != "" {
			if _, err := f.Check(f.Default); err != nil {
				bad("réglage %q : %w", f.Key, err)
			}
		}
	}
	for _, t := range m.Tasks {
		if !keyRE.MatchString(t.Name) {
			bad("tâche %q : nom invalide", t.Name)
		}
		once("tâche", t.Name)
		if d, err := time.ParseDuration(t.Every); err != nil || d < time.Minute || d > 31*24*time.Hour {
			bad("tâche %q : every attendu entre 1m et 744h", t.Name)
		}
	}
	if len(m.Tasks) > 0 {
		need(PermTasks, "tasks")
	}
	if len(m.Jobs) > 10 {
		bad("jobs : 10 au plus")
	}
	for _, j := range m.Jobs {
		if !keyRE.MatchString(j.Name) {
			bad("travail %q : nom invalide", j.Name)
		}
		once("travail", j.Name)
		text("label du travail "+j.Name, j.Label, 80, true)
	}
	if len(m.Jobs) > 0 {
		need(PermJobs, "jobs")
	}
	if len(m.Commands) > 20 {
		bad("commands : 20 au plus")
	}
	for _, c := range m.Commands {
		if !keyRE.MatchString(c.Name) {
			bad("commande %q : nom invalide", c.Name)
		}
		once("commande", c.Name)
		text("label de la commande "+c.Name, c.Label, 120, true)
	}
	if len(m.Commands) > 0 {
		need(PermCommand, "commands")
	}
	for _, x := range []struct{ perm, with string }{{PermUsage, PermProvide}, {PermRestart, PermProvide}, {PermVault, PermProvide}, {PermVault, PermBackups}, {PermFiles, PermVault}, {PermRecords, PermDomains}, {PermLink, PermBilling}, {PermSuspend, PermBilling}, {PermInvoices, PermBilling}} {
		if slices.Contains(m.Permissions, x.perm) && !slices.Contains(m.Permissions, x.with) {
			bad("%s demande aussi %s", x.perm, x.with)
		}
	}
	_, err = brand.CleanThemes(m.Themes)
	check(err)
	if len(m.Identity) > maxIdentities {
		bad("identity : %d au plus", maxIdentities)
	}
	for _, x := range m.Identity {
		if !keyRE.MatchString(x.ID) || len(x.ID) > 32 {
			bad("fournisseur %q : nom invalide", x.ID)
		}
		once("fournisseur", x.ID)
		text("label du fournisseur "+x.ID, x.Label, 40, true)
		text("help du fournisseur "+x.ID, x.Help, 300, false)
		if err := x.check(); err != nil {
			bad("fournisseur %s : %v", x.ID, err)
		}
	}
	if len(m.Rights) > maxRights {
		bad("rights : %d au plus", maxRights)
	}
	for _, x := range m.Rights {
		if !keyRE.MatchString(x.Name) {
			bad("droit %q : nom invalide", x.Name)
		}
		once("droit", x.Name)
		text("label du droit "+x.Name, x.Label, 80, true)
		text("help du droit "+x.Name, x.Help, 300, false)
	}
	if len(m.Rights) > 0 {
		need(PermPage, "rights")
	}
	if m.UI != nil {
		text("ui.menu", m.UI.Menu, 30, false)
		text("ui.widget", m.UI.Widget, 60, false)
		text("ui.portal", m.UI.Portal, 30, false)
		if m.UI.Portal != "" {
			need(PermPortal, "ui.portal")
		} else if slices.Contains(m.Permissions, PermEntries) {
			bad("portal:form demande ui.portal")
		} else if slices.Contains(m.Permissions, PermRequests) {
			bad("portal:requests demande ui.portal")
		}
		if len(m.UI.PortalPages) > 0 && m.UI.Portal == "" {
			bad("ui.portal_pages : ui.portal, le nom de la page principale, manque")
		}
		if m.UI.PortalWidget != "" && m.UI.Portal == "" {
			bad("ui.portal_widget : ui.portal, le nom de la page principale, manque")
		}
		text("ui.portal_widget", m.UI.PortalWidget, 60, false)
		if m.UI.PortalShared && m.UI.Portal == "" {
			bad("ui.portal_shared : ui.portal, le nom de la page principale, manque")
		}
		var paths, under []string
		for _, p := range m.UI.PortalPages {
			paths, under = append(paths, p.Path), append(under, p.Under)
			if !pageRE.MatchString(p.Path) {
				bad("page %q de l'espace client : chemin invalide", p.Path)
			}
			once("page de l'espace client", p.Path)
			if p.OwnerOnly && !m.UI.PortalShared {
				bad("page %q de l'espace client : owner_only n'a de sens qu'avec ui.portal_shared", p.Path)
			}
			text("ui.portal_pages", p.Label, 30, true)
		}
		if err := checkTabs("ui.portal_pages", paths, under); err != nil {
			bad("%w", err)
		}
		if m.UI.Menu != "" {
			need(PermPage, "ui.menu")
		}
		if len(m.UI.Pages) > 0 && m.UI.Menu == "" {
			bad("ui.pages : ui.menu, le nom de la page principale, manque")
		}
		paths, under = nil, nil
		for _, p := range m.UI.Pages {
			paths, under = append(paths, p.Path), append(under, p.Under)
			if !pageRE.MatchString(p.Path) {
				bad("page %q : chemin invalide", p.Path)
			}
			once("page", p.Path)
			text("ui.pages", p.Label, 30, true)
			if p.Right != "" && !m.hasRight(p.Right) {
				bad("page %q : le droit %q n'est pas dans rights", p.Path, p.Right)
			}
		}
		if err := checkTabs("ui.pages", paths, under); err != nil {
			bad("%w", err)
		}
		if m.UI.Widget != "" {
			need(PermWidget, "ui.widget")
		}
		if len(m.UI.Widgets) > maxWidgets {
			bad("ui.widgets : %d blocs au plus", maxWidgets)
		}
		for _, w := range m.UI.Widgets {
			need(PermWidget, "ui.widgets")
			if !keyRE.MatchString(w.Name) {
				bad("bloc %q : nom invalide", w.Name)
			}
			once("bloc", w.Name)
			text("ui.widgets", w.Label, 60, true)
			switch w.On {
			case OnDashboard:
			case OnServer:
				need(PermInfra, "ui.widgets sur un serveur")
			case OnService, OnCustomer:
				need(PermCustomers, "ui.widgets sur un service ou un client")
			default:
				bad("bloc %q : on vaut dashboard, server, service ou customer", w.Name)
			}
			if w.Right != "" && !m.hasRight(w.Right) {
				bad("bloc %q : le droit %q n'est pas dans rights", w.Name, w.Right)
			}
		}
	}
	if len(errs) == 0 { // otherwise each language would repeat them
		errs = m.checkTranslations()
	}
	return errors.Join(errs...)
}

// ErrIncompatible: the extension is well formed but not for this Cairn.
var ErrIncompatible = errors.New("extension incompatible")

// Compatible checks the protocol, the version of Cairn and the platform.
// A development build of Cairn has no version to compare.
func (m *Manifest) Compatible(cairn string) error {
	if m.Compatibility.APIVersion != protocol.Version {
		return fmt.Errorf("%w : elle parle le protocole %s, Cairn parle %s", ErrIncompatible, m.Compatibility.APIVersion, protocol.Version)
	}
	if c := m.Compatibility.Cairn; c != "" {
		if v, err := ParseSemver(strings.TrimPrefix(cairn, "v")); err == nil {
			want, err := ParseConstraint(c)
			if err != nil {
				return err
			}
			if !want.Allows(v) {
				return fmt.Errorf("%w : elle demande Cairn %s, et c'est la version %s qui tourne", ErrIncompatible, c, v)
			}
		}
	}
	if m.Command() == "" {
		return fmt.Errorf("%w : rien pour %s/%s", ErrIncompatible, runtime.GOOS, runtime.GOARCH)
	}
	return nil
}

// Command is the program for this platform, "" when there is none.
func (m *Manifest) Command() string {
	if c := m.Runtime.Commands[runtime.GOOS+"/"+runtime.GOARCH]; c != "" {
		return c
	}
	return m.Runtime.Commands["any"]
}

func (m *Manifest) MemoryBytes() int64 {
	mb := m.Runtime.Resources.MemoryMB
	if mb == 0 {
		mb = defaultMemoryMB
	}
	return int64(mb) << 20
}

func (m *Manifest) CPUPercent() int {
	if p := m.Runtime.Resources.CPUPercent; p > 0 {
		return p
	}
	return defaultCPU
}

// windowsReserved names open devices on Windows, whatever their folder.
var windowsReserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\..*)?$`)

// checkRelPath accepts only plain relative slash paths that mean the same
// file on every platform.
func checkRelPath(p string) error {
	if p == "" || len(p) > 240 || !utf8.ValidString(p) || path.IsAbs(p) || path.Clean(p) != p {
		return fmt.Errorf("chemin %q refusé", p)
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == "." || part == ".." || windowsReserved.MatchString(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") ||
			strings.ContainsAny(part, `\:*?"<>|`) || strings.ContainsFunc(part, unicode.IsControl) {
			return fmt.Errorf("chemin %q refusé", p)
		}
	}
	return nil
}
