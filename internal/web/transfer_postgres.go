package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// A PostgreSQL database copied with a server. No panel makes them: a person
// says where it is, and gives an empty one to fill.

const postgresLeft = "PostgreSQL "

// postgresForm is what to show again: never a password.
type postgresForm struct {
	Able     bool
	Asked    string // the name of the one a customer described
	From, To string
}

func askedPostgres(o transfer.Outside) postgresForm {
	d := postgresForm{Able: true}
	if o.Postgres != nil {
		d.Asked = o.Postgres.From.Name
	}
	return d
}

// typed keeps the addresses, unless a password was written in one.
func (d postgresForm) typed(f url.Values) postgresForm {
	d.Able = true
	clean := func(a string) string {
		if u, err := url.Parse(a); err != nil {
			return ""
		} else if _, secret := u.User.Password(); secret {
			return ""
		}
		return a
	}
	d.From, d.To = clean(f.Get("pg_from")), clean(f.Get("pg_to"))
	return d
}

// postgresCopy reads and tries what a person typed: nil without anything to
// copy. from is the one a customer described. public: its address is not ours.
func (s *Server) postgresCopy(ctx context.Context, f url.Values, from *core.Database, public bool) (*transfer.PostgresCopy, error) {
	a, b := strings.TrimSpace(f.Get("pg_from")), strings.TrimSpace(f.Get("pg_to"))
	if b == "" && (a == "" || from != nil) {
		return nil, nil
	}
	var c transfer.PostgresCopy
	var err error
	if from != nil {
		c.From = *from
	} else if c.From, err = transfer.ParsePostgres(a, f.Get("pg_from_password")); err != nil {
		return nil, err
	}
	if c.To, err = transfer.ParsePostgres(b, f.Get("pg_to_password")); err != nil {
		return nil, err
	}
	c.From.Public = public
	if strings.EqualFold(c.From.Host, c.To.Host) && c.From.Port == c.To.Port && c.From.Name == c.To.Name {
		return nil, errors.New("Les deux adresses PostgreSQL sont celles de la même base.")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*databaseTry)
	defer cancel()
	by := s.copier(transfer.NewLimiter(0))
	if err := by.Try(ctx, c.From); err != nil {
		return nil, fmt.Errorf("Base PostgreSQL de départ : %w", err)
	}
	empty, err := by.Empty(ctx, c.To)
	if err != nil {
		return nil, fmt.Errorf("Base PostgreSQL d'arrivée : %w", err)
	}
	if !empty {
		return nil, errors.New("La base PostgreSQL d'arrivée n'est pas vide : donne une base neuve. Rien n'a été fait.")
	}
	return &c, nil
}

func postgresOf(c *transfer.PostgresCopy) *store.TransferPostgres {
	if c == nil {
		return nil
	}
	return &store.TransferPostgres{TransferDatabase: store.TransferDatabase{From: c.From.Name, To: c.To.Name, Host: net.JoinHostPort(c.To.Host, strconv.Itoa(c.To.Port))}}
}

// leftPostgres replaces what was told of it.
func (m *moving) leftPostgres(list ...store.TransferLeft) {
	m.t.Left = slices.DeleteFunc(m.t.Left, func(l store.TransferLeft) bool { return strings.HasPrefix(l.Name, postgresLeft) })
	for _, l := range list {
		l.Name = postgresLeft + l.Name
		m.t.Left = append(m.t.Left, l)
	}
}

// copyPostgres fills the target in one go: cut, it is still empty. One that
// cannot be copied is told, and does not stop the files.
func (m *moving) copyPostgres(ctx context.Context, p *jobs.Progress) error {
	if pg := m.t.Postgres; !pg.Done {
		why, err := m.fillPostgres(ctx, p)
		if err != nil {
			return err
		}
		if why != "" {
			m.leftPostgres(store.TransferLeft{Name: pg.From, Why: why})
			p.Note("Base non copiée, à refaire à la main")
			return m.save(ctx)
		}
	}
	pg, rep := m.t.Postgres, m.report() // as they were saved
	if !slices.Contains(rep.Copied, pg.TransferDatabase) {
		rep.Copied = append(rep.Copied, pg.TransferDatabase)
	}
	p.Note(fmt.Sprintf("%d table(s), %d ligne(s) identique(s)", pg.Tables, pg.Rows))
	return m.save(ctx)
}

func (m *moving) fillPostgres(ctx context.Context, p *jobs.Progress) (why string, err error) {
	o, err := m.s.openAccess(m.t)
	if err != nil {
		return "", err
	}
	if o.Postgres == nil {
		return "", errors.New("l'accès à la base PostgreSQL n'est plus là")
	}
	pg, by := m.t.Postgres, m.s.copier(m.limit)
	empty, err := by.Empty(ctx, o.Postgres.To)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case err != nil:
		return "base d'arrivée : " + err.Error(), nil
	case !empty && pg.Started:
		return "la base d'arrivée n'est plus vide : la copie coupée était peut-être finie. Regarde-la, ou vide-la et recommence", nil
	case !empty:
		return "la base de destination n'est pas vide", nil
	}
	pg.Started = true
	if err := m.save(ctx); err != nil {
		return "", err
	}
	pg = m.t.Postgres // as it was saved
	res, err := by.Copy(ctx, o.Postgres.From, o.Postgres.To, func(done, total int64) { p.Set(int(done), int(total)) })
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "base non copiée : " + err.Error(), nil
	}
	pg.Done, pg.Tables, pg.Rows = true, res.Tables, int(res.Rows)
	var left []store.TransferLeft
	for _, l := range res.Left {
		left = append(left, store.TransferLeft{Name: pg.From + " : " + l.Name, Why: l.Why})
	}
	m.leftPostgres(left...)
	return "", nil
}

// keptPostgres: Cairn did not make the target, and does not empty it.
func (m *moving) keptPostgres() {
	if pg := m.t.Postgres; pg != nil && pg.Started {
		m.leftPostgres(store.TransferLeft{Name: pg.To, Why: "la copie a pu remplir cette base, et Cairn ne vide pas une base qu'il n'a pas créée : fais-le toi-même si elle ne sert plus"})
	}
}
