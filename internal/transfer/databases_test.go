package transfer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// busyMaker answers n times that it is too early.
type busyMaker struct {
	core.DatabaseMaker
	n, code int
}

func (b *busyMaker) AddDatabase(context.Context, string, string) (core.Database, error) {
	if b.n--; b.n >= 0 {
		return core.Database{}, &httpx.StatusError{Code: b.code}
	}
	return core.Database{ID: "x"}, nil
}

func TestPatiently(t *testing.T) {
	add := func(b *busyMaker) func() (core.Database, error) {
		return func() (core.Database, error) { return b.AddDatabase(t.Context(), "a", "%") }
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		if d, err := patiently(t.Context(), add(&busyMaker{n: 3, code: 429})); err != nil || d.ID != "x" || time.Since(start) != time.Minute {
			t.Errorf("%+v, %v, %s", d, err, time.Since(start))
		}
		if _, err := patiently(t.Context(), add(&busyMaker{n: 100, code: 429})); err == nil {
			t.Error("waits for ever")
		}
		start = time.Now()
		if _, err := patiently(t.Context(), add(&busyMaker{n: 1, code: 400})); err == nil || time.Since(start) != 0 {
			t.Error("a refusal is final")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if _, err := patiently(ctx, add(&busyMaker{n: 100, code: 429})); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	})
}

func TestDatabaseName(t *testing.T) {
	for in, want := range map[string]string{"s12_plugins": "plugins", "plugins": "plugins", "stats_s1_x": "stats_s1_x", "s1_a.b c": "a_b_c", strings.Repeat("a", 60): strings.Repeat("a", 48)} {
		if got := DatabaseName(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestParseDatabases(t *testing.T) {
	t.Parallel()
	d, err := ParseDatabase("mysql://me@sql.example.net/shop", "p:w")
	if err != nil || d.Host != "sql.example.net" || d.Port != 3306 || d.User != "me" || d.Name != "shop" || d.Password != "p:w" || !d.Public {
		t.Errorf("%+v, %v", d, err)
	}
	for _, bad := range []string{"", "sql.example.net/shop", "mysql://sql.example.net/shop", "mysql://me:s3cret@sql.example.net/shop", "mysql://me@/shop", "mysql://me@host", "mysql://me@host/a/b", "mysql://me@host:0/a", "mysql://me@host:99999/a", "http://me@host/a", "mysql://me@host/a?x=1"} {
		if _, err := ParseDatabase(bad, "p"); !errors.Is(err, ErrDatabaseAddress) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if _, err := ParseDatabase("mysql://me@host/a", ""); err == nil {
		t.Error("without a password")
	}
	list, err := ParseDatabases([]string{" ", "mysql://me@host/a", "mariadb://me@host:3307/b", "ignored"}, []string{"", "1", "2"})
	if err != nil || len(list) != 2 || list[1].Port != 3307 || list[1].Password != "2" {
		t.Errorf("%+v, %v", list, err)
	}
	if _, err := ParseDatabases([]string{"mysql://me@host/a", "mysql://me@other/a"}, []string{"1", "2"}); !errors.Is(err, ErrDatabaseTwice) {
		t.Error(err)
	}
	pg, err := ParsePostgres("postgresql://me@db.lan/shop", "p")
	if err != nil || pg.Port != 5432 || !pg.Postgres || pg.Public {
		t.Errorf("%+v, %v", pg, err)
	}
	if _, err := ParsePostgres("mysql://me@db.lan/shop", "p"); !errors.Is(err, ErrPostgresAddress) {
		t.Error(err)
	}
	pg.Host, pg.Public = "127.0.0.1", true
	if err := NewLimiter(0).Try(t.Context(), pg); !errors.Is(err, ErrPrivateDatabase) {
		t.Errorf("our own network: %v", err)
	}
	// Someone else's address never leads to our own network.
	d, _ = ParseDatabase("mysql://me@127.0.0.1:1/a", "p")
	if err := NewLimiter(0).Try(t.Context(), d); !errors.Is(err, ErrPrivateDatabase) {
		t.Errorf("our own network: %v", err)
	}
}
