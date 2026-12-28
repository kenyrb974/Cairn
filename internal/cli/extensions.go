package cli

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/extension/sandbox"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

func init() {
	cmd := func(name, args, summary string, setup func(*flag.FlagSet) func(Env) error) command {
		return command{name: name, args: args, summary: summary, setup: setup}
	}
	sub := map[string]command{}
	for _, c := range []command{
		cmd("list", "", "installed extensions and their state", extList),
		cmd("info", "<id>", "everything about one extension", extInfo),
		cmd("permissions", "<id>", "what an extension may do, or asks to do", extPermissions),
		cmd("install", "<source>", "install an archive (.tar.gz) or a GitHub release (github:owner/repo[@tag]); it stays off", extInstall),
		cmd("enable", "<id>", "approve the permissions and start (asks for confirmation)", extEnable),
		cmd("disable", "<id>", "stop; settings and data stay", extDisable),
		cmd("restart", "<id>", "stop and start again", extRestart),
		cmd("revoke", "<id>", "withdraw the access at once", extRevoke),
		cmd("config", "<id> [key=value...]", "show or change the settings", extConfig),
		cmd("run", "<id> [command] [-- arguments]", "run a command of an extension, or list them", extRun),
		cmd("updates", "", "ask GitHub for newer versions", extUpdates),
		cmd("update", "<id> [source]", "install the latest version, or the given one", extUpdate),
		cmd("channel", "<id> [stable|beta|dev]", "show or choose which versions are offered as updates", extChannel),
		cmd("rollback", "<id>", "go back to the version before the last update", extRollback),
		cmd("uninstall", "<id>", "remove with settings and data (asks for confirmation)", extUninstall),
		cmd("logs", "<id>", "last lines of the journal", extLogs),
		cmd("events", "<id>", "events it could not handle; -retry sends them again, -drop forgets them", extEvents),
		cmd("validate", "<path>", "check a folder or an archive without installing it", extValidate),
		cmd("new", "<folder>", "for authors: write a first extension that works, in Go or Python", extNew),
		cmd("try", "<path>", "for authors: run a folder or an archive on invented data and show its pages", extTry),
		cmd("keygen", "<file>", "for authors: create a signing key", extKeygen),
		cmd("pack", "<folder>", "for authors: make the archive, and sign it with -key", extPack),
		cmd("sign", "<archive>...", "for authors: sign archives already made, without rebuilding them", extSign),
	} {
		sub[c.name] = c
	}
	register(command{name: "extensions", summary: "install, approve, watch and remove extensions (see cairn extensions help)", sub: sub})
}

// extEnv is what the commands on installed extensions share.
type extEnv struct {
	Env
	s     *session
	st    extension.Store
	admin *extension.Admin
	ctx   context.Context
	actor string
	close func()
	gh    *extension.GitHub // see github
}

type extFlags struct {
	config  string
	actor   string
	timeout time.Duration
}

func (f *extFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&f.config, "config", "cairn.json", "configuration file")
	fs.StringVar(&f.actor, "actor", "", "who runs the action, for the audit log (default: system user)")
	fs.DurationVar(&f.timeout, "timeout", 5*time.Minute, "global timeout")
}

func (f *extFlags) open(env Env) (*extEnv, error) {
	who := firstNonEmpty(f.actor, env.Getenv("USER"), env.Getenv("USERNAME"))
	if who == "" {
		return nil, errors.New("cannot tell who you are: pass -actor")
	}
	cf := collectFlags{config: f.config, timeout: f.timeout}
	s, err := cf.open(env)
	if err != nil {
		return nil, err
	}
	ctx, cancel := cf.context()
	st, err := openStore(ctx, env, s.cfg)
	if err != nil {
		cancel()
		return nil, err
	}
	end := func() { st.Close(context.WithoutCancel(ctx)); cancel() }
	es, ok := st.(extension.Store)
	if !ok {
		end()
		return nil, errors.New("this store cannot hold extensions")
	}
	return &extEnv{Env: env, s: s, st: es, ctx: ctx, actor: who, close: end, admin: s.extensionAdmin(es, env)}, nil
}

// github uses the token saved in the console, for private repositories.
func (e *extEnv) github() (*extension.GitHub, error) {
	if e.gh != nil {
		return e.gh, nil
	}
	g := &extension.GitHub{}
	if ss, ok := e.st.(store.SettingsStore); ok {
		var err error
		if g.Token, err = (&settings.Manager{Store: ss, Box: e.admin.Secrets}).GitHubToken(e.ctx); err != nil {
			return nil, err
		}
	}
	e.gh = g
	return g, nil
}

func (s *session) extensionAdmin(st extension.Store, env Env) *extension.Admin {
	return &extension.Admin{Store: st, Dir: s.cfg.Extensions.Dir, Version: Version,
		Secrets: &secret.Box{Env: env.Getenv(secret.KeyEnv), Path: s.cfg.KeyFile}}
}

// withExt runs a command that takes min to max arguments.
func withExt(fs *flag.FlagSet, min, max int, run func(e *extEnv) error) func(Env) error {
	var f extFlags
	f.bind(fs)
	return func(env Env) error {
		if err := wantArgs(env, min, max); err != nil {
			return err
		}
		e, err := f.open(env)
		if err != nil {
			return err
		}
		defer e.close()
		return run(e)
	}
}

func wantArgs(env Env, min, max int) error {
	if len(env.Args) < min {
		return errors.New("an argument is missing, see -h")
	}
	if len(env.Args) > max {
		return fmt.Errorf("unexpected argument %q", env.Args[max])
	}
	return nil
}

func (e *extEnv) read(id string) (store.Extension, *extension.Manifest, error) {
	x, err := e.st.ExtensionByID(e.ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return x, nil, fmt.Errorf("extension %q non installée (cairn extensions list)", id)
	}
	if err != nil {
		return x, nil, err
	}
	m, err := extension.ManifestOf(x, x.Version)
	return x, m, err
}

func (e *extEnv) say(format string, args ...any) { fmt.Fprintf(e.Out, format+"\n", args...) }

// confirm asks to type a word again, like suspend and unsuspend.
func (e *extEnv) confirm(prompt, expected string) error {
	fmt.Fprint(e.Out, prompt)
	line, _ := bufio.NewReader(e.In).ReadString('\n')
	if strings.TrimSpace(line) != expected {
		return errors.New("confirmation incorrecte : rien n'a été fait")
	}
	return nil
}

// --- reading -----------------------------------------------------------------

type extOut struct {
	store.Extension
	Name   string                `json:"name"`
	Author string                `json:"author"`
	State  string                `json:"state"`
	Status store.ExtensionStatus `json:"status"`
}

func (e *extEnv) all() ([]extOut, error) {
	list, err := e.st.Extensions(e.ctx)
	if err != nil {
		return nil, err
	}
	sts, err := e.st.ExtensionStatuses(e.ctx)
	if err != nil {
		return nil, err
	}
	out := make([]extOut, 0, len(list))
	for _, x := range list {
		o := extOut{Extension: x, Status: sts[x.ID], State: extension.StateOf(x, sts[x.ID], time.Now())}
		if m, err := extension.ManifestOf(x, x.Version); err == nil {
			o.Name, o.Author = m.Name, m.Author
		}
		out = append(out, o)
	}
	return out, nil
}

func extList(fs *flag.FlagSet) func(Env) error {
	asJSON := fs.Bool("json", false, "JSON output")
	return withExt(fs, 0, 0, func(e *extEnv) error {
		list, err := e.all()
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(e.Out, list)
		}
		if len(list) == 0 {
			e.say("Aucune extension installée. Pour en installer une : cairn extensions install <archive.tar.gz>")
			return nil
		}
		tw := tabwriter.NewWriter(e.Out, 0, 2, 3, ' ', 0)
		fmt.Fprintln(tw, "EXTENSION\tVERSION\tÉTAT\tAUTEUR\tNOM")
		for _, x := range list {
			state := extension.StateLabel(x.State)
			if x.Pending != "" {
				state += " (" + x.Pending + " attend ton accord)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", x.ID, x.Version, state, x.Author, x.Name)
		}
		return tw.Flush()
	})
}

func extInfo(fs *flag.FlagSet) func(Env) error {
	asJSON := fs.Bool("json", false, "JSON output")
	return withExt(fs, 1, 1, func(e *extEnv) error {
		x, m, err := e.read(e.Args[0])
		if err != nil {
			return err
		}
		sts, err := e.st.ExtensionStatuses(e.ctx)
		if err != nil {
			return err
		}
		st, now := sts[x.ID], time.Now()
		state := extension.StateOf(x, st, now)
		if *asJSON {
			return writeJSON(e.Out, extOut{Extension: x, Name: m.Name, Author: m.Author, State: state, Status: st})
		}
		tw := tabwriter.NewWriter(e.Out, 0, 2, 3, ' ', 0)
		row := func(k, v string) {
			if v != "" {
				fmt.Fprintf(tw, "%s\t%s\n", k, v)
			}
		}
		row("Extension", x.ID)
		row("Nom", m.Name)
		row("Description", m.Description)
		row("Auteur", m.Author)
		row("Licence", m.License)
		row("Version", x.Version)
		row("Version précédente", x.Previous)
		row("En attente", x.Pending)
		row("Canal", x.Channel)
		row("État", extension.StateLabel(state))
		row("Détail", st.Detail)
		if extension.Alive(st, now) {
			row("Isolation", confinementLabel(st.Confinement))
		}
		if extension.Alive(st, now) && st.MemoryBytes > 0 { // measured
			row("Mémoire", humanBytes(st.MemoryBytes)+" sur "+humanBytes(m.MemoryBytes()))
			row("Processeur", fmt.Sprintf("%.0f %% d'un cœur, %d %% au plus en moyenne", st.CPUPercent, m.CPUPercent()))
		}
		if p, ok := extension.Package(x, x.Version); ok {
			row("Installée", p.InstalledAt.Local().Format("2006-01-02 15:04")+" par "+p.InstalledBy+", depuis "+p.Source)
			row("Signature", signerLabel(p.SignedBy))
			row("SHA-256", p.ArchiveSHA256)
		}
		for _, d := range m.Dependencies {
			if d.Optional {
				row("Marche aussi avec", d.ID+" "+d.Version)
			} else {
				row("A besoin de", d.ID+" "+d.Version)
			}
		}
		for _, c := range m.Conflicts {
			row("Incompatible avec", strings.TrimSpace(c.ID+" "+c.Version+" "+c.Reason))
		}
		row("Permissions", strings.Join(m.Permissions, ", "))
		return tw.Flush()
	})
}

func signerLabel(key string) string {
	if key == "" {
		return "aucune : rien ne prouve qui l'a faite"
	}
	return "clé " + extension.KeyFingerprint(key) + ", à comparer avec celle que publie l'auteur"
}

func confinementLabel(level string) string {
	if level == string(sandbox.Confined) {
		return "complète (fichiers, réseau et autres programmes hors d'atteinte)"
	}
	return "partielle : mémoire et processus limités, mais elle peut lire ce que Cairn lit"
}

func (e *extEnv) printPermissions(m *extension.Manifest, had []string) {
	if len(m.Permissions) == 0 {
		e.say("  aucune permission")
	}
	for _, p := range m.Permissions {
		info := extension.DescribePermission(p)
		mark := " "
		if info.Sensitive {
			mark = "!"
		}
		note := ""
		if had != nil && !slices.Contains(had, p) {
			note = "  [NOUVELLE]"
		}
		e.say("  %s %s (%s)%s", mark, info.Label, p, note)
	}
	for _, f := range m.Config {
		if f.Type == "url" {
			e.say("    Échanger avec l'adresse que tu mets dans « %s », même sur ton réseau local", f.Label)
		}
	}
	if slices.ContainsFunc(m.Permissions, func(p string) bool { return extension.DescribePermission(p).Sensitive }) {
		e.say("  ! : données personnelles, ou données qui sortent de Cairn")
	}
}

func extPermissions(fs *flag.FlagSet) func(Env) error {
	return withExt(fs, 1, 1, func(e *extEnv) error {
		x, m, err := e.read(e.Args[0])
		if err != nil {
			return err
		}
		if x.GrantedAt.IsZero() {
			e.say("%s %s demande :", m.Name, x.Version)
		} else {
			e.say("%s %s, permissions approuvées par %s le %s :", m.Name, x.Version, x.GrantedBy, x.GrantedAt.Local().Format("2006-01-02 15:04"))
		}
		e.printPermissions(m, nil)
		if x.Pending != "" {
			if m, err = extension.ManifestOf(x, x.Pending); err != nil {
				return err
			}
			e.say("La version %s, en attente, demande :", x.Pending)
			e.printPermissions(m, x.Granted)
		}
		return nil
	})
}

func extLogs(fs *flag.FlagSet) func(Env) error {
	n := fs.Int("n", 100, "number of lines")
	return withExt(fs, 1, 1, func(e *extEnv) error {
		if _, _, err := e.read(e.Args[0]); err != nil {
			return err
		}
		lines, err := extension.ReadLog(e.admin.Dir, e.Args[0], max(*n, 0))
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			e.say("Journal vide.")
		}
		for _, l := range lines {
			fmt.Fprintln(e.Out, l)
		}
		return nil
	})
}

func extEvents(fs *flag.FlagSet) func(Env) error {
	retry := fs.Bool("retry", false, "send again those set aside")
	drop := fs.Bool("drop", false, "forget those set aside")
	event := fs.String("event", "", "only the one with this id")
	asJSON := fs.Bool("json", false, "JSON output")
	return withExt(fs, 1, 1, func(e *extEnv) error {
		x, _, err := e.read(e.Args[0])
		if err != nil {
			return err
		}
		if *retry && *drop {
			return errors.New("-retry ou -drop, pas les deux")
		}
		if *retry || *drop {
			do, done := e.admin.RetryEvents, "à renvoyer"
			if *drop {
				do, done = e.admin.DropEvents, "oubliés"
			}
			n, err := do(e.ctx, e.actor, x.ID, *event)
			if err != nil {
				return err
			}
			e.say("Événements %s : %d.", done, n)
			return nil
		}
		waiting, err := e.st.CountEvents(e.ctx, x.ID, store.EventWaiting)
		if err != nil {
			return err
		}
		failed, err := e.st.ExtensionEvents(e.ctx, x.ID, store.EventFailed, 1000)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(e.Out, map[string]any{"waiting": waiting, "failed": append([]store.ExtensionEvent{}, failed...)})
		}
		e.say("En attente : %d. Mis de côté : %d.", waiting, len(failed))
		if len(failed) == 0 {
			return nil
		}
		tw := tabwriter.NewWriter(e.Out, 0, 2, 3, ' ', 0)
		fmt.Fprintln(tw, "ID\tTYPE\tDATE\tRAISON")
		for _, f := range failed {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.ID, f.Type, f.EndedAt.Local().Format("2006-01-02 15:04"), f.Error)
		}
		return tw.Flush()
	})
}

// --- installing ----------------------------------------------------------------

type installFlags struct {
	sha256   string
	sig      string
	unsigned bool
}

func (f *installFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&f.sha256, "sha256", "", "expected SHA-256 of the archive")
	fs.StringVar(&f.sig, "sig", "", "signature file (default: the archive's name with .sig, when it exists)")
	fs.BoolVar(&f.unsigned, "allow-unsigned", false, "accept an extension without signature")
}

// install brings in a source; id, when set, is the extension expected.
func (f *installFlags) install(e *extEnv, source, id string) (*extension.Installed, error) {
	_, serr := os.Stat(source)
	if repo, tag, ok := extension.ParseGitHub(source); ok && serr != nil {
		if f.sha256 != "" || f.sig != "" {
			return nil, errors.New("-sha256 and -sig are for an archive on this machine")
		}
		e.say("Téléchargement depuis github.com/%s...", repo)
		gh, err := e.github()
		if err != nil {
			return nil, err
		}
		return e.admin.InstallGitHub(e.ctx, gh, e.actor, repo, tag, id, f.unsigned)
	}
	file, err := os.Open(source)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	o := extension.Offer{Archive: file, SHA256: f.sha256, Source: "fichier " + filepath.Base(source), ID: id, AllowUnsigned: f.unsigned}
	sig := firstNonEmpty(f.sig, source+".sig")
	o.Signature, err = os.ReadFile(sig)
	if err != nil && (f.sig != "" || !errors.Is(err, os.ErrNotExist)) {
		return nil, err
	}
	return e.admin.Install(e.ctx, e.actor, o)
}

func (e *extEnv) report(in *extension.Installed, err error) error {
	if errors.Is(err, extension.ErrUnsigned) {
		return fmt.Errorf("%w. Si tu fais confiance à cette archive, ajoute -allow-unsigned", err)
	}
	if err != nil {
		return err
	}
	m, x := in.Manifest, in.Extension
	p, _ := extension.Package(x, m.Version)
	e.say("%s %s installée. Signature : %s.", m.Name, m.Version, signerLabel(p.SignedBy))
	switch {
	case len(in.NewPermissions) > 0:
		e.say("Elle demande plus de permissions qu'avant. La version %s reste en service jusqu'à ton accord :", x.Version)
		e.printPermissions(m, x.Granted)
		e.say("Pour accepter : cairn extensions enable %s", m.ID)
	case x.GrantedAt.IsZero():
		e.say("Elle ne tourne pas encore. Elle demande :")
		e.printPermissions(m, nil)
		e.say("Pour accepter et la lancer : cairn extensions enable %s", m.ID)
	case x.Enabled:
		e.say("Cairn passe à cette version, et revient seul à la %s si elle ne marche pas.", x.Previous)
	}
	return nil
}

func extInstall(fs *flag.FlagSet) func(Env) error {
	var f installFlags
	f.bind(fs)
	return withExt(fs, 1, 1, func(e *extEnv) error {
		return e.report(f.install(e, e.Args[0], ""))
	})
}

func extUpdate(fs *flag.FlagSet) func(Env) error {
	var f installFlags
	f.bind(fs)
	return withExt(fs, 1, 2, func(e *extEnv) error {
		x, _, err := e.read(e.Args[0])
		if err != nil {
			return err
		}
		if len(e.Args) == 2 {
			return e.report(f.install(e, e.Args[1], x.ID))
		}
		gh, err := e.github()
		if err != nil {
			return err
		}
		rel, err := gh.Newer(e.ctx, x)
		if err != nil {
			return err
		}
		if rel == nil {
			e.say("%s est à jour (%s).", x.ID, firstNonEmpty(x.Pending, x.Version))
			return nil
		}
		return e.report(f.install(e, "github:"+rel.Repo+"@"+rel.Tag, x.ID))
	})
}

func extChannel(fs *flag.FlagSet) func(Env) error {
	return withExt(fs, 1, 2, func(e *extEnv) error {
		x, _, err := e.read(e.Args[0])
		if err != nil {
			return err
		}
		if len(e.Args) == 1 {
			e.say("%s", firstNonEmpty(x.Channel, "stable"))
			return nil
		}
		channel := e.Args[1]
		if channel == "stable" {
			channel = extension.ChannelStable
		}
		if err := e.admin.SetChannel(e.ctx, e.actor, x.ID, channel); err != nil {
			return err
		}
		e.say("Canal %s enregistré. Rien n'est installé : cairn extensions updates", e.Args[1])
		return nil
	})
}

func extUpdates(fs *flag.FlagSet) func(Env) error {
	return withExt(fs, 0, 0, func(e *extEnv) error {
		list, err := e.all()
		if err != nil {
			return err
		}
		if len(list) == 0 {
			e.say("Aucune extension installée.")
		}
		gh, err := e.github()
		if err != nil {
			return err
		}
		for _, x := range list {
			rel, err := gh.Newer(e.ctx, x.Extension)
			switch {
			case err != nil:
				e.say("%s : %v", x.ID, err)
			case rel == nil:
				e.say("%s : à jour (%s)", x.ID, firstNonEmpty(x.Pending, x.Version))
			default:
				e.say("%s : %s disponible, installée %s. cairn extensions update %s", x.ID, rel.Version, x.Version, x.ID)
			}
		}
		return nil
	})
}

// --- deciding --------------------------------------------------------------------

func extEnable(fs *flag.FlagSet) func(Env) error {
	return withExt(fs, 1, 1, func(e *extEnv) error {
		x, m, err := e.read(e.Args[0])
		if err != nil {
			return err
		}
		version, had := x.Version, []string(nil)
		if x.Pending != "" {
			version, had = x.Pending, x.Granted
			if m, err = extension.ManifestOf(x, version); err != nil {
				return err
			}
		}
		p, _ := extension.Package(x, version)
		e.say("%s %s, par %s. Signature : %s.\nElle pourra :", m.Name, version, m.Author, signerLabel(p.SignedBy))
		e.printPermissions(m, had)
		if err := e.confirm("Pour accepter, retape son identifiant ("+x.ID+") : ", x.ID); err != nil {
			return err
		}
		if err := e.admin.Enable(e.ctx, e.actor, x.ID, version, m.Permissions); err != nil {
			return err
		}
		return e.follow(x.ID)
	})
}

// follow tells how the start went, when `cairn web` is there to do it.
func (e *extEnv) follow(id string) error {
	began := time.Now()
	for {
		x, err := e.st.ExtensionByID(e.ctx, id)
		if err != nil {
			return err
		}
		sts, err := e.st.ExtensionStatuses(e.ctx)
		if err != nil {
			return err
		}
		st := sts[id]
		fresh := st.SeenAt.After(began.Add(-time.Second))
		switch state := extension.StateOf(x, st, time.Now()); {
		case fresh && state == extension.StateRunning && st.Version == x.Version:
			e.say("Elle tourne.")
			return nil
		case fresh && (state == extension.StateFailed || state == extension.StateIncompatible):
			return fmt.Errorf("elle ne démarre pas : %s", st.Detail)
		}
		if time.Since(began) > followFor {
			e.say("C'est noté. Elle démarrera dès que cairn web tournera ; son état : cairn extensions info %s", id)
			return nil
		}
		select {
		case <-e.ctx.Done():
			return e.ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

var followFor = 8 * time.Second

func simple(do func(e *extEnv, id string) error, done string) func(*flag.FlagSet) func(Env) error {
	return func(fs *flag.FlagSet) func(Env) error {
		return withExt(fs, 1, 1, func(e *extEnv) error {
			if err := do(e, e.Args[0]); err != nil {
				return err
			}
			e.say("%s", done)
			return nil
		})
	}
}

var (
	extDisable = simple(func(e *extEnv, id string) error { return e.admin.Disable(e.ctx, e.actor, id) }, "Désactivée. Ses réglages et ses données restent.")
	extRestart = simple(func(e *extEnv, id string) error { return e.admin.Restart(e.ctx, e.actor, id) }, "Redémarrage demandé.")
	extRevoke  = simple(func(e *extEnv, id string) error { return e.admin.Revoke(e.ctx, e.actor, id) },
		"Accès révoqué : cairn web l'arrête dans les deux secondes. Pour le rendre : cairn extensions enable.")
)

func extRollback(fs *flag.FlagSet) func(Env) error {
	restore := fs.Bool("restore-data", false, "also bring back its data as it was before the update")
	return withExt(fs, 1, 1, func(e *extEnv) error {
		if err := e.admin.Rollback(e.ctx, e.actor, e.Args[0], *restore); err != nil {
			return err
		}
		x, _, err := e.read(e.Args[0])
		if err != nil {
			return err
		}
		e.say("Retour à la version %s.", x.Version)
		return nil
	})
}

func extUninstall(fs *flag.FlagSet) func(Env) error {
	return withExt(fs, 1, 1, func(e *extEnv) error {
		x, m, err := e.read(e.Args[0])
		if err != nil {
			return err
		}
		e.say("%s %s : ses programmes, ses réglages, ses données et son journal seront effacés.", m.Name, x.Version)
		if err := e.confirm("Pour confirmer, retape son identifiant ("+x.ID+") : ", x.ID); err != nil {
			return err
		}
		if err := e.admin.Uninstall(e.ctx, e.actor, x.ID); err != nil {
			return err
		}
		e.say("Désinstallée. Le journal d'audit garde ce qui a été fait.")
		return nil
	})
}

func extConfig(fs *flag.FlagSet) func(Env) error {
	secretKey := fs.String("secret", "", "read this setting from the standard input, to keep it out of the shell history")
	forget := fs.String("forget", "", "erase this secret")
	return withExt(fs, 1, 1000, func(e *extEnv) error {
		x, m, err := e.read(e.Args[0])
		if err != nil {
			return err
		}
		if *forget != "" {
			if len(e.Args) > 1 || *secretKey != "" {
				return errors.New("-forget s'utilise seul")
			}
			if err := e.admin.ForgetSecret(e.ctx, e.actor, x.ID, *forget); err != nil {
				return err
			}
			e.say("Secret effacé. Annule-le aussi chez le fournisseur, si besoin.")
			return nil
		}
		if x.Pending != "" {
			if m, err = extension.ManifestOf(x, x.Pending); err != nil {
				return err
			}
		}
		values := map[string]string{}
		for _, a := range e.Args[1:] {
			k, v, ok := strings.Cut(a, "=")
			if !ok {
				return fmt.Errorf("%q: expected key=value", a)
			}
			if slices.ContainsFunc(m.Config, func(f extension.ConfigField) bool { return f.Key == k && f.Type == "secret" }) {
				return fmt.Errorf("%s est un secret : cairn extensions config %s -secret %s, puis tape-le sur l'entrée standard", k, x.ID, k)
			}
			values[k] = v
		}
		if *secretKey != "" {
			raw, err := io.ReadAll(io.LimitReader(e.In, 8192))
			if err != nil {
				return err
			}
			values[*secretKey] = strings.TrimSpace(string(raw))
		}
		if len(values) > 0 {
			if err := e.admin.Configure(e.ctx, e.actor, x.ID, values); err != nil {
				return err
			}
			e.say("Réglages enregistrés. L'extension redémarre avec, si elle est active.")
			return nil
		}
		if len(m.Config) == 0 && len(x.Config) == 0 {
			e.say("Cette extension n'a pas de réglage.")
			return nil
		}
		tw := tabwriter.NewWriter(e.Out, 0, 2, 3, ' ', 0)
		for _, f := range m.Config {
			v := firstNonEmpty(x.Config[f.Key], f.Default, "(vide)")
			if f.Type == "secret" && x.Config[f.Key] != "" {
				v = "(enregistré)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.Key, v, f.Type, f.Label)
		}
		for _, k := range extension.Secrets(x) {
			if k.Unused {
				fmt.Fprintf(tw, "%s\t(enregistré, ne sert plus)\tsecret\t%s\n", k.Key, k.Label)
			}
		}
		return tw.Flush()
	})
}

// --- for authors -------------------------------------------------------------------

func extValidate(fs *flag.FlagSet) func(Env) error {
	return func(env Env) error {
		if err := wantArgs(env, 1, 1); err != nil {
			return err
		}
		if strings.HasSuffix(env.Args[0], ".json") { // a catalogue
			raw, err := os.ReadFile(env.Args[0])
			if err != nil {
				return err
			}
			c, err := extension.ParseCatalogue(raw)
			if err != nil {
				return err
			}
			e := extEnv{Env: env}
			e.say("Catalogue valide : %s, %d extension(s).", c.Name, len(c.Extensions))
			return nil
		}
		m, err := extension.Validate(env.Args[0], Version)
		if err != nil {
			return err
		}
		e := extEnv{Env: env}
		e.say("Valide : %s %s (%s). Elle demandera :", m.Name, m.Version, m.ID)
		e.printPermissions(m, nil)
		return nil
	}
}

func extKeygen(fs *flag.FlagSet) func(Env) error {
	return func(env Env) error {
		if err := wantArgs(env, 1, 1); err != nil {
			return err
		}
		pub, err := extension.NewKey(env.Args[0])
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "Clé privée écrite dans %s : garde-la secrète et sauvegarde-la, sans elle tu ne pourras plus publier de mise à jour.\n"+
			"Empreinte à publier : %s\nClé publique : %s\n", env.Args[0], extension.KeyFingerprint(pub), pub)
		return nil
	}
}

// extSign signs archives as they are, so that the machine that holds the key
// does not have to be the one that builds and runs the tests.
func extSign(fs *flag.FlagSet) func(Env) error {
	key := fs.String("key", "", "signing key made by keygen")
	return func(env Env) error {
		if err := wantArgs(env, 1, math.MaxInt); err != nil {
			return err
		}
		if *key == "" {
			return errors.New("-key is missing: the file made by keygen")
		}
		k, err := extension.ReadKey(*key)
		if err != nil {
			return err
		}
		var archives []string
		for _, a := range env.Args {
			// Windows shells hand *.tar.gz over as it is.
			found, err := filepath.Glob(a)
			if err != nil || len(found) == 0 {
				found = []string{a}
			}
			archives = append(archives, found...)
		}
		// All or nothing: every archive is checked before the first signature.
		sigs := make([][]byte, len(archives))
		names := make([]string, len(archives))
		for i, a := range archives {
			if sigs[i], names[i], err = signArchive(a, k); err != nil {
				return fmt.Errorf("%s : %w", a, err)
			}
		}
		for i, a := range archives {
			if err := os.WriteFile(a+".sig", sigs[i], 0o644); err != nil {
				return err
			}
			fmt.Fprintf(env.Out, "%s\nSignature : %s.sig\n", names[i], a)
		}
		// From the signature itself, not from the key file.
		var s extension.Signature
		if err := json.Unmarshal(sigs[0], &s); err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "Empreinte de la clé : %s\nClé publique : %s\n", extension.KeyFingerprint(s.Key), s.Key)
		return nil
	}
}

func signArchive(path string, key ed25519.PrivateKey) (sig []byte, name string, err error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if !st.Mode().IsRegular() {
		return nil, "", errors.New("ce n'est pas une archive : pour un dossier, utilise pack -key")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	// Signed even when it cannot run here: the key may be on another system.
	m, err := extension.Validate(path, "")
	if err != nil && (m == nil || !errors.Is(err, extension.ErrIncompatible)) {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	if sig, err = extension.Sign(key, hash); err != nil {
		return nil, "", err
	}
	return append(sig, '\n'), fmt.Sprintf("%s %s  %s", m.ID, m.Version, hash), nil
}

func extPack(fs *flag.FlagSet) func(Env) error {
	key := fs.String("key", "", "signing key made by keygen")
	out := fs.String("o", "", "archive to write (default: <last part of the id>-<version>.tar.gz)")
	return func(env Env) error {
		if err := wantArgs(env, 1, 1); err != nil {
			return err
		}
		m, raw, sum, err := extension.Pack(env.Args[0])
		if err != nil {
			return err
		}
		name := *out
		if name == "" {
			name = m.ID[strings.LastIndex(m.ID, ".")+1:] + "-" + m.Version + ".tar.gz"
		}
		var sig []byte
		if *key != "" {
			k, err := extension.ReadKey(*key)
			if err != nil {
				return err
			}
			if sig, err = extension.Sign(k, sum); err != nil {
				return err
			}
		}
		if err := os.WriteFile(name, raw, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "%s  %s\n", sum, name)
		if sig == nil {
			// A signature of an earlier archive would no longer match.
			if err := os.Remove(name + ".sig"); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			fmt.Fprintln(env.Err, "Archive non signée : -key pour la signer.")
			return nil
		}
		if err := os.WriteFile(name+".sig", append(sig, '\n'), 0o644); err != nil {
			return err
		}
		fmt.Fprintln(env.Out, "Signature :", name+".sig")
		return nil
	}
}
