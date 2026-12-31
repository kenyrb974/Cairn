// Package backupcheck reads the last backup of each server to its end, to
// know before the day it is needed that it can be read. It only reads:
// nothing is put back anywhere, and it does not prove that a game starts.
package backupcheck

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// again is when a backup that is still the last one is read once more:
// disks lose data too.
const again = 30 * 24 * time.Hour

var ErrStore = errors.New("la base de ce Cairn ne sait pas garder ces vérifications")

type Runner struct {
	Store   store.BackupCheckStore
	Adapter func(name string) (any, bool)
	Now     func() time.Time
	Max     int64 // bytes read in one run
}

type Result struct {
	Checks []Checked
	Left   int // that wait for the next run
}

type Checked struct {
	store.BackupCheck
	Name string `json:"name"` // of the server
}

func (r *Result) Count(st store.BackupCheckState) (n int) {
	for _, c := range r.Checks {
		if c.State == st {
			n++
		}
	}
	return n
}

func (r *Result) Summary() string {
	return fmt.Sprintf("%d sauvegarde(s) lue(s) en entier, %d abîmée(s), %d non lue(s), %d au prochain passage",
		r.Count(store.BackupSound), r.Count(store.BackupDamaged), r.Count(store.BackupUnread), r.Left)
}

func (r *Result) Text(loc *time.Location) string {
	var b strings.Builder
	b.WriteString("Lecture complète de la dernière sauvegarde des serveurs. Rien n'a été restauré.\n\n")
	if len(r.Checks) == 0 {
		b.WriteString("- rien de nouveau à lire\n")
	}
	for _, c := range r.Checks {
		fmt.Fprintf(&b, "- %s, sauvegarde du %s : ", cmp.Or(c.Name, c.Target), c.Made.In(loc).Format("02/01/2006 15:04"))
		switch c.State {
		case store.BackupSound:
			fmt.Fprintf(&b, "lisible en entier, %d fichiers, en %s\n", c.Files, max(c.Took.Round(time.Second), time.Second))
		case store.BackupDamaged:
			fmt.Fprintf(&b, "ABÎMÉE. %s\n", c.Detail)
		default:
			fmt.Fprintf(&b, "non lue. %s\n", c.Detail)
		}
	}
	if r.Left > 0 {
		fmt.Fprintf(&b, "\n%d autre(s) au prochain passage.\n", r.Left)
	}
	return b.String()
}

// readable: a whole archive of a server that Cairn has a way to read.
func readable(b core.Backup) bool {
	b.Verified = "" // what an earlier check said
	if b.Target == nil || b.Status != core.BackupOK || b.Encrypted {
		return false
	}
	return b.Stored() || b.Ref.System == "pterodactyl-backups" || b.Ref.System == "pelican-backups"
}

// Run reads what was never read first, then what was read longest ago.
func (r *Runner) Run(ctx context.Context, inv *core.Inventory) (*Result, error) {
	list, err := r.Store.BackupChecks(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]store.BackupCheck{}
	for _, c := range list {
		known[c.Target] = c
	}
	servers := map[string]core.Server{}
	for _, s := range inv.Servers {
		servers[s.Ref.String()] = s
	}
	last := map[string]core.Backup{}
	for _, b := range inv.Backups {
		if !readable(b) {
			continue
		}
		t := b.Target.String()
		if old, ok := last[t]; ok && !b.CreatedAt.After(old.CreatedAt) {
			continue
		}
		if _, ok := servers[t]; ok {
			last[t] = b
		}
	}
	if len(inv.Errors) == 0 {
		for t := range known {
			if _, ok := servers[t]; !ok {
				if err := r.Store.DeleteBackupCheck(ctx, t); err != nil {
					return nil, err
				}
			}
		}
	}
	var todo []core.Backup
	for t, b := range last {
		if c, ok := known[t]; !ok || !c.Of(b) || c.State == store.BackupUnread || r.Now().Sub(c.At) > again {
			todo = append(todo, b)
		}
	}
	slices.SortFunc(todo, func(x, y core.Backup) int {
		a, b := x.Target.String(), y.Target.String()
		return cmp.Or(known[a].At.Compare(known[b].At), cmp.Compare(a, b))
	})
	res := &Result{}
	room := r.Max
	for i, b := range todo {
		if b.Size > room && b.Size <= r.Max || ctx.Err() != nil {
			res.Left = len(todo) - i
			break
		}
		c := store.BackupCheck{Target: b.Target.String(), Backup: b.Ref.String(), Made: b.CreatedAt.UTC().Truncate(time.Millisecond), Size: b.Size}
		srv := servers[c.Target]
		start := r.Now()
		if b.Size > r.Max {
			c.State, c.Detail = store.BackupUnread, "Elle est plus grande que ce que la tâche peut lire en un passage."
		} else {
			room -= b.Size
			r.read(ctx, srv, b, &c)
			if ctx.Err() != nil && c.State != store.BackupDamaged {
				c.State, c.Detail = store.BackupUnread, "La lecture a été arrêtée avant la fin."
			}
		}
		c.At = r.Now().UTC()
		c.Took = c.At.Sub(start)
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		err := r.Store.SaveBackupCheck(sctx, c)
		cancel()
		if err != nil {
			return res, err
		}
		res.Checks = append(res.Checks, Checked{c, srv.Name})
	}
	return res, nil
}

func (r *Runner) read(ctx context.Context, srv core.Server, b core.Backup, c *store.BackupCheck) {
	if b.Size == 0 && b.Stored() { // the storage tells the size itself
		c.State, c.Detail = store.BackupDamaged, "Le fichier est vide."
		return
	}
	src, id, err := r.open(ctx, srv, b)
	var got transfer.Reading
	if err == nil {
		got, err = transfer.ReadAll(ctx, src, id)
	}
	c.Files, c.Bytes = got.Files, got.Bytes
	switch {
	case err == nil:
		c.State = store.BackupSound
	case errors.Is(err, transfer.ErrDamaged):
		c.State, c.Detail = store.BackupDamaged, damage(err)
	case lost(ctx, src, id, err):
		c.State, c.Detail = store.BackupDamaged, "Le panel l'annonce, mais son fichier n'est plus là où il était gardé."
	default:
		c.State, c.Detail = store.BackupUnread, reason(err)
	}
}

func damage(err error) string {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return "Le fichier est coupé avant sa fin."
	}
	return "Son contenu ne correspond plus à ce qui a été enregistré."
}

// lost: the panel still lists a backup whose file its machine no longer has.
func lost(ctx context.Context, src core.Source, id string, err error) bool {
	var se *httpx.StatusError
	if src == nil || !errors.As(err, &se) || se.Code != http.StatusNotFound {
		return false
	}
	listed, err := src.HasSnapshot(ctx, id)
	return err == nil && listed
}

func reason(err error) string {
	var se *httpx.StatusError
	if errors.As(err, &se) {
		switch {
		case se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden:
			return "La clé n'a pas le droit de lire cette sauvegarde."
		case se.Code == http.StatusConflict:
			return "Le panel refuse pour l'instant : serveur suspendu, en installation ou en maintenance."
		case se.Code >= 500:
			return "Le système qui la garde est en panne, ou injoignable."
		}
	}
	s := strings.Join(strings.Fields(err.Error()), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

func (r *Runner) open(ctx context.Context, srv core.Server, b core.Backup) (core.Source, string, error) {
	if !strings.HasSuffix(b.Ref.System, "-backups") {
		a, _ := r.Adapter(b.Ref.Instance)
		from, ok := a.(core.BackupReader)
		if !ok {
			return nil, "", errors.New("cette source de sauvegardes n'est plus là")
		}
		src := transfer.NewBackup(from, b.Ref.ID, "")
		id, err := src.Snapshot(ctx, "") // makes nothing: the mark of the file
		return src, id, err
	}
	a, _ := r.Adapter(srv.Ref.Instance)
	m, ok := a.(core.Mover)
	if !ok {
		return nil, "", errors.New("le panel de ce serveur n'est plus là")
	}
	p, err := m.Place(ctx, srv)
	if err != nil {
		return nil, "", err
	}
	return p, b.Ref.ID, nil
}

// Apply writes what is known on the backups of an inventory just read, as
// Proxmox Backup Server does for its own.
func Apply(inv *core.Inventory, checks []store.BackupCheck) {
	known := map[string]store.BackupCheck{}
	for _, c := range checks {
		known[c.Backup] = c
	}
	for i := range inv.Backups {
		b := &inv.Backups[i]
		if c, ok := known[b.Ref.String()]; ok && b.Verified == "" && c.Of(*b) {
			switch c.State {
			case store.BackupSound:
				b.Verified = "ok"
			case store.BackupDamaged:
				b.Verified = "failed"
			}
		}
	}
}
