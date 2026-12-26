package transfer

import (
	"context"
	"errors"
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

func TestMakeDatabaseWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		if d, err := makeDatabase(t.Context(), &busyMaker{n: 3, code: 429}, "a", "%"); err != nil || d.ID != "x" || time.Since(start) != time.Minute {
			t.Errorf("%+v, %v, %s", d, err, time.Since(start))
		}
		if _, err := makeDatabase(t.Context(), &busyMaker{n: 100, code: 429}, "a", "%"); err == nil {
			t.Error("waits for ever")
		}
		start = time.Now()
		if _, err := makeDatabase(t.Context(), &busyMaker{n: 1, code: 400}, "a", "%"); err == nil || time.Since(start) != 0 {
			t.Error("a refusal is final")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if _, err := makeDatabase(ctx, &busyMaker{n: 100, code: 429}, "a", "%"); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	})
}

func TestDatabaseName(t *testing.T) {
	for in, want := range map[string]string{"s12_plugins": "plugins", "plugins": "plugins", "stats_s1_x": "stats_s1_x"} {
		if got := DatabaseName(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}
