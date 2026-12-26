package extension

import (
	"context"
	"fmt"
	"slices"

	"github.com/kenyrb974/cairn/internal/store"
)

// What an extension needs from the others, and with which it cannot run.
// Only those that are enabled count, except for a dependency that is missing.

// Dependency is another extension this one works with.
type Dependency struct {
	ID      string `json:"id"`
	Version string `json:"version"` // constraint
	// Optional: it also works without the other one. When the other one is
	// enabled, its version must still fit.
	Optional bool `json:"optional,omitempty"`
}

// Conflict is another extension that must not run at the same time.
type Conflict struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"` // constraint; empty: every version
	Reason  string `json:"reason,omitempty"`  // for the administrator
}

func (c Conflict) with(id, version string) bool {
	return c.ID == id && (c.Version == "" || fits(c.Version, version))
}

// fits: a constraint or a version nobody can read fits nothing.
func fits(constraint, version string) bool {
	c, err := ParseConstraint(constraint)
	if err != nil {
		return false
	}
	v, err := ParseSemver(version)
	return err == nil && c.Allows(v)
}

// checkRelations tells why m cannot run among the others.
func checkRelations(m *Manifest, all []store.Extension) error {
	for _, d := range m.Dependencies {
		i := slices.IndexFunc(all, func(e store.Extension) bool { return e.ID == d.ID })
		if d.Optional && (i < 0 || !all[i].Enabled) {
			continue
		}
		if i < 0 {
			return fmt.Errorf("elle a besoin de l'extension %s %s, qui n'est pas installée", d.ID, d.Version)
		}
		if !fits(d.Version, all[i].Version) {
			return fmt.Errorf("elle a besoin de l'extension %s %s, et c'est la version %s qui est installée", d.ID, d.Version, all[i].Version)
		}
		if !all[i].Enabled {
			return fmt.Errorf("active d'abord l'extension %s, dont elle a besoin", d.ID)
		}
	}
	for _, e := range all {
		if !e.Enabled || e.ID == m.ID {
			continue
		}
		found := slices.IndexFunc(m.Conflicts, func(c Conflict) bool { return c.with(e.ID, e.Version) })
		var c Conflict
		if found >= 0 {
			c = m.Conflicts[found]
		} else if o, err := ManifestOf(e, e.Version); err == nil {
			if found = slices.IndexFunc(o.Conflicts, func(c Conflict) bool { return c.with(m.ID, m.Version) }); found >= 0 {
				c = o.Conflicts[found]
			}
		}
		if found < 0 {
			continue
		}
		why := ""
		if c.Reason != "" {
			why = " (" + c.Reason + ")"
		}
		return fmt.Errorf("elle ne peut pas marcher en même temps que l'extension %s %s%s : désactive d'abord l'une des deux", e.ID, e.Version, why)
	}
	return nil
}

// checkDependents tells which enabled extension would no longer find the
// version it needs, if m ran.
func checkDependents(m *Manifest, all []store.Extension) error {
	for _, e := range all {
		if !e.Enabled || e.ID == m.ID {
			continue
		}
		o, err := ManifestOf(e, e.Version)
		if err != nil {
			continue
		}
		for _, d := range o.Dependencies {
			if d.ID == m.ID && !fits(d.Version, m.Version) {
				return fmt.Errorf("l'extension %s %s a besoin de %s %s, pas de la version %s : mets-la à jour ou désactive-la d'abord", e.ID, e.Version, d.ID, d.Version, m.Version)
			}
		}
	}
	return nil
}

// dependents lists the enabled extensions that cannot run without id.
func (a *Admin) dependents(ctx context.Context, id string) ([]string, error) {
	all, err := a.Store.Extensions(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range all {
		if m, err := ManifestOf(e, e.Version); err == nil && e.Enabled && m.Requires(id) {
			out = append(out, e.ID)
		}
	}
	return out, nil
}

// Requires reports whether the extension cannot run without id.
func (m *Manifest) Requires(id string) bool {
	return slices.ContainsFunc(m.Dependencies, func(d Dependency) bool { return d.ID == id && !d.Optional })
}
