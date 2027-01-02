package transfer

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/dbcopy"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// The databases a panel made for a server, copied row by row into new ones
// at the target. Those that were there are never touched.

// serverPrefix is what a panel puts before the name of a database.
var serverPrefix = regexp.MustCompile(`^s[0-9]+_`)

// notInName is what panels refuse in a name, and databaseNameMax its length.
var notInName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

const databaseNameMax = 48

// DatabaseName is the name a person gave, the same on both servers.
func DatabaseName(name string) string {
	name = notInName.ReplaceAllString(serverPrefix.ReplaceAllString(name, ""), "_")
	return name[:min(len(name), databaseNameMax)]
}

// MaxDatabases is how many a person can describe for one import.
const MaxDatabases = 3

// Addresses ParseDatabase and ParsePostgres do not take.
var (
	ErrDatabaseAddress = errors.New("Donne l'adresse d'une base sous la forme mysql://compte@serveur:3306/base, et son mot de passe dans l'autre champ.")
	ErrPostgresAddress = errors.New("Donne l'adresse d'une base PostgreSQL sous la forme postgres://compte@serveur:5432/base, et son mot de passe dans l'autre champ.")
)

// ParseDatabase reads what a person says of a database that is elsewhere:
// mysql://account@server:3306/name. It reaches nothing.
func ParseDatabase(address, password string) (core.Database, error) {
	d, ok := parseDatabase(address, password, 3306, "mysql", "mariadb")
	if !ok {
		return core.Database{}, ErrDatabaseAddress
	}
	d.Remote, d.Public = "%", true
	return d, nil
}

// ParsePostgres does the same for PostgreSQL. Public is left to the caller:
// one of the two databases is ours.
func ParsePostgres(address, password string) (core.Database, error) {
	d, ok := parseDatabase(address, password, 5432, "postgres", "postgresql")
	if !ok {
		return core.Database{}, ErrPostgresAddress
	}
	d.Postgres = true
	return d, nil
}

func parseDatabase(address, password string, port int, schemes ...string) (core.Database, bool) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || len(address) > 500 || len(password) > 500 {
		return core.Database{}, false
	}
	_, inside := u.User.Password()
	d := core.Database{Name: strings.TrimPrefix(u.Path, "/"), Host: u.Hostname(), Port: port, User: u.User.Username(), Password: password}
	if p := u.Port(); p != "" {
		d.Port, err = strconv.Atoi(p)
	}
	return d, err == nil && !inside && slices.Contains(schemes, strings.ToLower(u.Scheme)) && d.Host != "" && d.User != "" && d.Name != "" && !strings.ContainsAny(d.Name, "/\x00") &&
		password != "" && d.Port >= 1 && d.Port <= 65535 && u.RawQuery == ""
}

// PostgresCopy is a database to copy, and an empty one to fill: no panel makes
// them.
type PostgresCopy struct {
	From core.Database `json:"from"`
	To   core.Database `json:"to"`
}

// ParseDatabases reads the lines a person filled, in order. Two of the same
// name could not be told apart.
func ParseDatabases(addresses, passwords []string) ([]core.Database, error) {
	var out []core.Database
	for i, a := range addresses[:min(len(addresses), MaxDatabases)] {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		password := ""
		if i < len(passwords) {
			password = passwords[i]
		}
		d, err := ParseDatabase(a, password)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(out, func(x core.Database) bool { return x.Name == d.Name }) {
			return nil, ErrDatabaseTwice
		}
		out = append(out, d)
	}
	return out, nil
}

// ErrDatabaseTwice: one of them would be forgotten.
var ErrDatabaseTwice = errors.New("Deux bases à copier ont le même nom : fais-le en deux fois.")

// HasDatabase tells whether list has one of that name.
func HasDatabase(list []core.Database, name string) bool {
	return slices.ContainsFunc(list, func(d core.Database) bool { return DatabaseName(d.Name) == DatabaseName(name) })
}

// ErrNoPassword: the key may see the database, not enter it.
var ErrNoPassword = errors.New("la clé du panel ne donne pas le mot de passe de cette base")

// ErrPrivateDatabase: most hosters keep them for their own machines.
var ErrPrivateDatabase = errors.New("cette base n'a qu'une adresse privée : demande à l'autre hébergeur un accès depuis Internet, ou exporte-la chez lui")

type dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

// enter opens d by the way its address allows.
func enter[T any](ctx context.Context, l *Limiter, d core.Database, open func(context.Context, dbcopy.Access, dialFunc) (T, error)) (T, error) {
	var none T
	if d.Password == "" {
		return none, ErrNoPassword
	}
	dial := (&net.Dialer{}).DialContext
	switch {
	case d.Public:
		dial = httpx.PublicDialer(databaseDial).DialContext
	case d.Postgres: // typed by a person
		dial = httpx.Dialer(databaseDial).DialContext
	}
	private := false
	db, err := open(ctx, dbcopy.Access{Host: d.Host, Port: d.Port, Name: d.Name, User: d.User, Password: d.Password}, func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := dial(ctx, network, addr)
		private = private || errors.Is(err, httpx.ErrNotPublic)
		if err != nil || l.rate <= 0 {
			return c, err
		}
		return limitedConn{c, limited{c, context.Background(), l}}, nil
	})
	if private && err != nil {
		err = ErrPrivateDatabase
	}
	return db, err
}

func (l *Limiter) open(ctx context.Context, d core.Database) (*dbcopy.DB, error) {
	return enter(ctx, l, d, func(ctx context.Context, a dbcopy.Access, dial dialFunc) (*dbcopy.DB, error) {
		return dbcopy.Open(ctx, a, dial)
	})
}

func (l *Limiter) openPostgres(ctx context.Context, d core.Database) (*dbcopy.PG, error) {
	return enter(ctx, l, d, func(ctx context.Context, a dbcopy.Access, dial dialFunc) (*dbcopy.PG, error) {
		return dbcopy.OpenPostgres(ctx, a, dial)
	})
}

const databaseDial = 10 * time.Second

type limitedConn struct {
	net.Conn
	in limited
}

func (c limitedConn) Read(p []byte) (int, error) { return c.in.Read(p) }

// DatabaseCopier copies one database into another, which is empty, or into files.
type DatabaseCopier interface {
	// Try says why Cairn cannot enter d.
	Try(ctx context.Context, d core.Database) error
	// Empty tells whether d holds nothing yet.
	Empty(ctx context.Context, d core.Database) (bool, error)
	Copy(ctx context.Context, src, dst core.Database, progress func(done, total int64)) (dbcopy.Result, error)
	// Dump writes d as SQL. cut is called after each statement.
	Dump(ctx context.Context, d core.Database, w io.Writer, cut func() error, progress func(rows int64)) (dbcopy.Result, error)
}

func (l *Limiter) Try(ctx context.Context, d core.Database) error {
	if d.Postgres {
		db, err := l.openPostgres(ctx, d)
		if err == nil {
			db.Close()
		}
		return err
	}
	db, err := l.open(ctx, d)
	if err == nil {
		db.Close()
	}
	return err
}

func (l *Limiter) Empty(ctx context.Context, d core.Database) (bool, error) {
	if d.Postgres {
		db, err := NewLimiter(0).openPostgres(ctx, d)
		if err != nil {
			return false, err
		}
		defer db.Close()
		return db.Empty(ctx)
	}
	db, err := NewLimiter(0).open(ctx, d)
	if err != nil {
		return false, err
	}
	defer db.Close()
	return db.Empty(ctx)
}

func (l *Limiter) Copy(ctx context.Context, src, dst core.Database, progress func(done, total int64)) (dbcopy.Result, error) {
	if src.Postgres {
		from, err := l.openPostgres(ctx, src)
		if err != nil {
			return dbcopy.Result{}, err
		}
		defer from.Close()
		to, err := NewLimiter(0).openPostgres(ctx, dst)
		if err != nil {
			return dbcopy.Result{}, err
		}
		defer to.Close()
		return dbcopy.CopyPostgres(ctx, from, to, progress)
	}
	from, err := l.open(ctx, src)
	if err != nil {
		return dbcopy.Result{}, err
	}
	defer from.Close()
	// Only what is read counts: the same bytes would be paid twice.
	to, err := NewLimiter(0).open(ctx, dst)
	if err != nil {
		return dbcopy.Result{}, err
	}
	defer to.Close()
	return dbcopy.Copy(ctx, from, to, progress)
}

// MadeDatabase is one Cairn made at the target.
type MadeDatabase struct {
	From, To string // names
	ID       string
	Host     string // with its port
	// Ours: it was empty when Cairn entered it. A panel asked for a new
	// database gives, without a word, one of the same name that its server
	// already had, of another panel for example: that one is never deleted.
	Ours   bool
	Done   bool // it holds all the rows
	Tables int
	Rows   int64
	Left   []Left
}

// CopyDatabases makes and fills one database for each name of src in want.
// A database that cannot be copied is removed from the target and told in
// left: the others go on. An error means: run it again. u.Databases says what
// was made.
func CopyDatabases(ctx context.Context, src core.DatabaseSource, dst core.DatabaseMaker, by DatabaseCopier, want []string, u *Undo, save func() error, progress func(done, total int64)) (left []Left, err error) {
	have, err := src.Databases(ctx)
	if err != nil {
		return nil, err
	}
	var before int64
	for _, name := range want {
		var to core.Database
		if i := slices.IndexFunc(u.Databases, func(m MadeDatabase) bool { return m.From == name }); i >= 0 {
			if u.Databases[i].Done {
				left = append(left, u.Databases[i].Left...)
				continue
			}
			if u.Databases[i].Ours {
				err = dropDatabase(ctx, dst, u, i, save)
			} else {
				to, err = madeDatabase(ctx, dst, u.Databases[i].ID)
				u.Databases = slices.Delete(u.Databases, i, i+1)
			}
			if err != nil {
				return left, err
			}
		}
		i := slices.IndexFunc(have, func(d core.Database) bool { return d.Name == name })
		if i < 0 {
			left = append(left, Left{name, "n'existe plus au départ"})
			continue
		}
		if have[i].Public {
			// Often closed to us: known before anything is made.
			if err := by.Try(ctx, have[i]); ctx.Err() != nil {
				return left, ctx.Err()
			} else if err != nil {
				left = append(left, Left{name, "base non copiée : " + err.Error()})
				continue
			}
		}
		if to.ID == "" {
			to, err = patiently(ctx, func() (core.Database, error) { return dst.AddDatabase(ctx, DatabaseName(name), have[i].Remote) })
		}
		if why, ok := refused(err); ok {
			left = append(left, Left{name, "base non créée : " + why + " ; vérifie que le nom est libre et la limite de bases du serveur d'arrivée"})
			continue
		} else if err != nil {
			return left, err
		}
		u.Databases = append(u.Databases, MadeDatabase{From: name, To: to.Name, ID: to.ID, Host: net.JoinHostPort(to.Host, strconv.Itoa(to.Port))})
		if err := save(); err != nil {
			return left, err
		}
		made := len(u.Databases) - 1
		empty, err := by.Empty(ctx, to)
		if ctx.Err() != nil {
			return left, ctx.Err()
		}
		if err != nil || !empty {
			why := "une base " + to.Name + " existait déjà sur ce serveur MySQL, sans être sur le panel. Cairn n'y a pas touché ; ne la supprime sur le panel que si son contenu ne sert à rien"
			if err != nil {
				why = "base " + to.Name + " créée mais non copiée, supprime-la sur le panel : " + err.Error()
			}
			left = append(left, Left{name, why})
			u.Databases = slices.Delete(u.Databases, made, made+1)
			if err := save(); err != nil {
				return left, err
			}
			continue
		}
		u.Databases[made].Ours = true
		if err := save(); err != nil {
			return left, err
		}
		var now, all int64
		res, err := by.Copy(ctx, have[i], to, func(done, total int64) {
			now, all = done, total
			progress(before+now, before+all)
		})
		if ctx.Err() != nil {
			return left, ctx.Err()
		}
		if err != nil {
			left = append(left, Left{name, "base non copiée : " + err.Error()})
			if err := dropDatabase(ctx, dst, u, made, save); err != nil {
				return left, err
			}
			continue
		}
		before += now
		m := &u.Databases[made]
		m.Done, m.Tables, m.Rows = true, res.Tables, res.Rows
		for _, l := range res.Left {
			m.Left = append(m.Left, Left{name + " : " + l.Name, l.Why})
		}
		left = append(left, m.Left...)
		if err := save(); err != nil {
			return left, err
		}
	}
	return left, nil
}

// patiently waits when the panel wants it: Pterodactyl and Pelican make two
// databases, and two schedules, a minute for one server.
func patiently[T any](ctx context.Context, write func() (T, error)) (T, error) {
	for try := 1; ; try++ {
		x, err := write()
		var se *httpx.StatusError
		if err == nil || try == 15 || !errors.As(err, &se) || se.Code != http.StatusTooManyRequests {
			return x, err
		}
		select {
		case <-ctx.Done():
			return x, ctx.Err()
		case <-time.After(20 * time.Second):
		}
	}
}

// madeDatabase finds one again, to enter it. One that is gone has no ID.
func madeDatabase(ctx context.Context, dst core.DatabaseMaker, id string) (core.Database, error) {
	list, err := dst.Databases(ctx)
	if i := slices.IndexFunc(list, func(d core.Database) bool { return d.ID == id }); i >= 0 {
		return list[i], nil
	}
	return core.Database{}, err
}

func dropDatabase(ctx context.Context, dst core.DatabaseMaker, u *Undo, i int, save func() error) error {
	if err := dst.DeleteDatabase(ctx, u.Databases[i].ID); err != nil {
		return err
	}
	u.Databases = slices.Delete(u.Databases, i, i+1)
	return save()
}

// DropDatabases deletes those CopyDatabases made, as often as needed.
func DropDatabases(ctx context.Context, dst core.DatabaseMaker, u *Undo, save func() error) (left []Left, err error) {
	for i := len(u.Databases) - 1; i >= 0; i-- {
		name := u.Databases[i].From
		if !u.Databases[i].Ours {
			left = append(left, Left{name, "base " + u.Databases[i].To + " créée par la copie, coupée avant de savoir si elle était vide : regarde-la avant de la supprimer sur le panel"})
			continue
		}
		err := dropDatabase(ctx, dst, u, i, save)
		if why, ok := refused(err); ok {
			left = append(left, Left{name, "sa copie n'a pas pu être supprimée : " + why})
		} else if err != nil {
			return left, err
		}
	}
	return left, nil
}
