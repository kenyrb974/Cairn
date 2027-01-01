package extension

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
)

// Store is what this package needs from the database.
type Store interface {
	store.Store
	store.ExtensionStore
}

// Admin carries out what administrators ask. It writes the decision;
// Supervisor, in `cairn web`, applies it.
type Admin struct {
	Store   Store
	Dir     string // packages and journals
	Version string // of Cairn
	Secrets *secret.Box
	Now     func() time.Time
	// Wake, when set, makes the supervisor of this process look at once.
	Wake func()
	// Cut, when set, voids the running token of an extension at once.
	Cut func(id string)
}

// State of an extension.
const (
	StateInstalled    = "installed"
	StateStarting     = "starting"
	StateRunning      = "running"
	StateStopping     = "stopping"
	StateDisabled     = "disabled"
	StateFailed       = "failed"
	StateIncompatible = "incompatible"
	StateUpdating     = "updating"
)

var (
	ErrUnsigned    = errors.New("cette extension n'est pas signée : rien ne prouve qui l'a faite")
	ErrPermissions = errors.New("les permissions approuvées ne sont pas celles que l'extension demande : relis-les")
)

func (a *Admin) now() time.Time {
	if a.Now != nil {
		return a.Now().UTC().Truncate(time.Millisecond)
	}
	return time.Now().UTC().Truncate(time.Millisecond)
}

func (a *Admin) wake() {
	if a.Wake != nil {
		a.Wake()
	}
}

// audited writes the intent, does the work and writes its outcome.
func (a *Admin) audited(ctx context.Context, actor, action, id, detail string, do func() error) error {
	op := make([]byte, 8)
	if _, err := rand.Read(op); err != nil {
		return err
	}
	ev := store.AuditEvent{Time: a.now(), Actor: actor, Action: "extension." + action, Target: "extension:" + id,
		OpID: "ext-" + hex.EncodeToString(op), Detail: detail, Step: store.StepIntent}
	if err := a.Store.AppendAudit(ctx, ev); err != nil {
		return fmt.Errorf("journal d'audit indisponible, rien n'a été fait : %w", err)
	}
	err := do()
	ev.Time, ev.Step = a.now(), store.StepDone
	if err != nil {
		ev.Step, ev.Detail = store.StepFailed, cut(detail+" : "+err.Error(), 400)
	}
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if aerr := a.Store.AppendAudit(actx, ev); aerr != nil && err == nil {
		return fmt.Errorf("fait, mais le journal d'audit n'a pas pu le noter : %w", aerr)
	}
	a.wake()
	return err
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// change reads, changes and saves a record, again if someone else saved
// it in between.
func change(ctx context.Context, st store.ExtensionStore, id string, f func(e *store.Extension) error) (store.Extension, error) {
	for try := 0; ; try++ {
		e, err := st.ExtensionByID(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return e, fmt.Errorf("extension %q : %w", id, err)
		}
		if err != nil {
			return e, err
		}
		if err := f(&e); err != nil {
			return e, err
		}
		e, err = st.SaveExtension(ctx, e)
		if !errors.Is(err, store.ErrConflict) || try == 5 {
			return e, err
		}
	}
}

// Package finds an installed version.
func Package(e store.Extension, version string) (store.ExtensionPackage, bool) {
	i := slices.IndexFunc(e.Packages, func(p store.ExtensionPackage) bool { return p.Version == version })
	if i < 0 {
		return store.ExtensionPackage{}, false
	}
	return e.Packages[i], true
}

// ManifestOf reads the manifest kept with the record.
func ManifestOf(e store.Extension, version string) (*Manifest, error) {
	p, ok := Package(e, version)
	if !ok {
		return nil, fmt.Errorf("extension %s : la version %s n'est pas installée", e.ID, version)
	}
	return ParseManifest([]byte(p.Manifest))
}

func (a *Admin) packageDir(id, version string) string { return packageDir(a.Dir, id, version) }

func packageDir(dir, id, version string) string { return filepath.Join(dir, "packages", id, version) }

// Offer is an archive to install.
type Offer struct {
	Archive   io.Reader
	Signature []byte // content of the .sig file, nil when there is none
	SHA256    string // expected, "" when unknown
	Source    string // where it comes from, for the record
	// ID, when set, is the extension this archive must hold.
	ID string
	// Signer, when set, is the public key that must have signed it.
	Signer string
	// AllowUnsigned accepts an archive without signature.
	AllowUnsigned bool
}

// Installed is the outcome of Install.
type Installed struct {
	Extension store.Extension
	Manifest  *Manifest
	Update    bool
	// NewPermissions wait for an approval before the update runs.
	NewPermissions []string
}

// Install checks an archive and unpacks it. A new extension stays off
// until Enable. A new version of an installed one replaces it, unless it
// asks for more permissions: then it waits for Enable too.
func (a *Admin) Install(ctx context.Context, actor string, o Offer) (*Installed, error) {
	if err := a.prepareDir(); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(a.Dir, "staging-")
	if err != nil {
		return nil, fmt.Errorf("dossier des extensions : %w", err)
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, "archive")
	sum, err := saveArchive(archive, o.Archive)
	if err != nil {
		return nil, err
	}
	if o.SHA256 != "" && !strings.EqualFold(o.SHA256, sum) {
		return nil, fmt.Errorf("somme de contrôle fausse : attendue %s, obtenue %s", strings.ToLower(o.SHA256), sum)
	}
	signer := ""
	if o.Signature != nil {
		if signer, err = VerifySignature(o.Signature, sum); err != nil {
			return nil, err
		}
	} else if !o.AllowUnsigned || o.Signer != "" {
		return nil, ErrUnsigned
	}
	if o.Signer != "" && signer != o.Signer {
		return nil, fmt.Errorf("cette archive est signée par une autre clé (%s) que celle du catalogue (%s)", KeyFingerprint(signer), KeyFingerprint(o.Signer))
	}
	tree := filepath.Join(stage, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return nil, err
	}
	f, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	err = unpack(f, tree)
	f.Close()
	if err != nil {
		return nil, err
	}
	m, raw, err := loadTree(tree)
	if err != nil {
		return nil, err
	}
	if o.ID != "" && m.ID != o.ID {
		return nil, fmt.Errorf("cette archive contient l'extension %s, pas %s", m.ID, o.ID)
	}
	if err := m.Compatible(a.Version); err != nil {
		return nil, err
	}
	// Archives made on Windows lose the executable bit.
	if err := os.Chmod(filepath.Join(tree, filepath.FromSlash(m.Command())), 0o755); err != nil {
		return nil, err
	}
	digest, err := treeDigest(tree)
	if err != nil {
		return nil, err
	}
	pkg := store.ExtensionPackage{Version: m.Version, ArchiveSHA256: sum, TreeSHA256: digest, SignedBy: signer,
		Source: cut(o.Source, 300), InstalledAt: a.now(), InstalledBy: actor, Manifest: string(raw)}

	out := &Installed{Manifest: m}
	old, err := a.Store.ExtensionByID(ctx, m.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		out.Update = true
		if err := checkUpdate(old, pkg); err != nil {
			return nil, err
		}
		// It would run at once: not if that breaks another one.
		if old.Enabled && len(Missing(m.Permissions, old.Granted)) == 0 {
			all, err := a.Store.Extensions(ctx)
			if err != nil {
				return nil, err
			}
			if err := errors.Join(checkRelations(m, all), checkDependents(m, all)); err != nil {
				return nil, err
			}
		}
	}
	action := "install"
	if out.Update {
		action = "update"
	}
	err = a.audited(ctx, actor, action, m.ID, "version "+m.Version+", sha256 "+sum[:16], func() error {
		if out.Update {
			a.prune(old)
		}
		dst := a.packageDir(m.ID, m.Version)
		if err := os.RemoveAll(dst); err != nil { // left by an interrupted installation
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.Rename(tree, dst); err != nil {
			return err
		}
		if !out.Update {
			out.Extension, err = a.Store.SaveExtension(ctx, store.Extension{ID: m.ID, Version: m.Version, Packages: []store.ExtensionPackage{pkg}})
			return err
		}
		out.Extension, err = change(ctx, a.Store, m.ID, func(e *store.Extension) error {
			if err := checkUpdate(*e, pkg); err != nil {
				return err
			}
			e.Packages = slices.DeleteFunc(e.Packages, func(p store.ExtensionPackage) bool {
				return p.Version != e.Version && p.Version != e.Previous || p.Version == pkg.Version
			})
			e.Packages = append(e.Packages, pkg)
			e.Pending = ""
			out.NewPermissions = nil
			if e.GrantedAt.IsZero() { // never approved: nothing to compare with
				e.Version = m.Version
				return nil
			}
			if out.NewPermissions = Missing(m.Permissions, e.Granted); len(out.NewPermissions) > 0 {
				e.Pending = m.Version
				return nil
			}
			switchTo(e, m.Version, e.Granted)
			return nil
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// switchTo makes version the one to run, on trial.
func switchTo(e *store.Extension, version string, granted []string) {
	// While its data still waits to be put back, that version never ran: the
	// copy goes with the one before.
	if !e.RestoreData || e.Previous == "" {
		e.Previous, e.PreviousGranted = e.Version, e.Granted
	}
	e.Version, e.Granted = version, granted
	e.Trial, e.Pending = e.Enabled, ""
}

// checkUpdate refuses an update that is older, or signed by someone else.
func checkUpdate(e store.Extension, pkg store.ExtensionPackage) error {
	cur, ok := Package(e, e.Version)
	if !ok {
		return nil
	}
	was, err := ParseSemver(cur.Version)
	if err != nil {
		return err
	}
	now, err := ParseSemver(pkg.Version)
	if err != nil {
		return err
	}
	switch c := now.Compare(was); {
	case c == 0:
		return fmt.Errorf("la version %s est déjà installée", pkg.Version)
	case c < 0:
		return fmt.Errorf("la version %s est plus ancienne que celle installée (%s). Pour revenir en arrière : cairn extensions rollback", pkg.Version, cur.Version)
	}
	if cur.SignedBy != "" && pkg.SignedBy != cur.SignedBy {
		return fmt.Errorf("mise à jour refusée : elle n'est pas signée avec la clé de la version installée (%s). Si l'auteur a changé de clé, désinstalle puis réinstalle", KeyFingerprint(cur.SignedBy))
	}
	return nil
}

func saveArchive(path string, r io.Reader) (string, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, MaxArchive+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("lecture de l'archive : %w", err)
	}
	if n > MaxArchive {
		return "", fmt.Errorf("archive de plus de %d Mio", MaxArchive>>20)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// loadTree reads the manifest of an unpacked extension and checks that
// the programs it names are there.
func loadTree(dir string) (*Manifest, []byte, error) {
	f, err := os.Open(filepath.Join(dir, ManifestFile))
	if err != nil {
		return nil, nil, fmt.Errorf("%s manque à la racine de l'archive", ManifestFile)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxManifest+1))
	if err != nil {
		return nil, nil, err
	}
	m, err := ParseManifest(raw)
	if err != nil {
		return nil, nil, err
	}
	for plat, cmd := range m.Runtime.Commands {
		if st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(cmd))); err != nil || !st.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("manifeste invalide : le programme %q (%s) n'est pas dans l'archive", cmd, plat)
		}
	}
	return m, raw, nil
}

// Validate checks an archive (.tar.gz) or a folder without installing it.
func Validate(path, cairn string) (*Manifest, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	dir := path
	if !st.IsDir() {
		tmp, err := os.MkdirTemp("", "cairn-extension-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if st.Size() > MaxArchive {
			return nil, fmt.Errorf("archive de plus de %d Mio", MaxArchive>>20)
		}
		if err := unpack(f, tmp); err != nil {
			return nil, err
		}
		dir = tmp
	}
	m, _, err := loadTree(dir)
	if err != nil {
		return nil, err
	}
	return m, m.Compatible(cairn)
}

func (a *Admin) prepareDir() error {
	if a.Dir == "" {
		return errors.New("aucun dossier pour les extensions : règle \"extensions\": {\"dir\": \"...\"} dans cairn.json")
	}
	for _, d := range []string{a.Dir, filepath.Join(a.Dir, "packages"), filepath.Join(a.Dir, "logs"), filepath.Join(a.Dir, "data-copies")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("dossier des extensions : %w", err)
		}
	}
	return sameOwner(a.Dir)
}

// prune removes the unpacked versions the record no longer needs.
func (a *Admin) prune(e store.Extension) {
	base := filepath.Join(a.Dir, "packages", e.ID)
	list, _ := os.ReadDir(base)
	for _, d := range list {
		if n := d.Name(); n != e.Version && n != e.Previous && n != e.Pending {
			_ = os.RemoveAll(filepath.Join(base, n))
		}
	}
}

// Enable approves a version with exactly the permissions it asks for, and
// starts it. version and approved are what the administrator read: if the
// extension changed meanwhile, nothing happens. For an update that waits
// for new permissions, version is the pending one.
func (a *Admin) Enable(ctx context.Context, actor, id, version string, approved []string) error {
	detail := "version " + version + ", permissions " + strings.Join(approved, " ")
	return a.audited(ctx, actor, "enable", id, detail, func() error {
		all, err := a.Store.Extensions(ctx)
		if err != nil {
			return err
		}
		_, err = change(ctx, a.Store, id, func(e *store.Extension) error {
			if version != e.Version && (version != e.Pending || version == "") {
				return fmt.Errorf("la version %s n'est plus celle qui attend une approbation : recharge la page", version)
			}
			m, err := ManifestOf(*e, version)
			if err != nil {
				return err
			}
			if err := m.Compatible(a.Version); err != nil {
				return err
			}
			if len(Missing(m.Permissions, approved)) > 0 || len(Missing(approved, m.Permissions)) > 0 {
				return ErrPermissions
			}
			for _, f := range m.Config {
				if f.Required && f.Default == "" && e.Config[f.Key] == "" {
					return fmt.Errorf("remplis d'abord le réglage « %s »", f.Label)
				}
			}
			if err := checkRelations(m, all); err != nil {
				return err
			}
			if err := checkDependents(m, all); err != nil {
				return err
			}
			granted := append([]string{}, m.Permissions...)
			if version == e.Pending {
				switchTo(e, version, granted)
			} else {
				e.Granted = granted
			}
			e.Enabled, e.RevokedAt = true, nil
			e.GrantedBy, e.GrantedAt = actor, a.now()
			e.Restarts++ // also takes it out of "failed"
			return nil
		})
		return err
	})
}

// Disable stops an extension; its data and its approval stay.
func (a *Admin) Disable(ctx context.Context, actor, id string) error {
	return a.audited(ctx, actor, "disable", id, "", func() error {
		deps, err := a.dependents(ctx, id)
		if err != nil {
			return err
		}
		if len(deps) > 0 {
			return fmt.Errorf("d'autres extensions en ont besoin : désactive d'abord %s", strings.Join(deps, ", "))
		}
		_, err = change(ctx, a.Store, id, func(e *store.Extension) error { e.Enabled, e.Trial = false, false; return nil })
		return err
	})
}

// Revoke withdraws the access at once, whatever depends on it. Only a new
// approval gives it back.
func (a *Admin) Revoke(ctx context.Context, actor, id string) error {
	return a.audited(ctx, actor, "revoke", id, "", func() error {
		if a.Cut != nil {
			a.Cut(id)
		}
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error {
			at := a.now()
			e.Enabled, e.Trial, e.RevokedAt = false, false, &at
			return nil
		})
		return err
	})
}

// Restart stops and starts an extension that is on.
func (a *Admin) Restart(ctx context.Context, actor, id string) error {
	return a.audited(ctx, actor, "restart", id, "", func() error {
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error {
			if !e.Enabled {
				return errors.New("elle est désactivée : active-la")
			}
			e.Restarts++
			return nil
		})
		return err
	})
}

// RetryEvents sends again the events set aside, or only the one given.
func (a *Admin) RetryEvents(ctx context.Context, actor, id, event string) (n int, err error) {
	return a.failedEvents(ctx, actor, "events.retry", id, event, func(key string) error {
		return a.Store.RetryEvent(ctx, key, nextSeq(a.now()), a.now())
	})
}

// DropEvents forgets the events set aside, or only the one given.
func (a *Admin) DropEvents(ctx context.Context, actor, id, event string) (n int, err error) {
	return a.failedEvents(ctx, actor, "events.drop", id, event, func(key string) error { return a.Store.DropEvent(ctx, key) })
}

func (a *Admin) failedEvents(ctx context.Context, actor, action, id, event string, do func(key string) error) (n int, err error) {
	if _, err := a.Store.ExtensionByID(ctx, id); err != nil {
		return 0, err
	}
	err = a.audited(ctx, actor, action, id, cut(event, 60), func() error {
		list, err := a.Store.ExtensionEvents(ctx, id, store.EventFailed, maxFailed)
		if err != nil {
			return err
		}
		slices.Reverse(list) // in their first order
		for _, e := range list {
			if event != "" && e.ID != event {
				continue
			}
			switch err := do(e.Key); {
			case err == nil:
				n++
			case !errors.Is(err, store.ErrNotFound): // else someone else was faster
				return err
			}
		}
		if n == 0 {
			return errors.New("aucun événement mis de côté ne correspond")
		}
		return nil
	})
	return n, err
}

// Rollback goes back to the version before the last update, with the
// permissions it had. Its data stays as the newer version left it, unless
// restore asks for the copy made just before the update.
func (a *Admin) Rollback(ctx context.Context, actor, id string, restore bool) error {
	detail := "données gardées"
	if restore {
		detail = "données d'avant la mise à jour"
	}
	return a.audited(ctx, actor, "rollback", id, detail, func() error {
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error {
			// Asked before, and not done yet: it still has to be.
			if restore && !e.RestoreData && !hasSnapshot(a.Dir, *e) {
				return errors.New("aucune copie des données d'avant la mise à jour")
			}
			e.RestoreData = restore || e.RestoreData
			return rollback(e)
		})
		return err
	})
}

func rollback(e *store.Extension) error {
	if _, ok := Package(*e, e.Previous); !ok {
		return errors.New("aucune version précédente à retrouver")
	}
	e.Version, e.Granted = e.Previous, e.PreviousGranted
	e.Previous, e.PreviousGranted, e.Trial = "", nil, false
	return nil
}

// Uninstall removes an extension that is off: programs, settings, data and
// journal. The audit log keeps what it did.
func (a *Admin) Uninstall(ctx context.Context, actor, id string) error {
	if err := CheckID(id); err != nil {
		return err
	}
	return a.audited(ctx, actor, "uninstall", id, "", func() error {
		e, err := a.Store.ExtensionByID(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("extension %q : %w", id, err)
		}
		if err != nil {
			return err
		}
		if e.Enabled {
			return errors.New("désactive-la d'abord")
		}
		all, err := a.Store.ExtensionStatuses(ctx)
		if err != nil {
			return err
		}
		if st := all[id]; Alive(st, a.now()) {
			return errors.New("elle est en train de s'arrêter : réessaie dans quelques secondes")
		}
		if err := os.RemoveAll(filepath.Join(a.Dir, "packages", id)); err != nil {
			return err
		}
		if err := a.Store.DeleteExtension(ctx, id); err != nil {
			return err
		}
		if err := dropLinks(ctx, a.Store, id); err != nil {
			return err
		}
		for _, p := range []string{logPath(a.Dir, id), logPath(a.Dir, id) + ".1", snapshotPath(a.Dir, id)} {
			_ = os.Remove(p)
		}
		return nil
	})
}

// Stale is the age after which a status no longer says anything: `cairn
// web` is not running.
const Stale = 30 * time.Second

// StateWaiting: enabled, but no `cairn web` runs it.
const StateWaiting = "waiting"

// StateOf is what to show: what was decided, and what `cairn web` last saw.
func StateOf(e store.Extension, st store.ExtensionStatus, now time.Time) string {
	switch {
	case !e.Enabled && Alive(st, now):
		return StateStopping
	case !e.Enabled && e.GrantedAt.IsZero():
		return StateInstalled
	case !e.Enabled:
		return StateDisabled
	case st.State == StateFailed || st.State == StateIncompatible:
		return st.State
	case now.Sub(st.SeenAt) >= Stale:
		return StateWaiting
	case st.State == StateInstalled || st.State == StateDisabled || st.State == "":
		return StateStarting
	}
	return st.State
}

// StateLabel names a state for people.
func StateLabel(state string) string {
	if l := stateLabels[state]; l != "" {
		return l
	}
	return state
}

var stateLabels = map[string]string{
	StateInstalled: "À approuver", StateStarting: "Démarre", StateRunning: "En marche", StateStopping: "S'arrête", StateDisabled: "Désactivée",
	StateFailed: "Arrêtée après une panne", StateIncompatible: "Incompatible", StateUpdating: "Mise à jour", StateWaiting: "Attend cairn web",
}

// Alive reports whether a program was running a moment ago.
func Alive(st store.ExtensionStatus, now time.Time) bool {
	return slices.Contains([]string{StateStarting, StateRunning, StateStopping, StateUpdating}, st.State) && now.Sub(st.SeenAt) < Stale
}

// Configure saves settings. A secret left empty keeps its value.
func (a *Admin) Configure(ctx context.Context, actor, id string, values map[string]string) error {
	return a.audited(ctx, actor, "configure", id, "", func() error { // never the values
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error {
			version := e.Version
			if e.Pending != "" {
				version = e.Pending
			}
			m, err := ManifestOf(*e, version)
			if err != nil {
				return err
			}
			for k := range values {
				if !slices.ContainsFunc(m.Config, func(f ConfigField) bool { return f.Key == k }) {
					return fmt.Errorf("réglage %q inconnu de cette extension", k)
				}
			}
			next := map[string]string{}
			for k, v := range e.Config { // kept for a rollback
				next[k] = v
			}
			for _, f := range m.Config {
				v, given := values[f.Key]
				if !given || f.Type == "secret" && v == "" && e.Config[f.Key] != "" {
					continue
				}
				if v, err = f.Check(v); err != nil {
					return err
				}
				if v != "" && f.Type == "secret" {
					if a.Secrets == nil {
						return errors.New("aucune clé de chiffrement pour garder ce secret")
					}
					if v, err = a.Secrets.Seal(v, sealContext(id, f.Key)); err != nil {
						return err
					}
				}
				if v == "" {
					delete(next, f.Key)
				} else {
					next[f.Key] = v
				}
			}
			e.Config = next
			return nil
		})
		return err
	})
}

// Secret is a secret kept for an extension; its value is never shown.
type Secret struct {
	Key, Label string
	Required   bool // by the version in use
	Unused     bool // no setting of the version in use, nor of the one that waits
}

// Secrets lists those kept, sealed, for an extension: also the ones that only
// an earlier version asked for.
func Secrets(e store.Extension) []Secret {
	var out []Secret
	seen := map[string]bool{}
	add := func(version string, unused bool) {
		m, err := ManifestOf(e, version)
		if err != nil {
			return
		}
		for _, f := range m.Config {
			if e.Config[f.Key] == "" || seen[f.Key] {
				continue
			}
			seen[f.Key] = true
			if f.Type == "secret" {
				out = append(out, Secret{Key: f.Key, Label: f.Label, Required: f.Required && version == e.Version, Unused: unused})
			}
		}
	}
	add(e.Version, false)
	add(e.Pending, false)
	add(e.Previous, true)
	var left []string // whatever it was, no version left says
	for k := range e.Config {
		if !seen[k] {
			left = append(left, k)
		}
	}
	slices.Sort(left)
	for _, k := range left {
		out = append(out, Secret{Key: k, Label: k, Unused: true})
	}
	return out
}

// ForgetSecret erases a secret. An extension that runs starts again without it.
func (a *Admin) ForgetSecret(ctx context.Context, actor, id, key string) error {
	return a.audited(ctx, actor, "forget", id, "secret "+cut(key, 60), func() error {
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error {
			list := Secrets(*e)
			i := slices.IndexFunc(list, func(s Secret) bool { return s.Key == key })
			if i < 0 {
				return fmt.Errorf("aucun secret %q enregistré pour cette extension", key)
			}
			if list[i].Required && e.Enabled {
				return fmt.Errorf("elle ne marche pas sans « %s » : désactive-la d'abord, ou enregistre une autre valeur", list[i].Label)
			}
			next := maps.Clone(e.Config)
			delete(next, key)
			e.Config = next
			return nil
		})
		return err
	})
}

func sealContext(id, key string) string { return "extension:" + id + ":" + key }

// openConfig gives an extension its settings, defaults included, in clear.
func openConfig(m *Manifest, e store.Extension, box *secret.Box) (map[string]string, error) {
	out := map[string]string{}
	for _, f := range m.Config {
		v := e.Config[f.Key]
		if v == "" {
			v = f.Default
		} else if f.Type == "secret" {
			if box == nil {
				return nil, secret.ErrNoKey
			}
			var err error
			if v, err = box.Open(v, sealContext(e.ID, f.Key)); err != nil {
				return nil, fmt.Errorf("réglage « %s » : %w", f.Label, err)
			}
		}
		if v != "" {
			out[f.Key] = v
		}
	}
	return out, nil
}
