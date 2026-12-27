package dbcopy

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
)

// server is a throwaway MySQL or MariaDB whose root password is "essai", at
// the host:port in env.
func server(t *testing.T, env string) Access {
	t.Helper()
	at := os.Getenv(env)
	if at == "" {
		t.Skip(env + " is not set")
	}
	host, port, err := net.SplitHostPort(at)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(port)
	return Access{Host: host, Port: n, User: "root", Password: "essai", Name: "mysql"}
}

func open(t *testing.T, a Access) *DB {
	t.Helper()
	db, err := Open(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func run(t *testing.T, db *DB, qs ...string) {
	t.Helper()
	for _, q := range qs {
		if err := db.exec(t.Context(), q); err != nil {
			t.Fatalf("%.80s: %v", q, err)
		}
	}
}

func one(t *testing.T, db *DB, q string) string {
	t.Helper()
	rows, _, err := db.table(t.Context(), q)
	if err != nil || len(rows) == 0 {
		t.Fatalf("%s: %v, %v", q, rows, err)
	}
	return strings.Join(rows[0], "|")
}

// account makes an empty database, with the account a panel gives for it.
func account(t *testing.T, a Access, name string) Access {
	t.Helper()
	root := open(t, a)
	run(t, root, "DROP DATABASE IF EXISTS "+name, "CREATE DATABASE "+name+" CHARACTER SET utf8mb4",
		"DROP USER IF EXISTS "+name, "CREATE USER "+name+" IDENTIFIED BY 'p@ss:/?#'",
		"GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, DROP, ALTER, REFERENCES, INDEX, LOCK TABLES, CREATE ROUTINE, ALTER ROUTINE, EXECUTE, CREATE TEMPORARY TABLES, CREATE VIEW, SHOW VIEW, EVENT, TRIGGER ON "+name+".* TO "+name)
	if !strings.Contains(one(t, root, "SELECT VERSION()"), "MariaDB") {
		run(t, root, "SET GLOBAL log_bin_trust_function_creators=1") // else no function nor trigger without SUPER
	}
	return Access{Host: a.Host, Port: a.Port, Name: name, User: name, Password: "p@ss:/?#"}
}

func filled(t *testing.T, a Access, name string) *DB {
	t.Helper()
	db := open(t, account(t, a, name))
	text, err := os.ReadFile("testdata/source.sql")
	if err != nil {
		t.Fatal(err)
	}
	run(t, db, "SET SESSION foreign_key_checks=0")
	run(t, db, strings.Split(string(text), "\n;;\n")...)
	// More than one batch.
	run(t, db, "CREATE TABLE gros (n INT PRIMARY KEY, t MEDIUMTEXT)")
	for i := range 6 {
		run(t, db, "INSERT INTO gros VALUES ("+strconv.Itoa(i)+", REPEAT('é', 300000))")
	}
	return db
}

func TestCopy(t *testing.T) {
	for _, env := range []string{"CAIRN_TEST_MARIADB", "CAIRN_TEST_MYSQL"} {
		t.Run(env, func(t *testing.T) {
			at := server(t, env)
			src := filled(t, at, "s1_plugins")
			to := account(t, at, "s2_plugins")
			dst := open(t, to)
			var last, of int64
			res, err := Copy(t.Context(), src, dst, func(done, total int64) { last, of = done, total })
			if err != nil {
				t.Fatal(err)
			}
			if res.Tables != 5 || res.Rows != 14 || res.Others != 6 || len(res.Left) != 0 || last != 14 || of < last {
				t.Errorf("%+v, %d of %d", res, last, of)
			}
			for _, q := range []string{
				"SELECT nom, pseudo, solde, vu, ratio, HEX(peau), HEX(uuid), actif+0, rang, ST_AsText(pos), infos, cree, jour, double_solde FROM joueurs WHERE id=1",
				"SELECT COUNT(*) FROM joueurs WHERE id=0 AND nom='zéro'", "SELECT GROUP_CONCAT(`b``c` ORDER BY 1) FROM `drôle ``de; nom`",
				"SELECT COUNT(*), SUM(double_solde) FROM a_vue", "SELECT deux()", "SELECT COUNT(*) FROM zz", "SELECT SUM(LENGTH(t)) FROM gros",
				"SELECT table_comment FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='joueurs'",
				"SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema=DATABASE()",
			} {
				if a, b := one(t, src, q), one(t, dst, q); a != b {
					t.Errorf("%s\n%s\n%s", q, a, b)
				}
			}
			run(t, dst, "INSERT INTO vide VALUES (1)")
			if got := one(t, dst, "SELECT a FROM vide"); got != "2" {
				t.Errorf("trigger: %s", got)
			}
			run(t, dst, "CALL efface()")
			// It belongs to the new account, and says nothing of the old one.
			if v := one(t, dst, "SHOW CREATE VIEW a_vue"); strings.Contains(v, "s1_plugins") || !strings.Contains(v, "s2_plugins") {
				t.Errorf("view: %s", v)
			}
			if _, err := Copy(t.Context(), src, dst, nil); !errors.Is(err, ErrNotEmpty) {
				t.Errorf("over another one: %v", err)
			}

			bad := to
			bad.Password = "x"
			if _, err := Open(t.Context(), bad, nil); !errors.Is(err, ErrRefused) {
				t.Errorf("password: %v", err)
			}
			bad = to
			bad.Port = 1
			if _, err := Open(t.Context(), bad, nil); !errors.Is(err, ErrUnreachable) {
				t.Errorf("port: %v", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := Copy(ctx, src, open(t, account(t, at, "s3_plugins")), nil); err == nil {
				t.Error("goes on after the end")
			}
		})
	}
}

// A different row is seen, whatever the order.
func TestRowsDiffer(t *testing.T) {
	at := server(t, "CAIRN_TEST_MARIADB")
	db := open(t, account(t, at, "s4_plugins"))
	run(t, db, "CREATE TABLE a (n INT, t TEXT)", "INSERT INTO a VALUES (1,'x'),(2,''),(3,NULL)", "CREATE TABLE b LIKE a", "INSERT INTO b VALUES (3,NULL),(2,''),(1,'x')",
		"CREATE TABLE c LIKE a", "INSERT INTO c VALUES (1,'x'),(2,NULL),(3,'')")
	prints := map[string]print{}
	for _, n := range []string{"a", "b", "c"} {
		p, err := db.rows(t.Context(), "SELECT n,t FROM "+n, nil)
		if err != nil {
			t.Fatal(err)
		}
		prints[n] = p
	}
	if prints["a"] != prints["b"] || prints["a"] == prints["c"] {
		t.Errorf("%+v", prints)
	}
}

func TestLiteral(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		kind kind
		in   string
		want string
	}{
		{number, "-12.50", "-12.50"}, {number, "1e+300", "1e+300"}, {number, "1); DROP TABLE a; --", "'1); DROP TABLE a; --'"}, {number, "nan", "'nan'"},
		{text, `a'b\c` + "\x00", `'a\'b\\c\0'`}, {text, "a\r\n", `'a\r\n'`}, {text, "", "''"}, {raw, "\x00'", "0x0027"}, {raw, "", "''"},
	} {
		if got := string(literal(nil, c.kind, sql.RawBytes(c.in))); got != c.want {
			t.Errorf("%q: %s", c.in, got)
		}
	}
	if got := string(literal(nil, text, nil)); got != "NULL" {
		t.Error(got)
	}
	for in, want := range map[string]string{
		"CREATE ALGORITHM=UNDEFINED DEFINER=`a``b`@`%` SQL SECURITY DEFINER VIEW `v`": "CREATE ALGORITHM=UNDEFINED SQL SECURITY DEFINER VIEW `v`",
		"CREATE DEFINER=`u`@`10.0.0.1` TRIGGER `t`":                                   "CREATE TRIGGER `t`",
		"CREATE TRIGGER t SET a='DEFINER=`x`@`y` '":                                   "CREATE TRIGGER t SET a='DEFINER=`x`@`y` '",
	} {
		if got := definer.ReplaceAllString(in, "$1"); got != want {
			t.Error(got)
		}
	}
}

func TestCollate(t *testing.T) {
	t.Parallel()
	d := &DB{collations: map[string]bool{"utf8mb4_unicode_ci": true, "utf8mb4_bin": true, "latin1_swedish_ci": true, "uca1400_ai_ci": true}, replaced: map[string]string{}}
	for in, want := range map[string]string{
		"CREATE TABLE `t` (`v` text COLLATE utf8mb4_0900_as_cs) COLLATE=utf8mb4_odd_ci":                       "CREATE TABLE `t` (`v` text COLLATE utf8mb4_bin) COLLATE=utf8mb4_unicode_ci",
		"CREATE TABLE `COLLATE x_y` (`v` int COMMENT 'it''s COLLATE utf8mb4_nope') COLLATE=latin1_swedish_ci": "CREATE TABLE `COLLATE x_y` (`v` int COMMENT 'it''s COLLATE utf8mb4_nope') COLLATE=latin1_swedish_ci",
		"select 1 collate utf8mb3_uca1400_ai_ci":                                                              "select 1 collate utf8mb3_uca1400_ai_ci",
		"select 1 collate odd_ci":                                                                             "select 1 collate odd_ci",
	} {
		if got := d.collate(in); got != want {
			t.Errorf("%s\n%s", in, got)
		}
	}
	if len(d.replaced) != 2 {
		t.Errorf("%v", d.replaced)
	}
}

// From one kind of server to the other, both ways.
func TestCopyAcross(t *testing.T) {
	maria, my := server(t, "CAIRN_TEST_MARIADB"), server(t, "CAIRN_TEST_MYSQL")
	for i, c := range [][2]Access{{maria, my}, {my, maria}} {
		src := open(t, account(t, c[0], "s5_plugins"))
		run(t, src, "CREATE TABLE a (id INT PRIMARY KEY, v TEXT)", "INSERT INTO a VALUES (1,'é'),(2,NULL)", "CREATE TABLE b (v VARCHAR(9) COLLATE "+[]string{"utf8mb4_uca1400_as_cs", "utf8mb4_0900_as_cs"}[i]+" UNIQUE)", "INSERT INTO b VALUES ('a'),('A'),('é'),('e')")
		dst := open(t, account(t, c[1], "s6_plugins"))
		res, err := Copy(t.Context(), src, dst, nil)
		if err != nil || res.Tables != 2 || res.Rows != 6 {
			t.Errorf("%d: %+v, %v", i, res, err)
		}
		t.Logf("%+v", res.Left)
	}
}
