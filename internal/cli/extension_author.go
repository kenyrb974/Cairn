package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func extNew(fs *flag.FlagSet) func(Env) error {
	var p extension.Project
	fs.StringVar(&p.ID, "id", "", "identifier, never to change, e.g. org.example.counter (required)")
	fs.StringVar(&p.Name, "name", "", "name shown in the console (default: last part of the id)")
	fs.StringVar(&p.Description, "description", "", "what it does, in a sentence")
	fs.StringVar(&p.Author, "author", "", "who makes it (required)")
	fs.StringVar(&p.License, "license", "Apache-2.0", "licence, e.g. MIT, or Proprietary")
	fs.BoolVar(&p.Portal, "portal", false, "with a page for the customers")
	lang := fs.String("lang", "go", "language: go or python")
	return func(env Env) error {
		if err := wantArgs(env, 1, 1); err != nil {
			return err
		}
		if p.ID == "" || p.Author == "" {
			return errors.New("-id and -author are required")
		}
		switch *lang {
		case "go":
		case "python":
			p.Python = true
		default:
			return fmt.Errorf("-lang %q: go or python expected", *lang)
		}
		files, err := p.Files(Version)
		if err != nil {
			return err
		}
		if err := writeProject(env.Args[0], files); err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "Extension créée dans %s. La suite est dans LISEZMOI.md.\n", env.Args[0])
		return nil
	}
}

// writeProject fills a folder that is new or empty.
func writeProject(dir string, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if list, err := os.ReadDir(dir); err != nil {
		return err
	} else if len(list) > 0 {
		return fmt.Errorf("%s n'est pas vide : rien n'a été écrit", dir)
	}
	for name, data := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func extTry(fs *flag.FlagSet) func(Env) error {
	t := extension.Tryout{Config: map[string]string{}, Values: map[string]string{}}
	pairs := func(to map[string]string) func(string) error {
		return func(s string) error {
			k, v, ok := strings.Cut(s, "=")
			if !ok {
				return errors.New("expected key=value")
			}
			to[k] = v
			return nil
		}
	}
	fs.Func("set", "setting `key=value`; repeat for several", pairs(t.Config))
	fs.StringVar(&t.Form, "form", "", "send this form of the page given by -page, and show what comes next")
	fs.Func("value", "with -form, what to type in a field: `name=text`; repeat for several", pairs(t.Values))
	fs.StringVar(&t.Job, "job", "", "run this long work of the manifest until it ends")
	fs.StringVar(&t.JobArgs, "args", "", "with -job, its arguments in JSON")
	fs.StringVar(&t.API, "api", "", "ask its API this address, e.g. orders?state=open")
	secretKey := fs.String("secret", "", "read this setting from the standard input, to keep it out of the shell history")
	fs.StringVar(&t.Page, "page", "", "only this page, e.g. notes?sort=name")
	fs.StringVar(&t.Lang, "lang", "fr", "language of the pages: fr or en")
	fs.BoolVar(&t.AllowUnconfined, "allow-unconfined", false, "run it even where Cairn cannot isolate it: only your own code")
	asJSON := fs.Bool("json", false, "JSON output")
	timeout := fs.Duration("timeout", 2*time.Minute, "global timeout")
	return func(env Env) error {
		if err := wantArgs(env, 1, 1); err != nil {
			return err
		}
		if t.Lang != "fr" && t.Lang != "en" {
			return errors.New("-lang: fr or en expected")
		}
		if t.Form == "" && len(t.Values) > 0 || t.Job == "" && t.JobArgs != "" {
			return errors.New("-value goes with -form, and -args with -job")
		}
		m, err := extension.Validate(env.Args[0], Version)
		if err != nil {
			return err
		}
		if st, err := os.Stat(env.Args[0]); err != nil {
			return err
		} else if st.IsDir() {
			_, t.Archive, _, err = extension.Pack(env.Args[0])
			if err != nil {
				return err
			}
		} else if t.Archive, err = os.ReadFile(env.Args[0]); err != nil {
			return err
		}
		if *secretKey != "" {
			raw, err := io.ReadAll(io.LimitReader(env.In, 8192))
			if err != nil {
				return err
			}
			t.Config[*secretKey] = strings.TrimSpace(string(raw))
		}
		for k := range t.Config {
			if k != *secretKey && slices.ContainsFunc(m.Config, func(f extension.ConfigField) bool { return f.Key == k && f.Type == "secret" }) {
				return fmt.Errorf("%s est un secret : utilise -secret %s, puis tape-le sur l'entrée standard", k, k)
			}
		}
		for _, f := range m.Config {
			if f.Required && f.Default == "" && t.Config[f.Key] == "" {
				how := "-set " + f.Key + "=..."
				if f.Type == "secret" {
					how = "-secret " + f.Key
				}
				return fmt.Errorf("le réglage « %s » est obligatoire : %s", f.Label, how)
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		ctx, cancel := context.WithTimeout(ctx, *timeout)
		defer cancel()
		t.Version = Version
		r, err := t.Run(ctx)
		if r == nil {
			return err
		}
		if *asJSON {
			err = errors.Join(err, writeJSON(env.Out, r))
		} else {
			printTry(env.Out, m, r, err == nil)
		}
		if n := r.Failed(); err == nil && n > 0 {
			err = fmt.Errorf("%d essai(s) sur %d en échec", n, len(r.Steps))
		}
		return err
	}
}

func extRun(fs *flag.FlagSet) func(Env) error {
	asJSON := fs.Bool("json", false, "JSON output")
	return withExt(fs, 1, 1000, func(e *extEnv) error {
		x, _, err := e.read(e.Args[0])
		if err != nil {
			return err
		}
		if len(e.Args) == 1 {
			list := extension.CommandsOf(x)
			if *asJSON {
				return writeJSON(e.Out, append([]extension.CommandDecl{}, list...))
			}
			if len(list) == 0 {
				e.say("Cette extension n'a pas de commande, ou n'est pas activée.")
			}
			tw := tabwriter.NewWriter(e.Out, 0, 2, 3, ' ', 0)
			for _, c := range list {
				fmt.Fprintf(tw, "%s\t%s\n", c.Name, c.Label)
			}
			return tw.Flush()
		}
		sup := &extension.Supervisor{Store: e.st, Dir: e.admin.Dir, Version: Version, Secrets: e.admin.Secrets, Zone: e.s.dist.TimeZone("Europe/Paris"),
			AllowUnconfined: e.s.cfg.Extensions.AllowUnconfined}
		v, err := e.admin.Command(e.ctx, sup, e.actor, x.ID, e.Args[1], e.Args[2:])
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(e.Out, v)
		}
		printView(e.Out, v)
		return nil
	})
}

var tryKinds = map[string]string{"page": "Page", "widget": "Bloc", "portal": "Page du client Alice", "home": "Bloc sur l'accueil du client Alice", "collect": "Données apportées", "invoices": "Factures", "task": "Tâche",
	"form": "Formulaire", "job": "Travail", "api": "API"}

func printTry(w io.Writer, m *extension.Manifest, r *extension.TryResult, started bool) {
	if started {
		fmt.Fprintf(w, "%s %s tourne, avec des données inventées. Isolation : %s.\n", m.Name, m.Version, confinementLabel(r.Confinement))
	}
	for _, s := range r.Steps {
		mark := "ok"
		if s.Err != "" {
			mark = "ÉCHEC"
		}
		fmt.Fprintf(w, "\n[%s] %s\n", mark, strings.TrimSpace(tryKinds[s.Kind]+" "+s.Name))
		if s.Err != "" {
			fmt.Fprintln(w, "  "+printable(s.Err))
		}
		if s.Note != "" {
			fmt.Fprintln(w, "  "+printable(s.Note))
		}
		if s.View != nil {
			printView(w, s.View)
		}
	}
	section := func(title string, lines []string) {
		if len(lines) > 0 {
			fmt.Fprintf(w, "\n%s\n", title)
			for _, l := range lines {
				fmt.Fprintln(w, "  "+printable(l))
			}
		}
	}
	section("Alertes qui seraient parties", r.Alerts)
	section("Journal", r.Log)
}

// printable keeps what comes from an extension from driving the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' || r >= 0x7f && r < 0xa0 {
			return ' '
		}
		return r
	}, s)
}

// printView writes a page as text: enough to check what it says.
func printView(out io.Writer, v *protocol.View) {
	w := tabwriter.NewWriter(out, 0, 2, 3, ' ', 0)
	defer w.Flush()
	line := func(parts ...string) {
		for i := range parts {
			parts[i] = strings.ReplaceAll(printable(parts[i]), "\t", " ")
		}
		fmt.Fprintln(w, "  "+strings.Join(parts, "\t"))
	}
	if v.Title != "" {
		line("# " + v.Title)
	}
	for _, b := range v.Blocks {
		switch b.Type {
		case "heading", "section":
			line("## " + b.Text)
		case "notice":
			line("(" + firstNonEmpty(b.Tone, "info") + ") " + b.Text)
		case "stats":
			for _, s := range b.Stats {
				line(s.Label, s.Value)
			}
		case "table":
			line(slices.Clone(b.Columns)...)
			for i, r := range b.Rows {
				if i == 20 {
					line(fmt.Sprintf("... %d lignes de plus", len(b.Rows)-i))
					break
				}
				line(slices.Clone(r)...)
			}
		case "list":
			for _, i := range b.Items {
				line("- " + i)
			}
		case "links", "tabs":
			for _, l := range b.Links {
				line("→ "+l.Label, linkOf(l))
			}
		case "form":
			line("[formulaire " + b.Form.Name + "]")
			for _, f := range b.Form.Fields {
				line("  "+f.Label, f.Type, f.Value)
			}
			line("  [" + b.Form.Button + "]")
		case protocol.BlockTransferRequest:
			line("[formulaire de Cairn : accès à l'ancien serveur]", b.Service)
		case "code":
			if b.Title != "" {
				line("--- " + b.Title)
			}
			for l := range strings.Lines(b.Text) { // to copy: not in columns
				line(strings.TrimRight(l, "\r\n"))
			}
		case "chart":
			line(fmt.Sprintf("[graphique] %s, %d points", b.Chart.Title, len(b.Chart.Labels)))
		case "progress":
			line(fmt.Sprintf("%s %d/%d", b.Text, b.Done, b.Total))
		default:
			line(b.Text) // text, job
		}
		w.Flush()
	}
}

func linkOf(l protocol.Link) string {
	if l.Portal != "" {
		return "espace client : " + strings.TrimSpace(l.Portal+" "+l.Service)
	}
	return "/" + l.Path
}
