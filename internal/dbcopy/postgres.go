package dbcopy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// The same for PostgreSQL. No panel makes such a database: a person gives an
// empty one, which is filled in a single transaction, so that a copy that
// fails leaves it empty.
//
// pg_dump is not used either: it refuses a server newer than itself, and what
// it writes is a program. Each definition comes from the functions PostgreSQL
// has for it, and is run alone.

// PG is an open PostgreSQL database, on one connection.
type PG struct{ conn *pgconn.PgConn }

// ErrTooStrong: what a source gives as a definition could then leave the
// database.
var ErrTooStrong = errors.New("le compte de la base d'arrivée a trop de droits sur son serveur : donne le compte propriétaire de cette base, pas celui de l'administrateur")

// ErrOldPostgres: older ones do not write their values the same way.
var ErrOldPostgres = errors.New("Cairn copie les bases à partir de PostgreSQL 12")

// pgOptions make both sides write a value the same way, and name everything
// in full.
var pgOptions = map[string]string{
	"search_path": "", "client_encoding": "UTF8", "TimeZone": "UTC", "DateStyle": "ISO, YMD", "IntervalStyle": "postgres", "extra_float_digits": "1", "bytea_output": "hex",
	"lc_monetary": "C", "statement_timeout": "0", "lock_timeout": "0", "idle_in_transaction_session_timeout": "0", "check_function_bodies": "off", "row_security": "off",
}

// OpenPostgres connects. dial is nil for the usual way.
func OpenPostgres(ctx context.Context, a Access, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*PG, error) {
	u := url.URL{Scheme: "postgres", User: url.UserPassword(a.User, a.Password), Host: net.JoinHostPort(a.Host, strconv.Itoa(a.Port)), Path: "/" + a.Name, RawQuery: "sslmode=prefer&connect_timeout=10"}
	cfg, err := pgconn.ParseConfig(u.String())
	if err != nil {
		return nil, errors.New("accès à la base de données invalide") // the error would show it
	}
	cfg.RuntimeParams = map[string]string{"application_name": "cairn"}
	if dial != nil {
		cfg.DialFunc = dial
	}
	conn, err := pgconn.ConnectConfig(ctx, cfg)
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && slices.Contains([]string{"28P01", "28000", "3D000", "42501"}, pe.Code) {
			return nil, ErrRefused
		}
		return nil, ErrUnreachable
	}
	d := &PG{conn}
	for k, v := range pgOptions {
		if _, err := d.table(ctx, "SELECT pg_catalog.set_config($1, $2, false)", k, v); err != nil {
			d.Close()
			return nil, err
		}
	}
	rows, err := d.table(ctx, "SELECT current_setting('server_version_num')::int >= 120000")
	if err == nil && rows[0][0] != "t" {
		err = ErrOldPostgres
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func (d *PG) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	d.conn.Close(ctx)
}

// table runs one statement, never several, and reads a small result as text,
// NULL as "".
func (d *PG) table(ctx context.Context, q string, args ...string) ([][]string, error) {
	params := make([][]byte, len(args))
	for i, a := range args {
		params[i] = []byte(a)
	}
	r := d.conn.ExecParams(ctx, q, params, nil, nil, nil)
	var out [][]string
	for r.NextRow() {
		if len(out) > maxObjects {
			_, _ = r.Close()
			return nil, fmt.Errorf("plus de %d objets dans la base", maxObjects)
		}
		row := make([]string, len(r.Values()))
		for i, v := range r.Values() {
			row[i] = string(v)
		}
		out = append(out, row)
	}
	_, err := r.Close()
	return out, pgError(err)
}

func (d *PG) exec(ctx context.Context, q string) error {
	_, err := d.table(ctx, q)
	return err
}

// pgError keeps what the server says, without the values of a row.
func pgError(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return errors.New(pe.Message + " (" + pe.Code + ")")
	}
	return err
}

func quotePG(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

const (
	ours = `n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'`
	// A %s is the catalogue: what an extension brought comes back with it.
	alone = `NOT EXISTS (SELECT 1 FROM pg_depend e WHERE e.classid='%s'::regclass AND e.objid=o.oid AND e.deptype='e')`
	// ownType leaves out the types of tables and arrays.
	ownType = `(o.typtype IN ('e','d','r') OR o.typtype='c' AND (SELECT relkind FROM pg_class WHERE oid=o.typrelid)='c')`
)

func own(catalogue string) string { return ours + " AND " + fmt.Sprintf(alone, catalogue) }

// Empty tells whether it holds nothing. Only a target is asked.
func (d *PG) Empty(ctx context.Context) (bool, error) {
	strong, err := d.table(ctx, `SELECT 1 FROM pg_roles WHERE rolname=current_user AND rolsuper
		UNION ALL SELECT 1 FROM pg_roles r WHERE r.rolname IN ('pg_execute_server_program','pg_write_server_files','pg_read_server_files') AND pg_has_role(current_user, r.oid, 'MEMBER')`)
	if err != nil {
		return false, err
	}
	if len(strong) > 0 {
		return false, ErrTooStrong
	}
	there, err := d.table(ctx, `SELECT 1 FROM pg_class o JOIN pg_namespace n ON n.oid=o.relnamespace WHERE `+own("pg_class")+`
		UNION ALL SELECT 1 FROM pg_proc o JOIN pg_namespace n ON n.oid=o.pronamespace WHERE `+own("pg_proc")+`
		UNION ALL SELECT 1 FROM pg_type o JOIN pg_namespace n ON n.oid=o.typnamespace WHERE `+own("pg_type")+` AND `+ownType+` LIMIT 1`)
	return len(there) == 0, err
}

// pgObject is something to make. table: without it, the copy is worth nothing.
type pgObject struct {
	name, def string
	table     bool
}

// make tries each one, again as long as some pass: one may need another. It
// gives those that are refused, and why.
func (d *PG) make(ctx context.Context, list []pgObject) (left []pgObject, why []error, done int, err error) {
	for again := true; again && len(list) > 0; {
		again, left, why = false, nil, nil
		for _, o := range list {
			if err := d.exec(ctx, "SAVEPOINT cairn"); err != nil {
				return nil, nil, done, err
			}
			if bad := d.exec(ctx, o.def); bad != nil {
				if err := d.exec(ctx, "ROLLBACK TO SAVEPOINT cairn"); err != nil {
					return nil, nil, done, err
				}
				left, why = append(left, o), append(why, bad)
				continue
			}
			if err := d.exec(ctx, "RELEASE SAVEPOINT cairn"); err != nil {
				return nil, nil, done, err
			}
			again = true
			done++
		}
		list = left
	}
	return left, why, done, nil
}

type pgTable struct {
	name    string // quoted, with its schema
	columns []string
	about   int64
}

// CopyPostgres fills dst, which must be empty, then reads both again and
// compares every row.
func CopyPostgres(ctx context.Context, src, dst *PG, progress func(done, total int64)) (res Result, err error) {
	if empty, err := dst.Empty(ctx); err != nil {
		return res, err
	} else if !empty {
		return res, ErrNotEmpty
	}
	if err := src.exec(ctx, "START TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY"); err != nil {
		return res, err
	}
	defer src.exec(context.WithoutCancel(ctx), "ROLLBACK")
	if err := dst.exec(ctx, "START TRANSACTION"); err != nil {
		return res, err
	}
	defer func() {
		if err != nil {
			_ = dst.exec(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	refused := func(list []pgObject, why []error) {
		for i, o := range list {
			res.Left = append(res.Left, Left{o.name, short(why[i])})
		}
	}
	// other makes what a good copy of the rows can do without.
	other := func(list []pgObject, err error) error {
		if err != nil {
			return err
		}
		left, why, n, err := dst.make(ctx, list)
		refused(left, why)
		res.Others += n
		return err
	}

	if bad, err := src.table(ctx, `SELECT n.nspname || '.' || o.relname FROM pg_class o JOIN pg_namespace n ON n.oid=o.relnamespace
		WHERE `+own("pg_class")+` AND (o.relkind='p' OR EXISTS (SELECT 1 FROM pg_inherits i WHERE i.inhrelid=o.oid)) LIMIT 1`); err != nil {
		return res, err
	} else if len(bad) > 0 {
		return res, fmt.Errorf("la table %s est découpée en partitions ou hérite d'une autre : Cairn ne sait pas encore la copier", bad[0][0])
	}
	schemas, err := src.table(ctx, `SELECT n.nspname FROM pg_namespace n WHERE `+ours+` AND NOT EXISTS (SELECT 1 FROM pg_depend e WHERE e.classid='pg_namespace'::regclass AND e.objid=n.oid AND e.deptype='e') ORDER BY 1`)
	if err != nil {
		return res, err
	}
	for _, s := range schemas {
		if err := dst.exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+quotePG(s[0])); err != nil {
			return res, fmt.Errorf("schéma %s : %w", s[0], err)
		}
	}
	extensions, err := src.objects(ctx, "extension ", `SELECT o.extname, format('CREATE EXTENSION IF NOT EXISTS %I SCHEMA %I', o.extname, n.nspname) FROM pg_extension o JOIN pg_namespace n ON n.oid=o.extnamespace WHERE o.extname<>'plpgsql' ORDER BY 1`)
	if err := other(extensions, err); err != nil {
		return res, err
	}

	first, err := src.beforeRows(ctx)
	if err != nil {
		return res, err
	}
	tables, made, err := src.tables(ctx)
	if err != nil {
		return res, err
	}
	later, why, n, err := dst.make(ctx, append(first, made...))
	if err != nil {
		return res, err
	}
	res.Others += n - len(made)
	for i, o := range later {
		if o.table {
			return res, fmt.Errorf("%s : %w", o.name, why[i])
		}
	}

	var total, done int64
	for _, t := range tables {
		total += t.about
	}
	for _, t := range tables {
		n, err := copyPG(ctx, src, dst, t, func(n int64) {
			done += n
			if progress != nil {
				progress(done, max(total, done))
			}
		})
		if err != nil {
			return res, fmt.Errorf("table %s : %w", t.name, err)
		}
		res.Tables++
		res.Rows += n
	}
	if err := src.numbers(ctx, dst); err != nil {
		return res, err
	}

	// Keys and indexes come once the rows are there, much faster. One that is
	// refused means that the rows are not what they were.
	for _, q := range []string{pgKeys, pgIndexes("r"), pgForeign} {
		list, err := src.objects(ctx, "", q)
		if err != nil {
			return res, err
		}
		for _, o := range list {
			if err := dst.exec(ctx, o.def); err != nil {
				return res, fmt.Errorf("%s : %w", o.name, err)
			}
		}
	}
	views, err := src.objects(ctx, "vue ", `SELECT o.oid::regclass::text, format('CREATE %s %s AS %s', CASE o.relkind WHEN 'm' THEN 'MATERIALIZED VIEW' ELSE 'VIEW' END, o.oid::regclass, pg_get_viewdef(o.oid))
		FROM pg_class o JOIN pg_namespace n ON n.oid=o.relnamespace WHERE `+own("pg_class")+` AND o.relkind IN ('v','m') ORDER BY o.oid`)
	if err := other(append(later, views...), err); err != nil {
		return res, err
	}
	for _, q := range []string{pgIndexes("m"), pgTriggers} {
		list, err := src.objects(ctx, "", q)
		if err := other(list, err); err != nil {
			return res, err
		}
	}
	missed, err := src.table(ctx, pgMissed)
	if err != nil {
		return res, err
	}
	for _, m := range missed {
		res.Left = append(res.Left, Left{m[0], "à refaire à la main : Cairn ne copie pas ce type d'objet"})
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	return res, dst.exec(ctx, "COMMIT")
}

// objects reads names and definitions.
func (d *PG) objects(ctx context.Context, kind, q string) ([]pgObject, error) {
	rows, err := d.table(ctx, q)
	var out []pgObject
	for _, r := range rows {
		out = append(out, pgObject{name: kind + r[0], def: r[1]})
	}
	return out, err
}

const sequenceOptions = `format('AS %s START WITH %s INCREMENT BY %s MINVALUE %s MAXVALUE %s CACHE %s %s', format_type(s.seqtypid, NULL), s.seqstart, s.seqincrement, s.seqmin, s.seqmax, s.seqcache, CASE WHEN s.seqcycle THEN 'CYCLE' ELSE 'NO CYCLE' END)`

// beforeRows gives the types, sequences and functions a table may need.
func (d *PG) beforeRows(ctx context.Context) ([]pgObject, error) {
	var out []pgObject
	for _, q := range [][2]string{
		{"type ", `SELECT o.oid::regtype::text, format('CREATE TYPE %s AS ENUM (%s)', o.oid::regtype, (SELECT string_agg(quote_literal(enumlabel), ',' ORDER BY enumsortorder) FROM pg_enum WHERE enumtypid=o.oid))
			FROM pg_type o JOIN pg_namespace n ON n.oid=o.typnamespace WHERE o.typtype='e' AND ` + own("pg_type")},
		{"type ", `SELECT o.oid::regtype::text, format('CREATE TYPE %s AS (%s)', o.oid::regtype, (SELECT string_agg(format('%I %s', attname, format_type(atttypid, atttypmod)), ',' ORDER BY attnum) FROM pg_attribute WHERE attrelid=o.typrelid AND attnum>0 AND NOT attisdropped))
			FROM pg_type o JOIN pg_namespace n ON n.oid=o.typnamespace WHERE o.typtype='c' AND ` + ownType + ` AND ` + own("pg_type")},
		{"domaine ", `SELECT o.oid::regtype::text, format('CREATE DOMAIN %s AS %s%s%s %s', o.oid::regtype, format_type(o.typbasetype, o.typtypmod), ' DEFAULT ' || o.typdefault, CASE WHEN o.typnotnull THEN ' NOT NULL' END,
			(SELECT string_agg(format('CONSTRAINT %I %s', conname, pg_get_constraintdef(oid)), ' ' ORDER BY conname) FROM pg_constraint WHERE contypid=o.oid AND contype='c'))
			FROM pg_type o JOIN pg_namespace n ON n.oid=o.typnamespace WHERE o.typtype='d' AND ` + own("pg_type")},
		// Those of an identity column come with it.
		{"séquence ", `SELECT o.oid::regclass::text, format('CREATE SEQUENCE %s ', o.oid::regclass) || ` + sequenceOptions + `
			FROM pg_sequence s JOIN pg_class o ON o.oid=s.seqrelid JOIN pg_namespace n ON n.oid=o.relnamespace
			WHERE NOT EXISTS (SELECT 1 FROM pg_depend i WHERE i.classid='pg_class'::regclass AND i.objid=o.oid AND i.deptype='i') AND ` + own("pg_class")},
		{"fonction ", `SELECT o.oid::regprocedure::text, pg_get_functiondef(o.oid) FROM pg_proc o JOIN pg_namespace n ON n.oid=o.pronamespace WHERE o.prokind<>'a' AND ` + own("pg_proc") + ` ORDER BY o.oid`},
	} {
		list, err := d.objects(ctx, q[0], q[1])
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
	}
	return out, nil
}

// tables gives them, and how to make them without keys nor indexes.
func (d *PG) tables(ctx context.Context) ([]pgTable, []pgObject, error) {
	rows, err := d.table(ctx, `SELECT o.oid::regclass::text, o.relpersistence, greatest(o.reltuples,0)::bigint, a.attname,
		CASE WHEN a.attname IS NOT NULL THEN format('%I %s', a.attname, format_type(a.atttypid, a.atttypmod)) END
		|| CASE WHEN a.attcollation<>0 AND a.attcollation<>t.typcollation THEN (SELECT format(' COLLATE %I.%I', cn.nspname, c.collname) FROM pg_collation c JOIN pg_namespace cn ON cn.oid=c.collnamespace WHERE c.oid=a.attcollation) ELSE '' END
		|| CASE WHEN a.attgenerated<>'' THEN format(' GENERATED ALWAYS AS (%s) %s', pg_get_expr(b.adbin, b.adrelid), CASE a.attgenerated WHEN 's' THEN 'STORED' ELSE 'VIRTUAL' END)
			WHEN a.attidentity<>'' THEN format(' GENERATED %s AS IDENTITY (SEQUENCE NAME %s ', CASE a.attidentity WHEN 'a' THEN 'ALWAYS' ELSE 'BY DEFAULT' END, s.seqrelid::regclass) || regexp_replace(`+sequenceOptions+`, '^AS \S+ ', '') || ')'
			WHEN b.adbin IS NOT NULL THEN ' DEFAULT ' || pg_get_expr(b.adbin, b.adrelid) ELSE '' END
		|| CASE WHEN a.attnotnull THEN ' NOT NULL' ELSE '' END, a.attgenerated
		FROM pg_class o JOIN pg_namespace n ON n.oid=o.relnamespace
		LEFT JOIN pg_attribute a ON a.attrelid=o.oid AND a.attnum>0 AND NOT a.attisdropped
		LEFT JOIN pg_type t ON t.oid=a.atttypid
		LEFT JOIN pg_attrdef b ON b.adrelid=o.oid AND b.adnum=a.attnum
		LEFT JOIN pg_depend i ON i.classid='pg_class'::regclass AND i.refclassid='pg_class'::regclass AND i.refobjid=o.oid AND i.refobjsubid=a.attnum AND i.deptype='i' AND a.attidentity<>''
		LEFT JOIN pg_sequence s ON s.seqrelid=i.objid
		WHERE o.relkind='r' AND `+own("pg_class")+` ORDER BY 1, a.attnum`)
	if err != nil {
		return nil, nil, err
	}
	var out []pgTable
	var made []pgObject
	var columns []string
	end := func() {
		if len(made) > 0 {
			made[len(made)-1].def += " (" + strings.Join(columns, ", ") + ")"
		}
		columns = nil
	}
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].name != r[0] {
			end()
			n, _ := strconv.ParseInt(r[2], 10, 64)
			out = append(out, pgTable{name: r[0], about: n})
			kind := "CREATE TABLE "
			if r[1] == "u" {
				kind = "CREATE UNLOGGED TABLE "
			}
			made = append(made, pgObject{name: "table " + r[0], def: kind + r[0], table: true})
		}
		if r[3] == "" {
			continue // a table without a column
		}
		columns = append(columns, r[4])
		if r[5] == "" {
			t := &out[len(out)-1]
			t.columns = append(t.columns, quotePG(r[3]))
		}
	}
	end()
	return out, made, nil
}

// pgLines counts and prints the rows of a COPY in text: a line each, since a
// line feed inside a value is written \n.
type pgLines struct {
	print
	h    hash.Hash
	step func(int64)
}

func (l *pgLines) Write(p []byte) (int, error) {
	n, before := len(p), l.rows
	for {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			l.h.Write(p)
			break
		}
		l.h.Write(p[:i])
		l.add(l.h)
		l.h.Reset()
		p = p[i+1:]
	}
	if l.step != nil && l.rows > before {
		l.step(l.rows - before)
	}
	return n, nil
}

func copyPG(ctx context.Context, src, dst *PG, t pgTable, step func(int64)) (int64, error) {
	if len(t.columns) == 0 {
		return 0, nil
	}
	what := t.name + " (" + strings.Join(t.columns, ",") + ")"
	want, got := &pgLines{h: sha256.New(), step: step}, &pgLines{h: sha256.New()}
	r, w := io.Pipe()
	read := make(chan error, 1)
	go func() {
		_, err := src.conn.CopyTo(ctx, io.MultiWriter(want, w), "COPY "+what+" TO STDOUT")
		w.CloseWithError(err)
		read <- err
	}()
	_, err := dst.conn.CopyFrom(ctx, r, "COPY "+what+" FROM STDIN")
	r.CloseWithError(errors.New("stopped"))
	if from := <-read; from != nil && (err == nil || !errors.As(err, new(*pgconn.PgError)) || errors.As(from, new(*pgconn.PgError))) {
		err = from // the target only repeats it
	}
	if err != nil {
		return 0, pgError(err)
	}
	if _, err := dst.conn.CopyTo(ctx, got, "COPY "+what+" TO STDOUT"); err != nil {
		return 0, pgError(err)
	}
	if got.print != want.print {
		return 0, fmt.Errorf("%d ligne(s) au départ et %d à l'arrivée, ou des valeurs différentes", want.rows, got.rows)
	}
	return want.rows, nil
}

// numbers puts the sequences where they were, and gives them back to their
// columns.
func (d *PG) numbers(ctx context.Context, dst *PG) error {
	list, err := d.table(ctx, `SELECT o.oid::regclass::text, (SELECT format('ALTER SEQUENCE %s OWNED BY %s.%I', o.oid::regclass, i.refobjid::regclass, a.attname) FROM pg_depend i JOIN pg_attribute a ON a.attrelid=i.refobjid AND a.attnum=i.refobjsubid
		WHERE i.classid='pg_class'::regclass AND i.objid=o.oid AND i.refclassid='pg_class'::regclass AND i.deptype='a' LIMIT 1)
		FROM pg_class o JOIN pg_namespace n ON n.oid=o.relnamespace WHERE o.relkind='S' AND `+own("pg_class"))
	if err != nil {
		return err
	}
	for _, s := range list {
		at, err := d.table(ctx, "SELECT last_value, is_called FROM "+s[0])
		if err == nil {
			_, err = dst.table(ctx, "SELECT setval($1::text::regclass, $2::text::bigint, $3::text::boolean)", s[0], at[0][0], at[0][1])
		}
		if err == nil && s[1] != "" {
			err = dst.exec(ctx, s[1])
		}
		if err != nil {
			return fmt.Errorf("séquence %s : %w", s[0], err)
		}
	}
	return nil
}

var (
	pgConstraint = `SELECT 'contrainte ' || c.conname, format('ALTER TABLE ONLY %s ADD CONSTRAINT %I %s', o.oid::regclass, c.conname, pg_get_constraintdef(c.oid))
		FROM pg_constraint c JOIN pg_class o ON o.oid=c.conrelid JOIN pg_namespace n ON n.oid=o.relnamespace WHERE ` + own("pg_class") + ` AND c.contype `
	pgKeys     = pgConstraint + `IN ('p','u','x','c') ORDER BY c.oid`
	pgForeign  = pgConstraint + `= 'f' ORDER BY c.oid`
	pgTriggers = `SELECT 'déclencheur ' || t.tgname, pg_get_triggerdef(t.oid) FROM pg_trigger t JOIN pg_class o ON o.oid=t.tgrelid JOIN pg_namespace n ON n.oid=o.relnamespace
		WHERE NOT t.tgisinternal AND t.tgenabled='O' AND ` + own("pg_class") + ` ORDER BY t.oid`
	// pgMissed names what is there and not copied.
	pgMissed = `SELECT 'table étrangère ' || o.oid::regclass FROM pg_class o JOIN pg_namespace n ON n.oid=o.relnamespace WHERE o.relkind='f' AND ` + own("pg_class") + `
		UNION ALL SELECT 'agrégat ' || o.oid::regprocedure FROM pg_proc o JOIN pg_namespace n ON n.oid=o.pronamespace WHERE o.prokind='a' AND ` + own("pg_proc") + `
		UNION ALL SELECT 'type ' || o.oid::regtype FROM pg_type o JOIN pg_namespace n ON n.oid=o.typnamespace WHERE o.typtype='r' AND ` + own("pg_type") + `
		UNION ALL SELECT 'opérateur ' || o.oid::regoperator FROM pg_operator o JOIN pg_namespace n ON n.oid=o.oprnamespace WHERE ` + own("pg_operator") + `
		UNION ALL SELECT 'déclencheur ' || t.tgname FROM pg_trigger t JOIN pg_class o ON o.oid=t.tgrelid JOIN pg_namespace n ON n.oid=o.relnamespace WHERE NOT t.tgisinternal AND t.tgenabled<>'O' AND ` + own("pg_class") + `
		UNION ALL SELECT 'règle ' || r.rulename FROM pg_rewrite r JOIN pg_class o ON o.oid=r.ev_class JOIN pg_namespace n ON n.oid=o.relnamespace WHERE r.rulename<>'_RETURN' AND ` + own("pg_class") + `
		UNION ALL SELECT 'accès par ligne de ' || o.oid::regclass FROM pg_class o JOIN pg_namespace n ON n.oid=o.relnamespace WHERE (o.relrowsecurity OR EXISTS (SELECT 1 FROM pg_policy p WHERE p.polrelid=o.oid)) AND ` + own("pg_class") + `
		UNION ALL SELECT 'déclencheur ' || evtname FROM pg_event_trigger o WHERE ` + fmt.Sprintf(alone, "pg_event_trigger") + `
		UNION ALL SELECT 'objets volumineux' WHERE EXISTS (SELECT 1 FROM pg_largeobject_metadata)`
)

func pgIndexes(kind string) string {
	return `SELECT 'index ' || i.indexrelid::regclass, pg_get_indexdef(i.indexrelid) FROM pg_index i JOIN pg_class o ON o.oid=i.indrelid JOIN pg_namespace n ON n.oid=o.relnamespace
		WHERE i.indisvalid AND o.relkind='` + kind + `' AND NOT EXISTS (SELECT 1 FROM pg_constraint c WHERE c.conindid=i.indexrelid AND c.contype IN ('p','u','x')) AND ` + own("pg_class") + ` ORDER BY i.indexrelid`
}
