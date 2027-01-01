package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store/memory"
)

// sleepingStore answers nothing, as a database that is off.
type sleepingStore struct {
	*memory.Store
	down bool
}

func (s *sleepingStore) Ping(context.Context) error {
	if s.down {
		return errors.New("no answer")
	}
	return nil
}

func TestStoreDownIsExplained(t *testing.T) {
	s, st, _, _ := liveServer(t)
	s.Store = &sleepingStore{Store: st, down: true}
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, h: h}
	res, body := b.get("/infra/serveurs")
	if res.StatusCode != http.StatusServiceUnavailable || res.Header.Get("Refresh") == "" || !strings.Contains(body, "La base de données ne répond pas") {
		t.Errorf("%d, refresh %q:\n%s", res.StatusCode, res.Header.Get("Refresh"), body)
	}
	if res, _ := b.get("/connexion"); res.StatusCode != http.StatusOK {
		t.Errorf("login page: %d", res.StatusCode)
	}
}
