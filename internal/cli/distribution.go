package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/distribution"
)

func init() {
	register(command{
		name:    "distribution",
		summary: "make a Cairn of your own: name, logo, colour, extensions and defaults in a folder (docs/DISTRIBUTION.md)",
		sub: map[string]command{
			"init":  {name: "init", args: "<folder>", summary: "write the files of a new distribution", setup: distributionInit},
			"check": {name: "check", args: "<folder>", summary: "check a distribution and its extensions; nothing is installed", setup: distributionCheck},
		},
	})
}

// openDistribution reads the folder named by CAIRN_DISTRIBUTION; nil when
// there is none.
func openDistribution(env Env) (*distribution.Distribution, error) {
	dir := env.Getenv(distribution.Env)
	if dir == "" {
		return nil, nil
	}
	return distribution.Load(dir, Version)
}

func liveBrand(d *distribution.Distribution, st any, logf func(string, ...any)) *brand.Live {
	bs, _ := st.(brand.Store)
	return &brand.Live{Base: d.Look(), Store: bs, Logf: logf}
}

func distributionInit(fs *flag.FlagSet) func(Env) error {
	name := fs.String("name", "", "name shown instead of Cairn (required)")
	color := fs.String("color", "", "main colour, e.g. #2b59c3 (default: that of Cairn)")
	return func(env Env) error {
		if err := wantArgs(env, 1, 1); err != nil {
			return err
		}
		if *name == "" {
			return errors.New("-name is missing")
		}
		files, err := distribution.Scaffold(brand.Brand{Name: *name, Color: *color}, distribution.Defaults{}, Version)
		if err != nil {
			return err
		}
		dir := env.Args[0]
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if list, err := os.ReadDir(dir); err != nil {
			return err
		} else if len(list) > 0 {
			return fmt.Errorf("%s n'est pas vide : rien n'a été écrit", dir)
		}
		for n, data := range files {
			if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
				return err
			}
		}
		fmt.Fprintf(env.Out, "Distribution créée dans %s. La suite est dans LISEZMOI.md.\n", dir)
		return nil
	}
}

func distributionCheck(fs *flag.FlagSet) func(Env) error {
	return func(env Env) error {
		if err := wantArgs(env, 1, 1); err != nil {
			return err
		}
		d, err := distribution.Load(env.Args[0], Version)
		if err != nil {
			return err
		}
		exts, err := d.Check(Version)
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "%s %s : distribution valide\n", d.Name, d.Version)
		if d.Cairn != "" {
			fmt.Fprintf(env.Out, "  prévue pour Cairn %s, vérifiée avec %s\n", d.Cairn, Version)
		}
		for _, m := range exts {
			fmt.Fprintf(env.Out, "  extension %s %s\n", m.ID, m.Version)
		}
		return nil
	}
}
