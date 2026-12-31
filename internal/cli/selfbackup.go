package cli

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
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

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/selfbackup"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/mongostore"
	"github.com/kenyrb974/cairn/internal/tasks"
	"github.com/kenyrb974/cairn/internal/web"
	"github.com/kenyrb974/cairn/internal/webkit"
)

func init() {
	register(command{
		name:    "selfbackup",
		summary: "back up and restore Cairn itself, keys included, in one encrypted file (see cairn selfbackup help)",
		sub: map[string]command{
			"create":  {name: "create", summary: "make a backup now", setup: selfBackupCreate},
			"list":    {name: "list", summary: "list the backups kept on this machine", setup: selfBackupList},
			"verify":  {name: "verify", args: "<file>", summary: "read a whole backup with its password, change nothing", setup: selfBackupVerify},
			"restore": {name: "restore", args: "<file>", summary: "replace this Cairn by a backup (Cairn stopped; shows the plan, then asks)", setup: selfBackupRestore},
			"test":    {name: "test", args: "[file]", summary: "restore a backup next to the real data, check it, then erase it; without a file, makes a new backup first", setup: selfBackupTest},
			"extract": {name: "extract", args: "<file>", summary: "write the files and keys of a backup in a new folder", setup: selfBackupExtract},
		},
	})
}

type selfBackupFlags struct {
	config, finance, tasks string
	timeout                time.Duration
}

func (f *selfBackupFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&f.config, "config", defaultConfig, "configuration file (not needed when CAIRN_MONGO_URI is set)")
	fs.StringVar(&f.finance, "finance", "finance.json", "finance settings file, saved when it exists")
	fs.StringVar(&f.tasks, "tasks", defaultTasks, "tasks file, saved when it exists")
	fs.DurationVar(&f.timeout, "timeout", 30*time.Minute, "global timeout")
}

func (f *selfBackupFlags) context() (context.Context, context.CancelFunc) {
	return (&collectFlags{timeout: f.timeout}).context()
}

// caName is where a backup keeps the certificate of a source: under its name,
// without what an archive refuses, and never twice the same.
func caName(source string, taken map[string]bool) string {
	clean := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:`, r) || r < ' ' {
			return '-'
		}
		return r
	}, source)
	name := clean
	for n := 2; taken[strings.ToLower(name)]; n++ {
		name = fmt.Sprintf("%s-%d", clean, n)
	}
	taken[strings.ToLower(name)] = true
	return "ca/" + name + ".pem"
}

// selfBackupContent lists what a backup holds. The keys are read each
// time: the first token sealed creates one.
func selfBackupContent(env Env, st store.Store, cfg *config.Config, f selfBackupFlags) (func() (selfbackup.Content, error), bool) {
	db, ok := st.(selfbackup.Source)
	if !ok {
		return nil, false
	}
	return func() (selfbackup.Content, error) {
		c := selfbackup.Content{DB: db, ExtensionsDir: cfg.Extensions.Dir, Env: cfg.SecretNames(), Version: Version, Database: cfg.Store.Database,
			Files: []selfbackup.File{{Name: selfbackup.FileConfig, Path: f.config}, {Name: selfbackup.FileFinance, Path: f.finance}, {Name: selfbackup.FileTasks, Path: f.tasks}}}
		if cfg.Mapping != "" {
			c.Files = append(c.Files, selfbackup.File{Name: selfbackup.FileMapping, Path: cfg.Mapping})
		}
		taken := map[string]bool{}
		for _, s := range cfg.Sources {
			if s.CAFile != "" {
				c.Files = append(c.Files, selfbackup.File{Name: caName(s.Name, taken), Path: s.CAFile})
			}
		}
		for _, k := range []struct {
			name string
			box  *secret.Box
		}{{selfbackup.FileKey, &secret.Box{Env: env.Getenv(secret.KeyEnv), Path: cfg.KeyFile}}, {selfbackup.FilePortalKey, portalBox(env, f.config)}} {
			key, err := k.box.Key()
			if errors.Is(err, secret.ErrNoKey) {
				continue // nothing was sealed yet
			}
			if err != nil {
				return c, err
			}
			c.Files = append(c.Files, selfbackup.File{Name: k.name, Data: key})
		}
		return c, nil
	}, true
}

// selfBackupService is what the console and the task use; nil when the
// store cannot be saved.
func (s *session) selfBackupService(env Env, st store.Store, f selfBackupFlags) *selfbackup.Service {
	content, ok := selfBackupContent(env, st, s.cfg, f)
	if !ok || s.settings == nil {
		return nil
	}
	dir := s.cfg.SelfBackupDir
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs // shown in the console
	}
	svc := &selfbackup.Service{Folder: &selfbackup.Folder{Dir: dir}, Content: content,
		Setting: func() *selfbackup.Setting { return s.settings.State().SelfBackup }}
	if ms, ok := st.(*mongostore.Store); ok {
		host, _ := os.Hostname()
		svc.Trial = func(ctx context.Context) (selfbackup.Trial, error) {
			t, err := ms.NewTrial(ctx, webkit.Token()[:16], host)
			if err != nil {
				return nil, err
			}
			return &restoreTrial{Trial: t, live: ms, box: s.settings.Box}, nil
		}
		svc.Tested = func(ctx context.Context, r selfbackup.Tested) error {
			x := store.RestoreTest{At: r.At, Backup: r.Backup, OK: r.Err == nil, Documents: int(r.Documents), Took: r.Took}
			if r.Err != nil {
				x.Detail = r.Err.Error()
			}
			return ms.SaveRestoreTest(ctx, x)
		}
	}
	return svc
}

// restoreTrial also checks that the key of the backup opens its secrets.
type restoreTrial struct {
	*mongostore.Trial
	live *mongostore.Store
	box  *secret.Box
}

func (t *restoreTrial) Check(ctx context.Context, files map[string][]byte) error {
	if err := t.Trial.Check(ctx); err != nil {
		return err
	}
	list, err := t.Store.Settings(ctx)
	if err != nil {
		return fmt.Errorf("réglages : %w", err)
	}
	lost := settings.Unreadable(list, &secret.Box{Raw: append([]byte{}, files[selfbackup.FileKey]...)})
	if lost == 0 {
		return nil
	}
	// Some may not open in the real Cairn either: not the fault of the backup.
	now, err := t.live.Settings(ctx)
	if err != nil {
		return err
	}
	if lost > settings.Unreadable(now, t.box) {
		return fmt.Errorf("%d jeton(s) enregistré(s) ne s'ouvrent pas avec la clé de la sauvegarde", lost)
	}
	return nil
}

// keepBeat tells, while Cairn runs, that its database is in use: a restore
// refuses to work under a running Cairn.
// It also signs who, so that two Cairn on one database are both seen.
func keepBeat(st store.Store, who *duty, logf func(string, ...any)) (stop func()) {
	b, ok := st.(interface {
		Beat(ctx context.Context, on bool) error
		SignInstance(ctx context.Context, x store.Instance) error
		LeaveInstance(ctx context.Context, id string) error
	})
	if !ok {
		return func() {}
	}
	me := store.Instance{ID: who.who, Host: who.host, Version: Version, Started: time.Now()}
	beat := func(on bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := b.Beat(ctx, on)
		if on {
			err = errors.Join(err, b.SignInstance(ctx, me))
		} else {
			err = errors.Join(err, b.LeaveInstance(ctx, me.ID))
		}
		if err != nil {
			logf("signe de vie non écrit : %v", err)
		}
	}
	beat(true)
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(mongostore.BeatEvery)
		defer t.Stop()
		for {
			select {
			case <-quit:
				return
			case <-t.C:
				beat(true)
			}
		}
	}()
	return func() { close(quit); <-done; beat(false) }
}

// --- asking -------------------------------------------------------------------

type asker struct {
	env   Env
	in    *bufio.Reader
	stdin bool
}

func newAsker(env Env, stdin bool) *asker {
	return &asker{env: env, in: bufio.NewReader(env.In), stdin: stdin}
}

func (a *asker) line(prompt string, secret bool) (string, error) {
	if !a.stdin || !secret {
		fmt.Fprint(a.env.Err, prompt)
	}
	if secret && !a.stdin {
		if f, ok := a.env.In.(*os.File); ok {
			restore, err := hideInput(f)
			if err != nil {
				return "", errors.New("the password cannot be typed without showing it here: use -password-stdin")
			}
			// Ctrl-C must not leave the terminal mute.
			sig, typed := make(chan os.Signal, 1), make(chan struct{})
			signal.Notify(sig, stopSignals...)
			go func() {
				select {
				case <-sig:
					restore()
					os.Exit(130)
				case <-typed:
				}
			}()
			defer func() { signal.Stop(sig); close(typed); restore(); fmt.Fprintln(a.env.Err) }()
		}
	}
	line, err := a.in.ReadString('\n')
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		return "", errors.New("nothing was typed")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func stdinFlag(fs *flag.FlagSet) *bool {
	return fs.Bool("password-stdin", false, "read the backup password from the first line of standard input")
}

// --- commands -----------------------------------------------------------------

func selfBackupCreate(fs *flag.FlagSet) func(Env) error {
	var f selfBackupFlags
	f.bind(fs)
	stdin := stdinFlag(fs)
	actor := fs.String("actor", "", "who makes it (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		s, err := (&collectFlags{config: f.config}).open(env)
		if err != nil {
			return err
		}
		ctx, cancel := f.context()
		defer cancel()
		st, err := openStore(ctx, env, s.cfg)
		if err != nil {
			return err
		}
		defer st.Close(context.Background())
		if err := s.attach(ctx, st, env, settingsFiles{}); err != nil {
			return err
		}
		svc := s.selfBackupService(env, st, f)
		if svc == nil {
			return errors.New("this store cannot be backed up")
		}
		if svc.Setting() == nil || *stdin {
			a := newAsker(env, *stdin)
			password, err := a.line("Mot de passe de la sauvegarde (14 caractères au moins) : ", true)
			if err != nil {
				return err
			}
			if !*stdin {
				if again, err := a.line("Encore une fois : ", true); err != nil || again != password {
					return errors.New("les deux mots de passe ne sont pas les mêmes")
				}
			}
			to, err := selfbackup.NewRecipient(password)
			if err != nil {
				return err
			}
			// Only the console sets how many are kept: nothing is deleted.
			svc.Setting = func() *selfbackup.Setting { return &selfbackup.Setting{Recipient: to} }
		}
		var done string
		if err := audited(ctx, env, st, who, "selfbackup.create", "cairn", "", func() error { done, err = svc.Run(ctx); return err }); err != nil {
			return err
		}
		fmt.Fprintln(env.Out, "Sauvegarde", done)
		fmt.Fprintln(env.Out, "Dossier :", svc.Folder.Dir)
		return nil
	}
}

func selfBackupList(fs *flag.FlagSet) func(Env) error {
	var f selfBackupFlags
	f.bind(fs)
	return func(env Env) error {
		cfg, err := config.Paths(f.config, env.Getenv)
		if err != nil {
			return err
		}
		list, err := (&selfbackup.Folder{Dir: cfg.SelfBackupDir}).List()
		if err != nil {
			return err
		}
		fmt.Fprintln(env.Out, "Dossier :", cfg.SelfBackupDir)
		if len(list) == 0 {
			fmt.Fprintln(env.Out, "Aucune sauvegarde")
			return nil
		}
		tw := tabwriter.NewWriter(env.Out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "DATE\tTAILLE (Mo)\tFICHIER")
		for _, b := range list {
			fmt.Fprintf(tw, "%s\t%.1f\t%s\n", b.At.Local().Format("02/01/2006 15:04"), float64(b.Size)/(1<<20), b.Name)
		}
		return tw.Flush()
	}
}

func selfBackupVerify(fs *flag.FlagSet) func(Env) error {
	stdin := stdinFlag(fs)
	return func(env Env) error {
		if err := wantArgs(env, 1, 1); err != nil {
			return err
		}
		password, err := newAsker(env, *stdin).line("Mot de passe de la sauvegarde : ", true)
		if err != nil {
			return err
		}
		sum, err := selfbackup.Verify(context.Background(), env.Args[0], password)
		if err != nil {
			return err
		}
		describe(env.Out, sum)
		fmt.Fprintln(env.Out, "Sauvegarde complète et lisible.")
		return nil
	}
}

// selfBackupTest works while Cairn runs: the real data is only read.
func selfBackupTest(fs *flag.FlagSet) func(Env) error {
	var f selfBackupFlags
	f.bind(fs)
	stdin := stdinFlag(fs)
	return func(env Env) error {
		if err := wantArgs(env, 0, 1); err != nil {
			return err
		}
		s, err := (&collectFlags{config: f.config}).open(env)
		if err != nil {
			return err
		}
		ctx, cancel := f.context()
		defer cancel()
		st, err := openStore(ctx, env, s.cfg)
		if err != nil {
			return err
		}
		defer st.Close(context.Background())
		if err := s.attach(ctx, st, env, settingsFiles{}); err != nil {
			return err
		}
		svc := s.selfBackupService(env, st, f)
		if svc == nil {
			return selfbackup.ErrNoTrial
		}
		var done string
		if len(env.Args) == 0 {
			done, err = svc.Test(ctx, nil)
		} else {
			file := env.Args[0]
			if _, serr := os.Stat(file); errors.Is(serr, os.ErrNotExist) && filepath.Base(file) == file {
				file = filepath.Join(svc.Folder.Dir, file) // a name of the list
			}
			password, perr := newAsker(env, *stdin).line("Mot de passe de la sauvegarde : ", true)
			if perr != nil {
				return perr
			}
			done, err = svc.TestFile(ctx, file, password)
		}
		if done != "" {
			fmt.Fprintln(env.Out, done)
		}
		return err
	}
}

func describe(w io.Writer, sum *selfbackup.Summary) {
	m := sum.Manifest
	files := cmp.Or(strings.Join(sum.Files, ", "), "aucun")
	fmt.Fprintf(w, "Sauvegarde du %s, base %q, Cairn %s\n", m.CreatedAt.Local().Format("02/01/2006 15:04"), m.Database, m.Cairn)
	fmt.Fprintf(w, "%d documents, fichiers : %s, extensions : %d fichier(s)\n", sum.Total(), files, sum.Extensions)
}

func selfBackupExtract(fs *flag.FlagSet) func(Env) error {
	stdin := stdinFlag(fs)
	out := fs.String("out", "cairn-extrait", "folder to create")
	return func(env Env) error {
		if err := wantArgs(env, 1, 1); err != nil {
			return err
		}
		password, err := newAsker(env, *stdin).line("Mot de passe de la sauvegarde : ", true)
		if err != nil {
			return err
		}
		sum, err := selfbackup.Extract(context.Background(), env.Args[0], password, *out)
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "%s : %s\n", *out, strings.Join(sum.Files, ", "))
		fmt.Fprintln(env.Out, "Ce dossier contient des clés en clair : supprime-le dès que tu n'en as plus besoin.")
		return nil
	}
}

var errRestoreRights = errors.New("ce compte MongoDB ne peut pas remplacer la base, rien n'a été modifié : relance avec CAIRN_MONGO_URI vers le compte cairn_restore (docs/MONGODB.md)")

func selfBackupRestore(fs *flag.FlagSet) func(Env) error {
	var f selfBackupFlags
	f.bind(fs)
	stdin := stdinFlag(fs)
	actor := fs.String("actor", "", "who restores (default: system user)")
	return func(env Env) error {
		if err := wantArgs(env, 1, 1); err != nil {
			return err
		}
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		cfg, err := config.Paths(f.config, env.Getenv)
		if err != nil {
			return err
		}
		file := env.Args[0]
		if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) && filepath.Base(file) == file {
			file = filepath.Join(cfg.SelfBackupDir, file) // a name of the list
		}
		ask := newAsker(env, *stdin)
		password, err := ask.line("Mot de passe de la sauvegarde : ", true)
		if err != nil {
			return err
		}
		ctx, cancel := f.context()
		defer cancel()
		// Read first: a wrong file or password does not touch the database.
		if _, err := selfbackup.Verify(ctx, file, password); err != nil {
			return err
		}
		opt := mongostore.Options{URI: cfg.Store.URI, Database: cfg.Store.Database, InventoryTTL: cfg.Store.TTL, Restoring: true}
		st, err := mongostore.Open(ctx, opt)
		if err != nil {
			return err
		}
		defer st.Close(context.Background())
		// Halfway is the worst place to learn it.
		if r, err := st.AccountRights(ctx); err == nil && !r.Restore {
			return errRestoreRights
		}
		box := &secret.Box{Env: env.Getenv(secret.KeyEnv), Path: cfg.KeyFile}
		portal := portalBox(env, f.config)
		content, _ := selfBackupContent(env, st, cfg, f)
		place := selfbackup.Place{DB: st, Database: cfg.Store.Database, Dir: filepath.Dir(f.config), ExtensionsDir: cfg.Extensions.Dir,
			Current: content, Before: &selfbackup.Folder{Dir: cfg.SelfBackupDir}, Now: time.Now}
		for _, k := range []selfbackup.KeyFile{{Name: selfbackup.FileKey, Path: box.Path, Env: secret.KeyEnv}, {Name: selfbackup.FilePortalKey, Path: portal.Path, Env: secret.PortalKeyEnv}} {
			b := box
			if k.Name == selfbackup.FilePortalKey {
				b = portal
			}
			if b.Env != "" {
				if k.Set, err = b.Key(); err != nil {
					return err
				}
			}
			place.Keys = append(place.Keys, k)
		}
		plan, err := selfbackup.Prepare(ctx, file, password, place)
		if err != nil {
			return err
		}
		showPlan(env.Out, plan, place)
		if len(plan.Problems) > 0 {
			return errors.New("restauration impossible, rien n'a été modifié")
		}
		typed, err := ask.line(fmt.Sprintf("Pour restaurer, tape le nom de la base (%s) : ", place.Database), false)
		if err != nil {
			return err
		}
		if strings.TrimSpace(typed) != place.Database {
			return errors.New("confirmation différente, rien n'a été modifié")
		}
		res, err := plan.Apply(ctx, func(s string) { fmt.Fprintln(env.Err, "-", s) })
		if res != nil && res.Before != "" {
			fmt.Fprintln(env.Out, "Copie de l'état d'avant, avec le même mot de passe :", res.Before)
		}
		if err != nil {
			return err
		}
		notes, err := finishRestore(ctx, opt, box, who, plan)
		if err != nil {
			return fmt.Errorf("données remises, mais la fin a échoué, relance la même commande : %w", err)
		}
		if c, err := tasks.LoadConfig(f.tasks); err == nil && c.Overdue != nil && !c.Overdue.Disabled && c.Overdue.Mode == tasks.ModeApply {
			notes = append(notes, "tasks.json demande la suspension réelle des impayés : vérifie-le avant de lancer Cairn")
		}
		fmt.Fprintln(env.Out, "Cairn est restauré.")
		for _, n := range slices.Concat(res.Notes, plan.Notes, notes) {
			fmt.Fprintln(env.Out, "-", n)
		}
		return nil
	}
}

func showPlan(w io.Writer, p *selfbackup.Plan, place selfbackup.Place) {
	describe(w, p.Summary)
	fmt.Fprintf(w, "\nBase à remplacer : %s\n", place.Database)
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "DONNÉES\tMAINTENANT\tAPRÈS")
	for _, c := range place.DB.Collections() {
		now, then := p.Current[c], p.Summary.Documents[c]
		if now > 0 || then > 0 {
			fmt.Fprintf(tw, "%s\t%d\t%d\n", c, now, then)
		}
	}
	tw.Flush()
	fmt.Fprintln(w, "\nFichiers")
	for _, f := range p.Files {
		fmt.Fprintf(w, "- %s : %s\n", f.Path, f.Action)
	}
	fmt.Fprintf(w, "- %s : %d fichier(s) d'extensions\n", place.ExtensionsDir, p.Summary.Extensions)
	fmt.Fprintln(w, "\nÀ savoir")
	if p.Resume {
		fmt.Fprintln(w, "- une restauration précédente a été interrompue : celle-ci la termine, avec la copie déjà faite avant elle")
	} else if !p.Empty() {
		fmt.Fprintf(w, "- l'état actuel est d'abord copié dans %s\n", place.Before.Dir)
	}
	fmt.Fprintln(w, "- comptes, mots de passe, rôles et jetons redeviennent ceux de la sauvegarde : ce que tu as désactivé ou révoqué depuis est à refaire")
	fmt.Fprintln(w, "- arrête aussi l'espace client (cairn portal) : Cairn ne peut pas le vérifier")
	for _, n := range p.Notes {
		fmt.Fprintln(w, "-", n)
	}
	for _, n := range p.Problems {
		fmt.Fprintln(w, "\nBLOQUÉ :", n)
	}
	fmt.Fprintln(w)
}

// finishRestore updates the restored database to this version, makes it
// safe to start, and gives it back.
func finishRestore(ctx context.Context, opt mongostore.Options, box *secret.Box, who string, p *selfbackup.Plan) (notes []string, err error) {
	st, err := mongostore.Open(ctx, opt) // migrations and indexes
	if err != nil {
		return nil, err
	}
	defer st.Close(context.Background())
	list, err := st.Settings(ctx)
	if err != nil {
		return nil, err
	}
	for _, v := range list {
		if v.Key != settings.KeyTasks {
			continue
		}
		safe, changed, err := simulateOverdue(v.Value)
		if err != nil {
			return nil, err
		}
		if changed {
			v.Value, v.UpdatedAt, v.UpdatedBy = safe, time.Now().UTC(), who
			if err := st.SaveSetting(ctx, v); err != nil {
				return nil, err
			}
			notes = append(notes, "la suspension des impayés était réelle : elle est remise en simulation, réactive-la dans la console quand tout est vérifié")
		}
	}
	if err := closeOwnBackup(ctx, st, who, p.Summary.Manifest.CreatedAt); err != nil {
		return nil, err
	}
	n, err := jobs.StopAll(ctx, st, who, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if n > 0 {
		notes = append(notes, fmt.Sprintf("opérations non terminées dans la sauvegarde : %d, arrêtées. Reprends dans la page Opérations celles qui servent encore", n))
	}
	calmed, stopped, err := automate.Calm(ctx, st, who, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if calmed > 0 {
		notes = append(notes, fmt.Sprintf("%d automatisation(s) agissaient sans demander : elles observent seulement, réactive-les dans la console quand tout est vérifié", calmed))
	}
	if stopped > 0 {
		notes = append(notes, fmt.Sprintf("suites d'étapes non terminées dans la sauvegarde : %d, arrêtées", stopped))
	}
	if n := settings.Unreadable(list, box); n > 0 {
		notes = append(notes, fmt.Sprintf("%d réglage(s) ont un secret illisible avec la clé restaurée : retape-les dans la console", n))
	}
	if err := st.AppendAudit(ctx, store.AuditEvent{Time: time.Now().UTC(), Actor: who, Action: "selfbackup.restore", Target: "cairn", Step: store.StepDone,
		OpID: fmt.Sprintf("restore-%d", time.Now().UnixNano()), Detail: "sauvegarde du " + p.Summary.Manifest.CreatedAt.Format(time.RFC3339)}); err != nil {
		return nil, err
	}
	return notes, st.SetRestoring(ctx, false)
}

// closeOwnBackup ends what a backup holds of its own making: it was copied
// while it was being made, so it says that it is still under way. Nobody
// has to check that or to resume it.
func closeOwnBackup(ctx context.Context, st *mongostore.Store, who string, made time.Time) error {
	now := time.Now().UTC()
	open, err := st.OpenJobs(ctx)
	if err != nil {
		return err
	}
	for _, j := range open {
		if j.State != store.JobRunning || j.Kind != web.JobBackup && j.Kind != web.JobRestoreTest {
			continue
		}
		j.State, j.EndedAt = store.JobDone, &now
		if j.Kind == web.JobRestoreTest { // how the test ended came later
			j.State, j.Error = store.JobInterrupted, "sauvegarde faite ; la suite de l'essai n'est pas dans cette sauvegarde"
		}
		for i := range j.Steps {
			if j.Steps[i].State == store.JobRunning {
				j.Steps[i].State = j.State
			}
		}
		if _, err := st.SaveJob(ctx, j); err != nil && !errors.Is(err, store.ErrConflict) {
			return err
		}
	}
	events, err := st.ListAudit(ctx, store.AuditFilter{Since: made.Add(-time.Hour), Until: made.Add(time.Minute)})
	if err != nil {
		return err
	}
	ended := map[string]bool{}
	for _, e := range events { // the newest first
		if e.Action != "selfbackup.create" && e.Action != "selfbackup.test" {
			continue
		}
		if e.Step == store.StepIntent && !ended[e.OpID] {
			end := store.AuditEvent{Time: now, Actor: who, Action: e.Action, Target: e.Target, Step: store.StepDone, OpID: e.OpID, Detail: "c'est la sauvegarde restaurée"}
			if e.Action == "selfbackup.test" {
				end.Step, end.Detail = store.StepUnknown, "la suite de l'essai n'est pas dans la sauvegarde restaurée"
			}
			return st.AppendAudit(ctx, end) // an older one would be another story
		}
		ended[e.OpID] = true
	}
	return nil
}

// simulateOverdue: a restored Cairn may be a test copy, or run next to the
// one it comes from. It does not suspend customers until someone says so.
func simulateOverdue(raw string) (string, bool, error) {
	c := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return "", false, err
	}
	o := map[string]json.RawMessage{}
	if len(c["overdue"]) == 0 || string(c["overdue"]) == "null" {
		return raw, false, nil
	}
	if err := json.Unmarshal(c["overdue"], &o); err != nil {
		return "", false, err
	}
	if string(o["mode"]) != `"`+tasks.ModeApply+`"` {
		return raw, false, nil
	}
	o["mode"] = json.RawMessage(`"` + tasks.ModeSimulation + `"`)
	var err error
	if c["overdue"], err = json.Marshal(o); err != nil {
		return "", false, err
	}
	out, err := json.Marshal(c)
	return string(out), true, err
}
