// Package update replaces the program of a Cairn installed as a systemd
// service, after a backup, and puts the old one back when the new one does
// not start. It runs as root, outside of the service: Cairn itself never
// has the right to change its own program.
package update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Machine is what an update asks of the system. Tests replace it.
type Machine interface {
	// Unit reads how a service runs; nil when it does not exist.
	Unit(ctx context.Context, name string) (*Unit, error)
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
	// Active tells whether it runs, and how many times it was started again.
	Active(ctx context.Context, name string) (bool, int, error)
	// Run starts a program with the account and the environment of u.
	Run(ctx context.Context, u *Unit, c Command) error
	// Logs are the last lines of a service since then.
	Logs(ctx context.Context, name string, since time.Time) string
	// Ready asks a console whether it answers, its database too.
	Ready(ctx context.Context, u *Unit) error
}

// Command is a program run beside the service.
type Command struct {
	Program string
	Args    []string
	In      io.Reader
	Out     io.Writer
	Err     io.Writer
	// EnvFile is read after those of the service: it wins.
	EnvFile string
	// Terminal lets the program ask for a password.
	Terminal bool
}

// Updater holds what an update needs to know.
type Updater struct {
	Machine Machine
	Console string // its unit
	Portal  string // the unit of the customer portal, which may not exist
	Dir     string // where the old program and the record are kept; root only
	Again   string // the command that goes back, with a program that knows it
	Say     func(format string, a ...any)
	Wait    time.Duration // for the new version to answer
	Pause   time.Duration // between two looks
	Now     func() time.Time
}

// Record tells what the last update did, for a later way back.
type Record struct {
	From   string    `json:"from"`
	To     string    `json:"to"`
	At     time.Time `json:"at"`
	Backup string    `json:"backup"` // full path
	Portal bool      `json:"portal"` // the customer portal was running
	Undone bool      `json:"undone,omitempty"`
}

// ErrUndone: the new version did not work, the old one is back.
var ErrUndone = errors.New("la nouvelle version ne marche pas ici : l'ancienne est remise en service")

// newerData is what a program says of a database changed by a newer one
// (mongostore.ErrNewerSchema): only its text comes out of another program.
const newerData = "written by a newer version of Cairn"

func (u *Updater) previous() string { return filepath.Join(u.Dir, "previous") }
func (u *Updater) record() string   { return filepath.Join(u.Dir, "last.json") }

// Last reads the record of the last update; nil when there was none.
func (u *Updater) Last() (*Record, error) {
	b, err := os.ReadFile(u.record())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", u.record(), err)
	}
	return &r, nil
}

func (u *Updater) save(r Record) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return place(bytes.NewReader(b), u.record(), 0o600)
}

// ConsoleUnit reads the service of the console.
func (u *Updater) ConsoleUnit(ctx context.Context) (*Unit, error) {
	c, err := u.Machine.Unit(ctx, u.Console)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, fmt.Errorf("pas de service %q sur cette machine : cette commande ne sait mettre à jour qu'un Cairn installé avec systemd (docs/MISE-A-JOUR.md)", u.Console)
	}
	return c, nil
}

// Version asks a program which one it is.
func (u *Updater) Version(ctx context.Context, unit *Unit, program string) (string, error) {
	var out bytes.Buffer
	if err := u.Machine.Run(ctx, unit, Command{Program: program, Args: []string{"version"}, Out: &out, Err: io.Discard}); err != nil {
		return "", fmt.Errorf("%s ne démarre pas : %w", program, err)
	}
	v, ok := strings.CutPrefix(strings.TrimSpace(out.String()), "cairn ")
	if !ok {
		return "", fmt.Errorf("%s n'est pas Cairn", program)
	}
	return v, nil
}

// Stage puts a new program next to the one in use, and asks it its version.
func (u *Updater) Stage(ctx context.Context, unit *Unit, program string) (staged, version string, err error) {
	staged = filepath.Join(filepath.Dir(unit.Program), ".cairn-next")
	if err := copyTo(program, staged, 0o755); err != nil {
		return "", "", err
	}
	if version, err = u.Version(ctx, unit, staged); err != nil {
		_ = os.Remove(staged)
		return "", "", err
	}
	return staged, version, nil
}

// What "cairn selfbackup create" prints.
var (
	backupLine = regexp.MustCompile(`(?m)^Sauvegarde (cairn-[\w-]+\.cairnbak)\b`)
	backupDir  = regexp.MustCompile(`(?m)^Dossier : (.+)$`)
)

func (u *Updater) backup(ctx context.Context, unit *Unit, actor string) (string, error) {
	var out, problem bytes.Buffer
	args := append([]string{"selfbackup", "create", "-actor", actor}, unit.files()...)
	if err := u.Machine.Run(ctx, unit, Command{Program: unit.Program, Args: args, Out: &out, Err: &problem}); err != nil {
		return "", fmt.Errorf("sauvegarde impossible, rien n'a été changé. Si son mot de passe n'est pas encore choisi, fais-le dans la console, page Sauvegarde de Cairn.\n%s", strings.TrimSpace(problem.String()))
	}
	name, dir := backupLine.FindStringSubmatch(out.String()), backupDir.FindStringSubmatch(out.String())
	if name == nil || dir == nil {
		return "", fmt.Errorf("sauvegarde : réponse inattendue, rien n'a été changé : %q", out.String())
	}
	return path.Join(dir[1], name[1]), nil // of the service: always Linux
}

// services are the ones to stop, the portal first.
func (u *Updater) services(portal bool) []string {
	if portal {
		return []string{u.Portal, u.Console}
	}
	return []string{u.Console}
}

func (u *Updater) stop(ctx context.Context, list []string) error {
	for _, name := range list {
		u.Say("arrêt de %s", name)
		if err := u.Machine.Stop(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// start starts the console, waits for it, then the portal.
func (u *Updater) start(ctx context.Context, unit *Unit, list []string) error {
	for i := len(list) - 1; i >= 0; i-- {
		name, since := list[i], u.Now()
		u.Say("démarrage de %s", name)
		err := u.Machine.Start(ctx, name)
		if err == nil {
			err = u.settled(ctx, unit, name)
		}
		if err != nil {
			return fmt.Errorf("%s : %w\n%s", name, err, u.Machine.Logs(ctx, name, since))
		}
	}
	return nil
}

// settled waits until a service works, and still does a moment later: one
// that fails at once is started again and again by systemd.
func (u *Updater) settled(ctx context.Context, unit *Unit, name string) error {
	const looks, tries = 3, 2
	_, first, err := u.Machine.Active(ctx, name)
	if err != nil {
		return err
	}
	good, seen, end := 0, first, u.Now().Add(u.Wait)
	for {
		on, restarts, err := u.Machine.Active(ctx, name)
		switch {
		case err != nil:
		case restarts-first >= tries:
			return errors.New("le service s'arrête à chaque démarrage")
		case !on:
			err = errors.New("le service est arrêté")
		case name == u.Console:
			err = u.Machine.Ready(ctx, unit)
		}
		if good++; err != nil || restarts != seen {
			good, seen = 0, restarts
		}
		if good == looks {
			return nil
		}
		if !u.Now().Before(end) {
			return fmt.Errorf("ne marche toujours pas après %s : %w", u.Wait, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(u.Pause):
		}
	}
}

// Apply replaces the program. staged comes from Stage; b serves when the new
// version fails after it changed the database.
func (u *Updater) Apply(ctx context.Context, unit *Unit, staged, from, to, actor string, b Back) (Record, error) {
	defer os.Remove(staged)
	r := Record{From: from, To: to, At: u.Now().UTC()}
	var err error
	if r.Portal, _, err = u.Machine.Active(ctx, u.Portal); err != nil {
		return r, err
	}
	// What cannot be reached now would look broken once updated, and once
	// put back too.
	if err := u.Machine.Ready(ctx, unit); err != nil {
		return r, fmt.Errorf("rien n'a été changé : la console en service ne répond pas, donc impossible de vérifier ensuite que la nouvelle version marche : %w", err)
	}
	list := u.services(r.Portal)
	if err := u.stop(ctx, list); err != nil {
		return r, errors.Join(err, u.start(ctx, unit, list))
	}
	u.Say("sauvegarde de Cairn")
	if r.Backup, err = u.backup(ctx, unit, actor); err != nil {
		return r, errors.Join(err, u.start(ctx, unit, list))
	}
	u.Say("sauvegarde : %s", r.Backup)
	if err = copyTo(unit.Program, u.previous(), 0o755); err == nil {
		err = u.save(r)
	}
	if err == nil {
		err = os.Rename(staged, unit.Program)
	}
	if err != nil {
		return r, errors.Join(fmt.Errorf("rien n'a été changé : %w", err), u.start(ctx, unit, list))
	}
	failed := u.start(ctx, unit, list)
	if failed == nil {
		return r, nil
	}
	u.Say("échec : %v", failed)
	if err := u.back(ctx, unit, list, &r, b); err != nil {
		return r, fmt.Errorf("%s ne démarre pas, et le retour à %s n'est pas fini : %w", to, from, err)
	}
	return r, ErrUndone
}

// Back tells how to go back.
type Back struct {
	Data     bool   // restore the backup even if the old program can read the database
	EnvFile  string // for the restore: another MongoDB account
	In       io.Reader
	Out, Err io.Writer
	Terminal bool // someone can type the password
}

// Retry is the command that goes back the way b asks. data: the backup was
// to be restored, even if nobody asked for it.
func (u *Updater) Retry(b Back, data bool) string {
	c := u.Again
	if data || b.Data {
		c += " -data"
	}
	if b.EnvFile != "" {
		c += " -restore-env " + b.EnvFile
	}
	return c
}

// ErrNeedsData: only a person has the password of the backup.
var ErrNeedsData = errors.New("la base a été transformée par la nouvelle version : l'ancienne a besoin de la sauvegarde d'avant, donc de son mot de passe")

// Rollback puts back the program from before the last update.
func (u *Updater) Rollback(ctx context.Context, unit *Unit, r Record, b Back) (Record, error) {
	on, _, err := u.Machine.Active(ctx, u.Portal)
	if err != nil {
		return r, err
	}
	// It may be stopped because the update failed.
	err = u.back(ctx, unit, u.services(on || r.Portal), &r, b)
	return r, err
}

func (u *Updater) back(ctx context.Context, unit *Unit, list []string, r *Record, b Back) error {
	u.Say("retour à %s", r.From)
	if err := u.stop(ctx, list); err != nil {
		return err
	}
	if err := copyTo(u.previous(), unit.Program, 0o755); err != nil {
		return err
	}
	// The simplest command that opens the database.
	var said bytes.Buffer
	err := u.Machine.Run(ctx, unit, Command{Program: unit.Program, Args: append([]string{"user", "list"}, unit.config()...), Out: io.Discard, Err: &said})
	newer := err != nil && strings.Contains(said.String(), newerData)
	if err != nil && !newer {
		u.Say("l'ancienne version ne lit pas la base : %s", strings.TrimSpace(said.String()))
	}
	if newer || b.Data {
		if b.In == nil {
			return ErrNeedsData
		}
		u.Say("restauration de %s", r.Backup)
		args := append([]string{"selfbackup", "restore"}, unit.files()...)
		if !b.Terminal {
			args = append(args, "-password-stdin")
		}
		c := Command{Program: unit.Program, Args: append(args, r.Backup), In: b.In, Out: b.Out, Err: b.Err, EnvFile: b.EnvFile, Terminal: b.Terminal}
		if err := u.Machine.Run(ctx, unit, c); err != nil {
			return fmt.Errorf("restauration non faite (%w). Cairn reste arrêté. Corrige, puis lance : %s", err, u.Retry(b, true))
		}
	}
	if err := u.start(ctx, unit, list); err != nil {
		return err
	}
	r.Undone = true
	return u.save(*r)
}

// Tool keeps the program that runs now, and tells where: the one in service
// may be too old to know how to go back.
func (u *Updater) Tool() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	to := filepath.Join(u.Dir, "cairn")
	return to, copyTo(self, to, 0o755)
}

func (u *Updater) deploy(version string) string { return filepath.Join(u.Dir, "deploy", version) }

// KeepDeploy files the deployment files that Unpack just wrote under their
// version, and tells where.
func (u *Updater) KeepDeploy(version string) (string, error) {
	if version == unpacked || version == "." || version != filepath.Base(version) || !filepath.IsLocal(version) {
		return "", fmt.Errorf("version %q inattendue", version)
	}
	to := u.deploy(version)
	if err := os.RemoveAll(to); err != nil {
		return "", err
	}
	err := os.Rename(u.deploy(unpacked), to)
	if errors.Is(err, os.ErrNotExist) { // an archive without any
		err = nil
	}
	return to, err
}

// DeployFile is the path of a deployment file of a version, empty when it
// was not kept.
func (u *Updater) DeployFile(version, name string) string {
	p := filepath.Join(u.deploy(version), name)
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// SameDeploy tells whether a file is known to be the same in two versions.
func (u *Updater) SameDeploy(name, from, to string) bool {
	a, errA := os.ReadFile(filepath.Join(u.deploy(from), name))
	b, errB := os.ReadFile(filepath.Join(u.deploy(to), name))
	return from != to && errA == nil && errB == nil && bytes.Equal(a, b)
}

func copyTo(from, to string, mode os.FileMode) error {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	return place(f, to, mode)
}

// place writes a file whole or not at all, even across a power cut.
func place(r io.Reader, to string, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(to), ".cairn-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), to)
	}
	return err
}
