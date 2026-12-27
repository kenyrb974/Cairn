package dbcopy

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// The files are read again by the program customers have.
func TestDump(t *testing.T) {
	for _, env := range []string{"CAIRN_TEST_MARIADB", "CAIRN_TEST_MYSQL"} {
		t.Run(env, func(t *testing.T) {
			at := server(t, env)
			program, err := exec.LookPath("mysql")
			if err != nil {
				t.Skip("no mysql program")
			}
			src := filled(t, at, "s7_plugins")
			run(t, src, "CREATE TABLE lignes (n INT, t TEXT)", `INSERT INTO lignes VALUES (1,'a\r\nb\rc\nd\\! x'),(2,'fin;\nDELIMITER x\n\\')`,
				"CREATE VIEW a0 AS SELECT * FROM a_vue", "CREATE PROCEDURE barres() SELECT '//', '\n' AS v")
			var files []*bytes.Buffer
			next := func() { files = append(files, bytes.NewBufferString(DumpHead)) }
			next()
			var last int64
			res, err := Dump(t.Context(), src, writer(func(p []byte) (int, error) { return files[len(files)-1].Write(p) }), func() error {
				if files[len(files)-1].Len() > 1<<20 {
					next()
				}
				return nil
			}, func(done, _ int64) { last = done })
			if err != nil {
				t.Fatal(err)
			}
			if res.Tables != 6 || res.Rows != 16 || last != 16 || res.Others != 8 || len(res.Left) != 0 || len(files) < 3 {
				t.Errorf("%+v, %d file(s), %d", res, len(files), last)
			}
			to := account(t, at, "s8_plugins")
			for _, f := range files {
				if strings.Contains(f.String(), "s7_plugins") || strings.Contains(f.String(), "DEFINER=") {
					t.Error("it says where it comes from")
				}
				cmd := exec.CommandContext(t.Context(), program, "--protocol=tcp", "-h", to.Host, "-P", strconv.Itoa(to.Port), "-u", to.User, to.Name)
				cmd.Env = append(os.Environ(), "MYSQL_PWD="+to.Password)
				cmd.Stdin = f
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
			dst := open(t, to)
			tables, _, _, err := src.list(t.Context(), &Result{})
			if err != nil {
				t.Fatal(err)
			}
			for _, table := range tables {
				cols, err := src.columns(t.Context(), table)
				if err != nil {
					t.Fatal(err)
				}
				q := "SELECT " + strings.Join(cols, ",") + " FROM " + quoteName(table)
				a, err := src.rows(t.Context(), q, nil)
				if err != nil {
					t.Fatal(err)
				}
				if b, err := dst.rows(t.Context(), q, nil); err != nil || a != b {
					t.Errorf("%s: %+v, %+v, %v", table, a, b, err)
				}
			}
			for _, q := range []string{"SELECT COUNT(*) FROM a0", "SELECT deux()", "SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema=DATABASE()", "SELECT COUNT(*) FROM information_schema.routines WHERE routine_schema=DATABASE()", "SELECT COUNT(*) FROM information_schema.events WHERE event_schema=DATABASE()", "SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema=DATABASE()"} {
				if a, b := one(t, src, q), one(t, dst, q); a != b {
					t.Errorf("%s: %s, %s", q, a, b)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := Dump(ctx, src, &bytes.Buffer{}, func() error { return nil }, nil); err == nil {
				t.Error("goes on after the end")
			}
		})
	}
}

type writer func([]byte) (int, error)

func (w writer) Write(p []byte) (int, error) { return w(p) }
