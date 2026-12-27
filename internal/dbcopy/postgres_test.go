package dbcopy

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func openPG(t *testing.T, a Access) *PG {
	t.Helper()
	db, err := OpenPostgres(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func runPG(t *testing.T, db *PG, qs ...string) {
	t.Helper()
	for _, q := range qs {
		if err := db.exec(t.Context(), q); err != nil {
			t.Fatalf("%.80s: %v", q, err)
		}
	}
}

func onePG(t *testing.T, db *PG, q string) string {
	t.Helper()
	rows, err := db.table(t.Context(), q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	var out []string
	for _, r := range rows {
		out = append(out, strings.Join(r, "|"))
	}
	return strings.Join(out, "\n")
}

// accountPG makes an empty database and the account that owns it.
func accountPG(t *testing.T, a Access, name string) Access {
	t.Helper()
	root := openPG(t, a)
	runPG(t, root, "DROP DATABASE IF EXISTS "+name, "DROP ROLE IF EXISTS "+name, "CREATE ROLE "+name+" LOGIN PASSWORD 'p@ss:/?#'", "CREATE DATABASE "+name+" OWNER "+name)
	return Access{Host: a.Host, Port: a.Port, Name: name, User: name, Password: "p@ss:/?#"}
}

func TestCopyPostgres(t *testing.T) {
	at := server(t, "CAIRN_TEST_POSTGRES")
	at.User, at.Name = "postgres", "postgres"
	from := accountPG(t, at, "s1_pg")
	src := openPG(t, from)
	text, err := os.ReadFile("testdata/postgres.sql")
	if err != nil {
		t.Fatal(err)
	}
	runPG(t, src, "SET search_path=public")
	runPG(t, src, strings.Split(string(text), "\n;;\n")...)
	runPG(t, src, "SET search_path=''", "CREATE TABLE public.gros AS SELECT n, repeat('é', 1000) AS t FROM generate_series(1, 5000) n", "ANALYZE")
	to := accountPG(t, at, "s2_pg")
	dst := openPG(t, to)
	var last, of int64
	res, err := CopyPostgres(t.Context(), src, dst, func(done, total int64) { last, of = done, total })
	if err != nil {
		t.Fatal(err)
	}
	// Row level security of compte, and the aggregate, are told.
	if res.Tables != 5 || res.Rows != 5004 || len(res.Left) != 2 || last != 5004 || of < last {
		t.Errorf("%+v, %d of %d", res, last, of)
	}
	for _, q := range []string{
		"SELECT j::text FROM public.joueurs j ORDER BY id", `SELECT t::text FROM "drôle ""de"."Ma table; DROP" t ORDER BY id`, "SELECT * FROM public.a_vue ORDER BY 1", "SELECT * FROM public.gardee",
		"SELECT conrelid::regclass, conname, pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid<>0 AND connamespace<>'pg_catalog'::regnamespace AND connamespace<>'information_schema'::regnamespace ORDER BY 1::text, 2",
		"SELECT indexdef FROM pg_indexes WHERE schemaname NOT LIKE 'pg_%' ORDER BY 1",
		"SELECT table_schema, table_name, column_name, column_default, is_nullable, data_type, collation_name, identity_start, identity_increment FROM information_schema.columns WHERE table_schema NOT IN ('pg_catalog','information_schema') ORDER BY 1, 2, ordinal_position",
		"SELECT sequencename, last_value, increment_by, data_type FROM pg_sequences ORDER BY 1", "SELECT pg_get_serial_sequence('public.joueurs', 'id')", "SELECT count(*) FROM public.de_vue()", "SELECT relpersistence FROM pg_class WHERE relname='compte'",
	} {
		if a, b := onePG(t, src, q), onePG(t, dst, q); a != b || a == "" {
			t.Errorf("%s\n%s\n%s", q, a, b)
		}
	}
	// It goes on as the old one would.
	runPG(t, dst, "INSERT INTO public.joueurs (nom) VALUES ('nouveau')", `INSERT INTO "drôle ""de"."Ma table; DROP" (joueur) VALUES (3)`)
	if got := onePG(t, dst, `SELECT (SELECT max(id) FROM public.joueurs), (SELECT max(id) FROM "drôle ""de"."Ma table; DROP"), (SELECT count(*) FROM public.compte)`); got != "3|20|1" {
		t.Error(got)
	}
	if _, err := CopyPostgres(t.Context(), src, dst, nil); !errors.Is(err, ErrNotEmpty) {
		t.Errorf("over another one: %v", err)
	}
	if _, err := CopyPostgres(t.Context(), src, openPG(t, at), nil); !errors.Is(err, ErrTooStrong) {
		t.Errorf("as an administrator: %v", err)
	}

	// One that fails at the end leaves nothing: it can be tried again.
	runPG(t, src, "CREATE TABLE public.zz (v int) PARTITION BY LIST (v)")
	again := openPG(t, accountPG(t, at, "s3_pg"))
	if _, err := CopyPostgres(t.Context(), src, again, nil); err == nil || !strings.Contains(err.Error(), "partitions") {
		t.Errorf("a table in parts: %v", err)
	}
	runPG(t, src, "DROP TABLE public.zz", "CREATE TABLE public.zz (v public.humeur)")
	ctx, cancel := context.WithCancel(t.Context())
	cut := openPG(t, Access{Host: at.Host, Port: at.Port, Name: "s3_pg", User: "s3_pg", Password: to.Password})
	if _, err := CopyPostgres(ctx, openPG(t, from), cut, func(done, _ int64) {
		if done > 1000 {
			cancel()
		}
	}); err == nil {
		t.Error("goes on after the end")
	}
	if empty, err := again.Empty(t.Context()); err != nil || !empty {
		t.Errorf("something is left: %v, %v", empty, err)
	}

	bad := to
	bad.Password = "x"
	if _, err := OpenPostgres(t.Context(), bad, nil); !errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "p@ss") {
		t.Errorf("password: %v", err)
	}
	bad = to
	bad.Port = 1
	if _, err := OpenPostgres(t.Context(), bad, nil); !errors.Is(err, ErrUnreachable) {
		t.Errorf("port: %v", err)
	}
}
