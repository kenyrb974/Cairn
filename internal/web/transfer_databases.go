package web

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// The databases of a server, copied into new ones at the target.

// databaseTry is short: the person waits for the form.
const databaseTry = 5 * time.Second

type databaseChoice struct {
	Name    string
	Checked bool
	Problem string // why it cannot be copied
}

func (s *Server) copier(l *transfer.Limiter) transfer.DatabaseCopier {
	if s.Copier != nil {
		return s.Copier
	}
	return l
}

// databasePlan tries to enter each database now: most hosters keep them on a
// private network, and it is better known before the copy. room is how many
// more the target accepts, -1 without a limit. dst is nil for a server that is
// not made yet. The answer is nil when there is nothing to choose.
func (s *Server) databasePlan(ctx context.Context, src, dst core.Place, room int, posted url.Values) []databaseChoice {
	from, ok := src.(core.DatabaseSource)
	to, ok2 := dst.(core.DatabaseMaker)
	if !ok || !ok2 && dst != nil || s.AccountBox == nil {
		return nil
	}
	list, err := from.Databases(ctx)
	if err != nil || len(list) == 0 {
		return nil // the number of databases is told apart
	}
	var there []core.Database
	if dst != nil {
		there, err = to.Databases(ctx)
	}
	out := make([]databaseChoice, len(list))
	var wg sync.WaitGroup
	for i, d := range list {
		out[i].Name = d.Name
		switch {
		case err != nil:
			out[i].Problem = "Le panel de destination ne donne pas ses bases de données."
		case transfer.HasDatabase(there, d.Name):
			out[i].Problem = "Une base de ce nom existe déjà à l'arrivée."
		default:
			wg.Go(func() {
				ctx, cancel := context.WithTimeout(ctx, databaseTry)
				defer cancel()
				err := s.copier(transfer.NewLimiter(0)).Try(ctx, d)
				if ctx.Err() != nil {
					err = errors.New("le serveur de base de données ne répond pas à Cairn")
				}
				if err != nil {
					out[i].Problem = err.Error()
				}
			})
		}
	}
	wg.Wait()
	full := room == 0
	for i := range out {
		c := &out[i]
		if c.Problem == "" && full {
			c.Problem = "Le serveur de destination n'accepte plus de base : augmente sa limite sur le panel."
		}
		c.Checked = slices.Contains(posted["database"], c.Name)
		if posted == nil && c.Problem == "" && room != 0 {
			c.Checked = true
			room--
		}
	}
	return out
}

// refusedDatabase says what is wrong with the databases a person ticked.
func (p setupPlan) refusedDatabase(room int) string {
	n := 0
	for _, d := range p.Databases {
		if d.Checked && d.Problem != "" {
			return fmt.Sprintf("La base %s ne peut pas être copiée : décoche-la, ou corrige ce qui l'empêche.", d.Name)
		}
		if d.Checked {
			n++
		}
	}
	if room >= 0 && n > room {
		return fmt.Sprintf("Le serveur de destination accepte encore %d base(s) : décoches-en, ou augmente sa limite sur le panel.", room)
	}
	return ""
}

func (m *moving) maker() (core.DatabaseMaker, error) {
	to, ok := m.dst.(core.DatabaseMaker)
	if !ok {
		return nil, errors.New("Cairn ne sait pas créer de base de données sur ce serveur")
	}
	return to, nil
}

// leftDatabases replaces what was told of the databases.
func (m *moving) leftDatabases(list []transfer.Left) {
	about := func(l store.TransferLeft) bool {
		return slices.ContainsFunc(m.t.Databases, func(n string) bool { return l.Name == n || strings.HasPrefix(l.Name, n+" : ") })
	}
	m.t.Left = slices.DeleteFunc(m.t.Left, about)
	for _, l := range list {
		m.t.Left = append(m.t.Left, store.TransferLeft(l))
	}
}

func (m *moving) copyDatabases(ctx context.Context, p *jobs.Progress) error {
	from, ok := m.src.(core.DatabaseSource)
	if !ok {
		return errors.New("Cairn ne sait pas lire les bases de données du serveur de départ")
	}
	to, err := m.maker()
	if err != nil {
		return err
	}
	u, err := m.undo()
	if err != nil {
		return err
	}
	left, err := transfer.CopyDatabases(ctx, from, to, m.s.copier(m.limit), m.t.Databases, &u, func() error { return m.keepUndo(ctx, u) },
		func(done, total int64) { p.Set(int(done), int(total)) })
	if err != nil {
		return err
	}
	rep := m.report()
	rep.Copied = nil
	var rows int64
	for _, d := range u.Databases {
		rep.Copied = append(rep.Copied, store.TransferDatabase{From: d.From, To: d.To, Host: d.Host, Tables: d.Tables, Rows: int(d.Rows)})
		rows += d.Rows
	}
	m.leftDatabases(left)
	p.Note(fmt.Sprintf("%d base(s) copiée(s), %d ligne(s) identique(s), %d chose(s) à refaire à la main", len(rep.Copied), rows, len(left)))
	return m.save(ctx)
}

func (m *moving) dropDatabases(ctx context.Context, p *jobs.Progress) error {
	u, err := m.undo()
	if err != nil {
		return err
	}
	n := len(u.Databases)
	if n == 0 {
		p.Note("Rien n'avait été copié")
		m.leftDatabases(nil)
		return m.save(ctx)
	}
	to, err := m.maker()
	if err != nil {
		return err
	}
	left, err := transfer.DropDatabases(ctx, to, &u, func() error { return m.keepUndo(ctx, u) })
	if err != nil {
		return err
	}
	m.leftDatabases(left)
	p.Note(fmt.Sprintf("%d base(s) supprimée(s)", n-len(left)))
	return m.save(ctx)
}
