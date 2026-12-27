// Package distribution reads a distribution: a folder that turns the public
// Cairn into the one of a hoster, without changing its code. It holds a name,
// a colour, logos, fonts, extensions and default settings.
//
// A distribution never decides alone: what an administrator sets in the
// console wins, and its extensions stay off until one of them approves them.
// It holds no secret and no source.
package distribution

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/tasks"
	"github.com/kenyrb974/cairn/internal/tenant"
)

const (
	// File is at the root of the folder.
	File = "distribution.json"
	// FormatVersion is that of File.
	FormatVersion = 1
	// Env names the folder to use.
	Env = "CAIRN_DISTRIBUTION"

	maxFile       = 256 << 10
	maxExtensions = 50
)

// Distribution is the content of distribution.json.
type Distribution struct {
	Format  int    `json:"distribution_version"`
	ID      string `json:"id"`   // short name, never shown to customers
	Name    string `json:"name"` // replaces "Cairn" in the console
	Version string `json:"version"`
	// Cairn is the versions it was tried with, e.g. ">=0.3.0, <0.4.0".
	Cairn      string      `json:"cairn,omitempty"`
	Brand      Brand       `json:"brand,omitzero"`
	Defaults   Defaults    `json:"defaults,omitzero"`
	Extensions []Extension `json:"extensions,omitempty"`

	dir   string
	brand brand.Brand
	tasks *tasks.Config
}

// Brand names files of the folder.
type Brand struct {
	Color    string `json:"color,omitempty"`
	Logo     string `json:"logo,omitempty"`
	LogoDark string `json:"logo_dark,omitempty"`
	Icon     string `json:"icon,omitempty"`
	Fonts    Fonts  `json:"fonts,omitzero"`
}

// Fonts replace those of Cairn, family by family.
type Fonts struct {
	Title []Font `json:"title,omitempty"` // titles, name, large figures
	Text  []Font `json:"text,omitempty"`
	Mono  []Font `json:"mono,omitempty"` // addresses, commands, logs
}

// Font names a WOFF2 file of the folder.
type Font struct {
	File   string `json:"file"`
	Weight string `json:"weight,omitempty"` // "400", or "300 900" when variable
}

// Defaults apply where neither the console, nor a file, nor an option says
// otherwise.
type Defaults struct {
	Lang     string          `json:"lang,omitempty"`      // fr or en
	TimeZone string          `json:"time_zone,omitempty"` // e.g. "Europe/Paris"
	Tasks    json.RawMessage `json:"tasks,omitempty"`     // as in tasks.json
	Menu     *settings.Menu  `json:"menu,omitempty"`      // pages hidden from the menu, and links
	// Portal is how the customer portal looks, and where it leads.
	Portal *tenant.Defaults `json:"portal,omitempty"`
	// Catalogues are the addresses of extension catalogues to offer.
	Catalogues []string `json:"catalogues,omitempty"`
}

// Extension is an archive shipped in the folder.
type Extension struct {
	ID      string `json:"id"`
	Archive string `json:"archive"` // path in the folder; its signature is next to it, in .sig
	SHA256  string `json:"sha256"`
	// AllowUnsigned accepts an archive nobody signed.
	AllowUnsigned bool `json:"allow_unsigned,omitempty"`
}

var (
	idRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	sumRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ErrIncompatible: made for another version of Cairn.
var ErrIncompatible = errors.New("distribution incompatible")

// Load reads a folder and refuses what could not work, for this version of
// Cairn. It does not open the archives: see Check.
func Load(dir, cairn string) (*Distribution, error) {
	d, err := load(dir, cairn)
	if err != nil {
		return nil, fmt.Errorf("distribution %s : %w", dir, err)
	}
	return d, nil
}

func load(dir, cairn string) (*Distribution, error) {
	root, err := os.OpenRoot(dir) // no path of the file can leave it
	if err != nil {
		return nil, err
	}
	defer root.Close()
	raw, err := readFile(root, File, maxFile)
	if err != nil {
		return nil, err
	}
	d := &Distribution{dir: dir}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(d); err != nil {
		return nil, fmt.Errorf("%s : %w", File, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s : du texte suit le JSON", File)
	}
	if d.Format != FormatVersion {
		return nil, fmt.Errorf("distribution_version %d, cette version de Cairn lit la version %d", d.Format, FormatVersion)
	}
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if !idRE.MatchString(d.ID) {
		bad("id %q : 40 caractères au plus, minuscules, chiffres et tirets", d.ID)
	}
	if strings.TrimSpace(d.Name) == "" {
		bad("name manque")
	}
	if _, err := extension.ParseSemver(d.Version); err != nil {
		bad("version : %w", err)
	}
	if err := d.compatible(cairn); err != nil {
		errs = append(errs, err)
	}

	d.brand = brand.Brand{Name: d.Name, Color: d.Brand.Color}
	for _, f := range []struct {
		field, path string
		to          **brand.Image
	}{{"logo", d.Brand.Logo, &d.brand.Logo}, {"logo_dark", d.Brand.LogoDark, &d.brand.LogoDark}, {"icon", d.Brand.Icon, &d.brand.Icon}} {
		if f.path == "" {
			continue
		}
		data, err := readFile(root, f.path, brand.MaxImage)
		if err == nil {
			*f.to, err = brand.NewImage(data)
		}
		if err != nil {
			bad("brand.%s : %w", f.field, err)
		}
	}
	for _, f := range []struct {
		field string
		list  []Font
		to    *[]brand.Font
	}{{"title", d.Brand.Fonts.Title, &d.brand.Fonts.Title}, {"text", d.Brand.Fonts.Text, &d.brand.Fonts.Text}, {"mono", d.Brand.Fonts.Mono, &d.brand.Fonts.Mono}} {
		if len(f.list) > brand.MaxFonts {
			bad("brand.fonts.%s : %d fichiers au plus", f.field, brand.MaxFonts)
			continue
		}
		for _, x := range f.list {
			data, err := readFile(root, x.File, brand.MaxFont)
			var font brand.Font
			if err == nil {
				font, err = brand.NewFont(data, x.Weight)
			}
			if err != nil {
				bad("brand.fonts.%s, %q : %w", f.field, x.File, err)
				continue
			}
			*f.to = append(*f.to, font)
		}
	}
	if d.Brand.LogoDark != "" && d.Brand.Logo == "" {
		bad("brand.logo_dark va avec brand.logo")
	}
	if err := d.brand.Validate(); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, d.Defaults.check(&d.tasks)...)
	if len(d.Extensions) > maxExtensions {
		bad("plus de %d extensions", maxExtensions)
	}
	seen := map[string]bool{}
	for i, x := range d.Extensions {
		if err := extension.CheckID(x.ID); err != nil {
			bad("extension n°%d : %w", i+1, err)
			continue
		}
		if seen[x.ID] {
			bad("extension %s : en double", x.ID)
		}
		seen[x.ID] = true
		if !sumRE.MatchString(x.SHA256) {
			bad("extension %s : sha256 manque ou est invalide : 64 chiffres hexadécimaux, donnés par sha256sum", x.ID)
		}
		if st, err := root.Stat(filepath.FromSlash(x.Archive)); err != nil {
			bad("extension %s : %w", x.ID, err)
		} else if !st.Mode().IsRegular() {
			bad("extension %s : %q n'est pas un fichier", x.ID, x.Archive)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *Distribution) compatible(cairn string) error {
	if d.Cairn == "" {
		return nil
	}
	want, err := extension.ParseConstraint(d.Cairn)
	if err != nil {
		return err
	}
	// A development build has no version to compare.
	if v, err := extension.ParseSemver(strings.TrimPrefix(cairn, "v")); err == nil && !want.Allows(v) {
		return fmt.Errorf("%w : elle demande Cairn %s, et c'est la version %s qui tourne", ErrIncompatible, d.Cairn, v)
	}
	return nil
}

func (f Defaults) check(out **tasks.Config) []error {
	var errs []error
	if f.Lang != "" && f.Lang != "fr" && f.Lang != "en" {
		errs = append(errs, fmt.Errorf("defaults.lang %q : fr ou en", f.Lang))
	}
	if f.TimeZone != "" {
		if _, err := time.LoadLocation(f.TimeZone); err != nil {
			errs = append(errs, fmt.Errorf("defaults.time_zone : %w", err))
		}
	}
	if _, err := settings.CleanCatalogues(f.Catalogues); err != nil {
		errs = append(errs, fmt.Errorf("defaults.catalogues : %w", err))
	}
	if f.Menu != nil {
		if err := f.Menu.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("defaults.menu : %w Pages qui peuvent être cachées : %s", err, strings.Join(settings.MenuKeys, ", ")))
		}
	}
	if f.Portal != nil {
		if err := f.Portal.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("defaults.portal : %w", err))
		}
	}
	if len(f.Tasks) == 0 {
		return errs
	}
	c, err := tasks.ParseConfig(f.Tasks, "defaults.tasks")
	if err != nil {
		return append(errs, err)
	}
	// Suspending customers is decided by a person, on each installation.
	if c.Overdue != nil && c.Overdue.Mode == tasks.ModeApply {
		return append(errs, errors.New("defaults.tasks.overdue : une distribution ne peut pas suspendre des clients d'office, mets le mode \"simulation\""))
	}
	var set struct {
		ReportsDir string `json:"reports_dir"`
	}
	if err := json.Unmarshal(f.Tasks, &set); err != nil {
		return append(errs, err)
	}
	c.NoFiles = set.ReportsDir == ""
	*out = c
	return errs
}

func readFile(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return nil, err
	} else if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s n'est pas un fichier", name)
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("%s dépasse %d Ko", name, limit>>10)
	}
	return raw, nil
}

// Look is its brand; that of a nil distribution is empty.
func (d *Distribution) Look() brand.Brand {
	if d == nil {
		return brand.Brand{}
	}
	return d.brand
}

// Tasks returns a copy of the default tasks, nil without any.
func (d *Distribution) Tasks() *tasks.Config {
	if d == nil || d.tasks == nil {
		return nil
	}
	c := *d.tasks
	return &c
}

// Catalogues are those it offers until the console sets its own.
func (d *Distribution) Catalogues() []string {
	if d == nil {
		return nil
	}
	list, _ := settings.CleanCatalogues(d.Defaults.Catalogues) // checked when it was read
	return list
}

// Menu is the one it sets, empty without any.
func (d *Distribution) Menu() settings.Menu {
	if d == nil || d.Defaults.Menu == nil {
		return settings.Menu{}
	}
	return *d.Defaults.Menu
}

// Portal is what it sets for the customer portal, empty without any.
func (d *Distribution) Portal() tenant.Defaults {
	if d == nil || d.Defaults.Portal == nil {
		return tenant.Defaults{}
	}
	return *d.Defaults.Portal
}

// Lang and TimeZone return other when the distribution sets nothing.
func (d *Distribution) Lang(other string) string {
	if d == nil || d.Defaults.Lang == "" {
		return other
	}
	return d.Defaults.Lang
}

func (d *Distribution) TimeZone(other string) string {
	if d == nil || d.Defaults.TimeZone == "" {
		return other
	}
	return d.Defaults.TimeZone
}
