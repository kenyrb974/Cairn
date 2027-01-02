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
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/update"
)

const releasesRepo = "kenyrb974/Cairn"

func init() {
	register(command{
		name:    "update",
		summary: "update a Cairn installed with systemd, and go back (see docs/MISE-A-JOUR.md)",
		sub: map[string]command{
			"check":    {name: "check", summary: "ask GitHub which version is the latest (changes nothing)", setup: updateCheck},
			"apply":    {name: "apply", summary: "back up, replace the program, check it works, or put the old one back (root; asks first)", setup: updateApply},
			"rollback": {name: "rollback", summary: "put back the version from before the last update (root; asks first)", setup: updateRollback},
		},
	})
}

func updateCheck(fs *flag.FlagSet) func(Env) error {
	repo := fs.String("repo", releasesRepo, "GitHub repository that publishes the versions")
	return func(env Env) error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		return checkUpdate(ctx, env.Out, &extension.GitHub{}, *repo, Version)
	}
}

func checkUpdate(ctx context.Context, out io.Writer, g *extension.GitHub, repo, running string) error {
	rel, err := newestFor(ctx, g, repo, running)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Version de ce programme :", running)
	fmt.Fprintln(out, "Dernière version publiée :", rel.Tag)
	order, ok := compareVersions(rel.Tag, running)
	if !ok {
		fmt.Fprintln(out, "Ce programme n'est pas une version publiée : elle peut être plus ancienne que lui.")
		fmt.Fprintln(out, "Pour l'installer quand même : sudo cairn update apply -version", rel.Tag)
		return nil
	}
	if order <= 0 {
		fmt.Fprintln(out, "Rien à faire.")
		return nil
	}
	fmt.Fprintln(out, "Ce qui change :", rel.Page)
	if isBeta(rel.Tag) {
		fmt.Fprintln(out, "C'est une bêta. Pour l'installer : sudo cairn update apply -version", rel.Tag)
		return nil
	}
	fmt.Fprintln(out, "Pour l'installer : sudo cairn update apply")
	return nil
}

// newestFor is the latest stable version, or the highest one, betas included,
// when a beta runs: it would otherwise hear of nothing until the stable one.
func newestFor(ctx context.Context, g *extension.GitHub, repo, running string) (*extension.Release, error) {
	v, err := extension.ParseSemver(strings.TrimPrefix(running, "v"))
	if err != nil || v.Pre == "" || between.MatchString(running) {
		return g.Release(ctx, repo, "")
	}
	rel, err := g.Newest(ctx, repo, v)
	if rel == nil && err == nil {
		err = fmt.Errorf("%s n'a publié aucune version", repo)
	}
	return rel, err
}

// between is what "git describe" says of a build made after a version: it
// would read as one made before.
var between = regexp.MustCompile(`-\d+-g[0-9a-f]{7,}(-dirty)?$`)

// compareVersions is false when one is not a published version.
func compareVersions(a, b string) (int, bool) {
	if between.MatchString(a) || between.MatchString(b) {
		return 0, false
	}
	x, errX := extension.ParseSemver(strings.TrimPrefix(a, "v"))
	y, errY := extension.ParseSemver(strings.TrimPrefix(b, "v"))
	return x.Compare(y), errX == nil && errY == nil
}

const updateDir = "/var/lib/cairn-update"

type updateFlags struct {
	console, portal, dir, restoreEnv string
	wait                             time.Duration
}

func (f *updateFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&f.console, "service", "cairn", "systemd service of the console")
	fs.StringVar(&f.portal, "portal-service", "cairn-portal", "systemd service of the customer portal, if any")
	fs.StringVar(&f.dir, "dir", updateDir, "where the previous version is kept, for root only")
	fs.StringVar(&f.restoreEnv, "restore-env", "", "file with the CAIRN_MONGO_URI of an account that may restore (docs/MONGODB.md)")
	fs.DurationVar(&f.wait, "wait", 5*time.Minute, "how long the console may take to answer")
}

func (f *updateFlags) open(env Env) (*update.Updater, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("cette commande ne marche que sous Linux avec systemd : voir docs/MISE-A-JOUR.md")
	}
	if os.Geteuid() != 0 {
		return nil, errors.New("lance cette commande avec sudo : le service, lui, n'a pas le droit de changer son programme")
	}
	if f.restoreEnv != "" && !filepath.IsAbs(f.restoreEnv) {
		return nil, errors.New("-restore-env demande un chemin complet")
	}
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		return nil, err
	}
	if err := update.RootOnly(f.dir); err != nil {
		return nil, err
	}
	u := &update.Updater{Machine: update.Systemd{}, Console: f.console, Portal: f.portal, Dir: f.dir, Wait: f.wait, Pause: 2 * time.Second, Now: time.Now,
		Say: func(format string, a ...any) { fmt.Fprintf(env.Err, "- "+format+"\n", a...) }}
	tool, err := u.Tool()
	if err != nil {
		return nil, err
	}
	u.Again = "sudo " + tool + " update rollback"
	for name, v := range map[string][2]string{"service": {f.console, "cairn"}, "portal-service": {f.portal, "cairn-portal"}, "dir": {f.dir, updateDir}} {
		if v[0] != v[1] {
			u.Again += " -" + name + " " + v[0]
		}
	}
	return u, nil
}

// back: with a terminal the restore asks there; otherwise it reads what
// follows on the standard input.
func (f *updateFlags) back(env Env, a *asker) update.Back {
	b := update.Back{EnvFile: f.restoreEnv, In: a.in, Out: env.Out, Err: env.Err}
	if in, ok := env.In.(*os.File); ok {
		if info, err := in.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			b.In, b.Terminal = in, true
		}
	}
	return b
}

// confirm asks to type a word. From then on a closed terminal does not stop
// the work halfway.
func confirm(a *asker, prompt, word string) error {
	typed, err := a.line(prompt, false)
	if err != nil {
		return err
	}
	if strings.TrimSpace(typed) != word {
		return errors.New("confirmation différente, rien n'a été modifié")
	}
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT)
	return nil
}

func updateApply(fs *flag.FlagSet) func(Env) error {
	var f updateFlags
	f.bind(fs)
	repo := fs.String("repo", releasesRepo, "GitHub repository that publishes the versions")
	version := fs.String("version", "", "version to install, e.g. v0.2.0 (default: the latest stable one)")
	archive := fs.String("archive", "", "install this .tar.gz of a release instead of asking GitHub")
	sum := fs.String("sha256", "", "with -archive: its expected SHA-256, from SHA256SUMS")
	actor := fs.String("actor", "", "who updates, for the audit log (default: SUDO_USER, then the system user)")
	return func(env Env) error {
		if (*archive == "") != (*sum == "") {
			return errors.New("-archive et -sha256 vont ensemble : l'empreinte est dans SHA256SUMS, à côté de l'archive")
		}
		if *archive != "" && *version != "" {
			return errors.New("choisis -archive ou -version")
		}
		who, err := actorOf(env, firstNonEmpty(*actor, env.Getenv("SUDO_USER")))
		if err != nil {
			return err
		}
		u, err := f.open(env)
		if err != nil {
			return err
		}
		ctx := context.Background()
		unit, err := u.ConsoleUnit(ctx)
		if err != nil {
			return err
		}
		from, err := u.Version(ctx, unit, unit.Program)
		if err != nil {
			return err
		}
		program, tag, page, err := fetchUpdate(ctx, f.dir, *repo, *version, *archive, *sum, from)
		if err != nil {
			return err
		}
		defer os.Remove(program)
		staged, to, err := u.Stage(ctx, unit, program)
		if err != nil {
			return err
		}
		defer os.Remove(staged)
		deploy, err := u.KeepDeploy(to)
		if err != nil {
			return err
		}
		if tag != "" && to != tag {
			return fmt.Errorf("l'archive de %s contient la version %s : rien n'a été modifié", tag, to)
		}
		if err := newerOnly(to, from); err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "Version en service : %s\nNouvelle version : %s\n", from, to)
		if page != "" {
			fmt.Fprintln(env.Out, "Ce qui change :", page)
		}
		fmt.Fprintf(env.Out, "Fichiers de déploiement de cette version, à comparer aux tiens : %s\n", deploy)
		if js := u.DeployFile(to, consoleRights); js != "" && !u.SameDeploy(consoleRights, from, to) {
			fmt.Fprintf(env.Out, "Si le compte MongoDB de la console est étroit (docs/MONGODB.md), relance ce script MAINTENANT, avant de confirmer : %s\n", js)
		}
		fmt.Fprintln(env.Out)
		fmt.Fprintln(env.Out, "Cairn et l'espace client s'arrêtent le temps d'une sauvegarde et du démarrage. Si la nouvelle version ne répond pas, l'ancienne revient.")
		a := newAsker(env, false)
		if err := confirm(a, fmt.Sprintf("Pour mettre à jour, tape la nouvelle version (%s) : ", to), to); err != nil {
			return err
		}
		b := f.back(env, a)
		r, err := u.Apply(ctx, unit, staged, from, to, who, b)
		if err != nil {
			return updateHelp(err, u.Retry(b, true))
		}
		fmt.Fprintf(env.Out, "Cairn %s est en service.\nSauvegarde d'avant : %s\nPour revenir à %s : %s\n", to, r.Backup, from, u.Again)
		if js := u.DeployFile(to, portalRights); r.Portal && js != "" && !u.SameDeploy(portalRights, from, to) {
			fmt.Fprintf(env.Out, "Reste à faire : les droits MongoDB de l'espace client. Relance ce script : %s\n", js)
		}
		return nil
	}
}

// The scripts that give the MongoDB accounts their rights. Those of the
// console go first and those of the portal last: a portal refuses to start
// with rights it does not know.
const (
	consoleRights = "mongo-console.js"
	portalRights  = "mongo-portal.js"
)

func newerOnly(to, from string) error {
	order, ok := compareVersions(to, from)
	switch {
	case ok && order == 0 || to == from && to != "dev":
		return fmt.Errorf("%s est déjà en service", to)
	case ok && order < 0:
		return fmt.Errorf("%s est plus ancienne que %s : pour revenir en arrière, « cairn update rollback »", to, from)
	}
	return nil
}

func updateHelp(err error, again string) error {
	if errors.Is(err, update.ErrNeedsData) {
		return fmt.Errorf("%w\nCairn est arrêté. Lance : %s", err, again)
	}
	return err
}

// releaseToInstall never takes a beta by itself: it has to be named.
func releaseToInstall(ctx context.Context, g *extension.GitHub, repo, version, from string) (*extension.Release, error) {
	if version != "" {
		return g.Release(ctx, repo, version)
	}
	rel, err := newestFor(ctx, g, repo, from)
	if err != nil {
		return nil, err
	}
	if order, ok := compareVersions(rel.Tag, from); ok && order > 0 && isBeta(rel.Tag) {
		return nil, fmt.Errorf("aucune version stable n'est plus récente que %s. Pour installer la bêta %s : -version %s", from, rel.Tag, rel.Tag)
	}
	return rel, nil
}

func isBeta(tag string) bool {
	v, err := extension.ParseSemver(strings.TrimPrefix(tag, "v"))
	return err == nil && v.Pre != ""
}

// fetchUpdate brings the program of a version, checked, in dir.
func fetchUpdate(ctx context.Context, dir, repo, version, archive, sum, from string) (program, tag, page string, err error) {
	var body io.Reader
	if archive != "" {
		f, err := os.Open(archive)
		if err != nil {
			return "", "", "", err
		}
		defer f.Close()
		body = f
	} else {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		g := &extension.GitHub{}
		rel, err := releaseToInstall(ctx, g, repo, version, from)
		if err != nil {
			return "", "", "", err
		}
		if _, ok := compareVersions(rel.Tag, from); !ok && version == "" {
			return "", "", "", fmt.Errorf("%s n'est pas une version publiée : la dernière, %s, peut être plus ancienne. Pour l'installer quand même : -version %s", from, rel.Tag, rel.Tag)
		}
		if err := newerOnly(rel.Tag, from); err != nil {
			return "", "", "", err
		}
		offer, c, err := g.Offer(ctx, rel)
		if err != nil {
			return "", "", "", err
		}
		defer c.Close()
		if offer.SHA256 == "" {
			return "", "", "", errors.New("cette version est publiée sans empreinte : rien n'a été modifié")
		}
		body, sum, tag, page = offer.Archive, offer.SHA256, rel.Tag, rel.Page
	}
	program, err = update.Unpack(body, sum, dir)
	return program, tag, page, err
}

func updateRollback(fs *flag.FlagSet) func(Env) error {
	var f updateFlags
	f.bind(fs)
	data := fs.Bool("data", false, "also restore the backup made before the update: what was done since is lost")
	return func(env Env) error {
		u, err := f.open(env)
		if err != nil {
			return err
		}
		r, err := u.Last()
		if err != nil {
			return err
		}
		if r == nil || r.Undone {
			return errors.New("aucune mise à jour à annuler")
		}
		ctx := context.Background()
		unit, err := u.ConsoleUnit(ctx)
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "Mise à jour du %s : %s vers %s\nSauvegarde d'avant : %s\n", r.At.Local().Format("02/01/2006 15:04"), r.From, r.To, r.Backup)
		if *data {
			fmt.Fprintln(env.Out, "Avec -data, ce qui a été fait dans Cairn depuis la mise à jour est perdu, sauf dans la copie que la restauration fait d'abord.")
		} else {
			fmt.Fprintln(env.Out, "Les données restent, si l'ancienne version sait encore les lire. Sinon la sauvegarde d'avant est restaurée, avec son mot de passe.")
		}
		if r.Portal && !u.SameDeploy(portalRights, r.From, r.To) {
			fmt.Fprintf(env.Out, "Si %s a été relancé depuis cette mise à jour, relance MAINTENANT celui de %s, avant de confirmer : sinon son espace client peut refuser de démarrer.\n", portalRights, r.From)
			where := u.DeployFile(r.From, portalRights)
			if where == "" {
				where = "dossier deploy de l'archive de " + r.From
			}
			fmt.Fprintln(env.Out, "Il est ici :", where)
		}
		a := newAsker(env, false)
		if err := confirm(a, fmt.Sprintf("Pour revenir en arrière, tape l'ancienne version (%s) : ", r.From), r.From); err != nil {
			return err
		}
		b := f.back(env, a)
		b.Data = *data
		if _, err := u.Rollback(ctx, unit, *r, b); err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "Cairn %s est de nouveau en service.\n", r.From)
		return nil
	}
}
