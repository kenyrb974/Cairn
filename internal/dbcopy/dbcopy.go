// Package dbcopy copies a MySQL or MariaDB database into an empty one, by the
// accounts a panel gives. The rows go through Cairn without touching its disk.
//
// It speaks to the servers itself rather than run mysqldump and mysql: the
// name of a table or a comment, written by the customer who owns the source,
// can carry orders for these programs, and they are not in the image of Cairn.
// A server only runs one statement at a time, and here each is built from
// quoted names and values, or is one the source itself gave as its definition.
package dbcopy

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log"
	"maps"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

const (
	maxObjects = 10_000
	batchBytes = 1 << 20 // of one INSERT
)

// Access is how to reach a database.
type Access struct {
	Host     string
	Port     int
	Name     string
	User     string
	Password string
}

// DB is an open database, on one connection.
type DB struct {
	name string
	pool *sql.DB
	conn *sql.Conn
	// collations it knows, read when it is filled, and what replaced the others.
	collations map[string]bool
	replaced   map[string]string
}

// Errors a person can act on. What a server answers never holds a password.
var (
	ErrUnreachable = errors.New("Cairn ne peut pas joindre le serveur de base de données : il doit être ouvert à l'adresse de la machine de Cairn")
	ErrRefused     = errors.New("le serveur de base de données refuse le compte : vérifie depuis quelles adresses il accepte les connexions")
	ErrNotEmpty    = errors.New("la base de destination n'est pas vide")
)

// Open connects. dial is nil for the usual way.
func Open(ctx context.Context, a Access, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*DB, error) {
	cfg := mysql.NewConfig()
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(a.Host, strconv.Itoa(a.Port))
	cfg.User, cfg.Passwd, cfg.DBName = a.User, a.Password, a.Name
	cfg.TLSConfig = "preferred" // panels do not say what certificate to expect
	cfg.Timeout = 10 * time.Second
	cfg.MaxAllowedPacket = 0 // what the server takes
	cfg.Logger = log.New(io.Discard, "", 0)
	if dial != nil {
		cfg.DialFunc = dial
	}
	c, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, errors.New("accès à la base de données invalide")
	}
	db := &DB{name: a.Name, pool: sql.OpenDB(c)}
	if db.conn, err = db.pool.Conn(ctx); err != nil {
		db.pool.Close()
		return nil, explain(err)
	}
	for _, q := range []string{"SET NAMES utf8mb4", "SET SESSION time_zone='+00:00'", "SET SESSION sql_mode='" + plainMode + "'"} {
		if err := db.exec(ctx, q); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

// plainMode keeps values as they are: a row numbered 0 stays 0.
const plainMode = "NO_AUTO_VALUE_ON_ZERO"

func explain(err error) error {
	var me *mysql.MySQLError
	var ne net.Error
	switch {
	case errors.As(err, &me) && slices.Contains([]uint16{1044, 1045, 1049, 1130, 1698}, me.Number):
		return ErrRefused
	case errors.As(err, &me):
		return err
	case errors.As(err, &ne), errors.Is(err, io.EOF):
		return ErrUnreachable
	}
	return err
}

func (d *DB) Close() {
	if d.conn != nil {
		d.conn.Close()
	}
	d.pool.Close()
}

func (d *DB) exec(ctx context.Context, q string) error {
	_, err := d.conn.ExecContext(ctx, q)
	return err
}

// table reads a small result as text, NULL as "".
func (d *DB) table(ctx context.Context, q string, args ...any) (rows [][]string, cols []string, err error) {
	r, err := d.conn.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer r.Close()
	if cols, err = r.Columns(); err != nil {
		return nil, nil, err
	}
	for r.Next() {
		if len(rows) > maxObjects {
			return nil, nil, fmt.Errorf("plus de %d objets dans la base", maxObjects)
		}
		cells := make([]sql.NullString, len(cols))
		to := make([]any, len(cols))
		for i := range cells {
			to[i] = &cells[i]
		}
		if err := r.Scan(to...); err != nil {
			return nil, nil, err
		}
		row := make([]string, len(cols))
		for i, c := range cells {
			row[i] = c.String
		}
		rows = append(rows, row)
	}
	return rows, cols, r.Err()
}

func (d *DB) names(ctx context.Context, q string) ([]string, error) {
	rows, _, err := d.table(ctx, q, d.name)
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r[0]
	}
	return out, err
}

func quoteName(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }

// Left is something that was not copied.
type Left struct{ Name, Why string }

// Result is what was copied, and found the same afterwards.
type Result struct {
	Tables int
	Rows   int64
	Others int // views, triggers, routines, events
	Left   []Left
}

// Empty tells whether it holds nothing: neither table nor view, routine or
// event.
func (d *DB) Empty(ctx context.Context) (bool, error) {
	for _, q := range []string{
		"SELECT table_name FROM information_schema.tables WHERE table_schema=? LIMIT 1",
		"SELECT routine_name FROM information_schema.routines WHERE routine_schema=? LIMIT 1",
		"SELECT event_name FROM information_schema.events WHERE event_schema=? LIMIT 1",
	} {
		if there, err := d.names(ctx, q); err != nil || len(there) > 0 {
			return false, err
		}
	}
	return true, nil
}

// Copy fills dst, which must be empty, then reads both again and compares
// every row. progress gets the rows done, of about how many.
func Copy(ctx context.Context, src, dst *DB, progress func(done, total int64)) (Result, error) {
	var res Result
	if empty, err := dst.Empty(ctx); err != nil {
		return res, err
	} else if !empty {
		return res, ErrNotEmpty
	}
	if err := src.freeze(ctx); err != nil {
		return res, err
	}
	defer src.unfreeze(ctx)
	for _, q := range []string{"SET SESSION foreign_key_checks=0", "SET SESSION unique_checks=0"} {
		if err := dst.exec(ctx, q); err != nil {
			return res, err
		}
	}

	if err := dst.readCollations(ctx); err != nil {
		return res, err
	}
	tables, views, total, err := src.list(ctx, &res)
	if err != nil {
		return res, err
	}
	var done int64
	step := func(n int64) {
		done += n
		if progress != nil {
			progress(done, max(total, done))
		}
	}
	for _, t := range tables {
		n, err := copyTable(ctx, src, dst, t, step)
		if err != nil {
			return res, fmt.Errorf("table %s : %w", t, err)
		}
		res.Tables++
		res.Rows += n
	}
	src.others(ctx, dst, views, &res)
	for _, old := range slices.Sorted(maps.Keys(dst.replaced)) {
		res.Left = append(res.Left, Left{"classement " + old, "inconnu à l'arrivée, remplacé par " + dst.replaced[old] + " : l'ordre de tri et la comparaison des textes peuvent un peu changer"})
	}
	return res, ctx.Err()
}

// freeze keeps what is read as it is now, whatever others write meanwhile.
func (d *DB) freeze(ctx context.Context) error {
	for _, q := range []string{"SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ", "START TRANSACTION WITH CONSISTENT SNAPSHOT"} {
		if err := d.exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) unfreeze(ctx context.Context) { _ = d.exec(context.WithoutCancel(ctx), "ROLLBACK") }

// list gives the tables, with about how many rows they hold together, and
// the views. What is neither is told in res.
func (d *DB) list(ctx context.Context, res *Result) (tables, views []string, total int64, err error) {
	list, _, err := d.table(ctx, "SELECT table_name, table_type, COALESCE(table_rows,0) FROM information_schema.tables WHERE table_schema=? ORDER BY table_name", d.name)
	for _, t := range list {
		switch t[1] {
		case "BASE TABLE", "SYSTEM VERSIONED":
			tables = append(tables, t[0])
			n, _ := strconv.ParseInt(t[2], 10, 64)
			total += n
		case "VIEW":
			views = append(views, t[0])
		default:
			res.Left = append(res.Left, Left{t[0], "type d'objet que Cairn ne copie pas"})
		}
	}
	return tables, views, total, err
}

func (d *DB) readCollations(ctx context.Context) error {
	r, _, err := d.table(ctx, "SHOW COLLATION")
	if err != nil {
		return err
	}
	d.collations, d.replaced = map[string]bool{}, map[string]string{}
	for _, c := range r {
		d.collations[strings.ToLower(c[0])] = true
	}
	return nil
}

// aCollation also takes what is quoted, to leave it alone: a comment may hold
// these words.
var aCollation = regexp.MustCompile("(?i)'(?:[^'\\\\]|\\\\.|'')*'|\"(?:[^\"\\\\]|\\\\.|\"\")*\"|`(?:[^`]|``)*`|\\bCOLLATE[ =]+([a-z0-9]+)_[a-z0-9_]+")

// collate gives a definition this server can read: MySQL and MariaDB, or two
// versions of one, do not have the same collations.
func (d *DB) collate(def string) string {
	return aCollation.ReplaceAllStringFunc(def, func(s string) string {
		charset := aCollation.FindStringSubmatch(s)[1]
		if charset == "" {
			return s
		}
		at := strings.LastIndexAny(s, " =") + 1
		old := strings.ToLower(s[at:])
		// MariaDB lists some without their character set.
		if d.collations[old] || d.collations[old[len(charset)+1:]] {
			return s
		}
		want := []string{"_unicode_ci", "_general_ci"}
		if strings.HasSuffix(old, "_bin") || strings.HasSuffix(old, "_cs") {
			want = []string{"_bin"} // what was different stays different
		}
		for _, w := range want {
			if w = strings.ToLower(charset) + w; d.collations[w] {
				d.replaced[old] = w
				return s[:at] + w
			}
		}
		return s // the server says what it does not know
	})
}

// columns lists what can be written: a computed column is not.
func (d *DB) columns(ctx context.Context, table string) ([]string, error) {
	rows, _, err := d.table(ctx, "SELECT column_name, extra FROM information_schema.columns WHERE table_schema=? AND table_name=? ORDER BY ordinal_position", d.name, table)
	var out []string
	for _, r := range rows {
		extra := strings.ToUpper(r[1])
		if strings.Contains(extra, "VIRTUAL") || strings.Contains(extra, "STORED") || strings.Contains(extra, "PERSISTENT") {
			continue
		}
		out = append(out, quoteName(r[0]))
	}
	if err == nil && len(out) == 0 {
		err = errors.New("aucune colonne lisible")
	}
	return out, err
}

func copyTable(ctx context.Context, src, dst *DB, table string, step func(int64)) (int64, error) {
	def, _, err := src.table(ctx, "SHOW CREATE TABLE "+quoteName(table))
	if err != nil || len(def) != 1 || len(def[0]) < 2 {
		return 0, errors.Join(errors.New("définition illisible"), err)
	}
	if err := dst.exec(ctx, dst.collate(def[0][1])); err != nil {
		return 0, err
	}
	if err := dst.exec(ctx, "START TRANSACTION"); err != nil {
		return 0, err
	}
	want, read, err := src.inserts(ctx, table, func(batch []byte, n int64) error {
		if err := dst.exec(ctx, string(batch)); err != nil {
			return err
		}
		step(n)
		return nil
	})
	if err != nil {
		_ = dst.exec(context.WithoutCancel(ctx), "ROLLBACK")
		return 0, err
	}
	if err := dst.exec(ctx, "COMMIT"); err != nil {
		return 0, err
	}
	got, err := dst.rows(ctx, read, nil)
	if err != nil {
		return 0, err
	}
	if got != want {
		return 0, fmt.Errorf("%d ligne(s) au départ et %d à l'arrivée, ou des valeurs différentes", want.rows, got.rows)
	}
	return want.rows, nil
}

// inserts gives the rows of a table as INSERT statements of n rows each, and
// the query that reads them.
func (d *DB) inserts(ctx context.Context, table string, each func(statement []byte, n int64) error) (print, string, error) {
	cols, err := d.columns(ctx, table)
	if err != nil {
		return print{}, "", err
	}
	names := strings.Join(cols, ",")
	read := "SELECT " + names + " FROM " + quoteName(table)
	head := "INSERT INTO " + quoteName(table) + " (" + names + ") VALUES "
	batch := make([]byte, 0, batchBytes+4096)
	pending := int64(0)
	flush := func() error {
		if pending == 0 {
			return nil
		}
		if err := each(batch, pending); err != nil {
			return err
		}
		batch, pending = batch[:0], 0
		return nil
	}
	seen, err := d.rows(ctx, read, func(kinds []kind, row []sql.RawBytes) error {
		size := len(head)
		for _, v := range row {
			size += 2*len(v) + 4
		}
		if pending > 0 && len(batch)+size > batchBytes {
			if err := flush(); err != nil {
				return err
			}
		}
		if pending == 0 {
			batch = append(batch, head...)
		} else {
			batch = append(batch, ',')
		}
		batch = append(batch, '(')
		for i, v := range row {
			if i > 0 {
				batch = append(batch, ',')
			}
			batch = literal(batch, kinds[i], v)
		}
		batch = append(batch, ')')
		pending++
		return nil
	})
	if err == nil {
		err = flush()
	}
	return seen, read, err
}

// print is the same for the same rows, in any order.
type print struct {
	rows int64
	sum  [4]uint64
}

func (p *print) add(h hash.Hash) {
	var b [sha256.Size]byte
	h.Sum(b[:0])
	for i := range p.sum {
		p.sum[i] += binary.LittleEndian.Uint64(b[8*i:])
	}
	p.rows++
}

func (d *DB) rows(ctx context.Context, q string, each func(kinds []kind, row []sql.RawBytes) error) (print, error) {
	var out print
	r, err := d.conn.QueryContext(ctx, q)
	if err != nil {
		return out, err
	}
	defer r.Close()
	types, err := r.ColumnTypes()
	if err != nil {
		return out, err
	}
	kinds, row, to := make([]kind, len(types)), make([]sql.RawBytes, len(types)), make([]any, len(types))
	for i, t := range types {
		kinds[i], to[i] = kindOf(t.DatabaseTypeName()), &row[i]
	}
	h := sha256.New()
	var n [9]byte
	for r.Next() {
		if err := r.Scan(to...); err != nil {
			return out, err
		}
		h.Reset()
		for _, v := range row {
			n[0] = 0
			if v == nil {
				n[0] = 1
			}
			binary.LittleEndian.PutUint64(n[1:], uint64(len(v)))
			h.Write(n[:])
			h.Write(v)
		}
		out.add(h)
		if each != nil {
			if err := each(kinds, row); err != nil {
				return out, err
			}
		}
	}
	return out, r.Err()
}

type kind int

const (
	raw kind = iota // bytes without a language: written in hexadecimal
	number
	text
)

func kindOf(typeName string) kind {
	switch t := strings.TrimPrefix(typeName, "UNSIGNED "); t {
	case "TINYINT", "SMALLINT", "MEDIUMINT", "INT", "BIGINT", "DECIMAL", "FLOAT", "DOUBLE", "YEAR":
		return number
	case "CHAR", "VARCHAR", "TINYTEXT", "TEXT", "MEDIUMTEXT", "LONGTEXT", "DATE", "TIME", "DATETIME", "TIMESTAMP", "ENUM", "SET", "JSON":
		return text
	}
	return raw
}

var numeric = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE][-+]?[0-9]+)?$`)

func literal(b []byte, k kind, v sql.RawBytes) []byte {
	switch {
	case v == nil:
		return append(b, "NULL"...)
	case k == number && numeric.Match(v): // the source is not trusted to send a number
		return append(b, v...)
	case k == raw && len(v) > 0:
		return hex.AppendEncode(append(b, "0x"...), v)
	}
	b = append(b, '\'')
	for _, c := range v {
		switch c {
		case 0:
			b = append(b, '\\', '0')
		case '\n': // the program that reads a file may change the ends of lines
			b = append(b, '\\', 'n')
		case '\r':
			b = append(b, '\\', 'r')
		case '\'', '\\':
			b = append(b, '\\', c)
		default:
			b = append(b, c)
		}
	}
	return append(b, '\'')
}

// definer is the account that made an object. The new one is made by the
// account of the new database.
var definer = regexp.MustCompile("^(CREATE (?:OR REPLACE )?(?:ALGORITHM=[A-Z]+ )?)DEFINER=(?:`(?:[^`]|``)*`|[^ @]+)@(?:`(?:[^`]|``)*`|[^ ]+) ")

// object is what is not a table.
type object struct{ kind, name string }

func (o object) label() string { return strings.ToLower(o.kind) + " " + o.name }

// objects lists them in the order to make them.
func (d *DB) objects(ctx context.Context, views []string, res *Result) (list []object) {
	add := func(kind string, names []string, err error) {
		if err != nil {
			res.Left = append(res.Left, Left{kind, short(err)})
		}
		for _, n := range names {
			list = append(list, object{kind, n})
		}
	}
	for _, k := range []string{"FUNCTION", "PROCEDURE"} {
		names, err := d.names(ctx, "SELECT routine_name FROM information_schema.routines WHERE routine_schema=? AND routine_type='"+k+"' ORDER BY routine_name")
		add(k, names, err)
	}
	add("VIEW", views, nil)
	names, err := d.names(ctx, "SELECT trigger_name FROM information_schema.triggers WHERE trigger_schema=? ORDER BY action_order, trigger_name")
	add("TRIGGER", names, err)
	names, err = d.names(ctx, "SELECT event_name FROM information_schema.events WHERE event_schema=? ORDER BY event_name")
	add("EVENT", names, err)
	return list
}

// others copies what is not a table. One that is refused is told, and does
// not stop a copy whose rows are good.
func (d *DB) others(ctx context.Context, dst *DB, views []string, res *Result) {
	list := d.objects(ctx, views, res)
	// A view may need another one: tried again as long as some pass.
	for again := true; again && len(list) > 0; {
		again = false
		var later []object
		var why []error
		for _, o := range list {
			if err := d.other(ctx, dst, o); err != nil {
				later, why = append(later, o), append(why, err)
				continue
			}
			again = true
			res.Others++
		}
		if list = later; !again {
			for i, o := range later {
				res.Left = append(res.Left, Left{o.label(), short(why[i])})
			}
		}
	}
}

func (d *DB) other(ctx context.Context, dst *DB, o object) error {
	def, mode, err := d.definition(ctx, o)
	if err != nil {
		return err
	}
	if err := dst.exec(ctx, "SET SESSION sql_mode="+string(literal(nil, text, []byte(mode)))); err != nil {
		return err
	}
	defer dst.exec(context.WithoutCancel(ctx), "SET SESSION sql_mode='"+plainMode+"'")
	return dst.exec(ctx, dst.collate(def))
}

// definition makes o in another database, under this sql_mode.
func (d *DB) definition(ctx context.Context, o object) (def, mode string, err error) {
	rows, cols, err := d.table(ctx, "SHOW CREATE "+o.kind+" "+quoteName(o.name))
	if err != nil {
		return "", "", err
	}
	if len(rows) != 1 {
		return "", "", errors.New("définition illisible")
	}
	mode = plainMode
	for i, c := range cols {
		switch c = strings.ToLower(c); {
		case c == "sql_mode":
			mode = rows[0][i]
		case strings.HasPrefix(c, "create ") || c == "sql original statement":
			def = rows[0][i]
		}
	}
	if def == "" {
		return "", "", errors.New("définition cachée à ce compte")
	}
	def = definer.ReplaceAllString(def, "$1")
	if o.kind == "VIEW" {
		def = strings.ReplaceAll(def, quoteName(d.name)+".", "")
	}
	return def, mode, nil
}

func short(err error) string {
	r := []rune(err.Error())
	return string(r[:min(len(r), 200)])
}
