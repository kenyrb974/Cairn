package portal

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store/memory"
)

// sleepingStore answers nothing, as a database that is off.
type sleepingStore struct{ *memory.Store }

func (sleepingStore) Ping(context.Context) error { return errors.New("no answer") }

func TestStoreDownIsExplained(t *testing.T) {
	h, err := (&Server{Store: sleepingStore{memory.New()}, Logf: t.Logf}).Handler()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/services", nil))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Refresh") == "" || !strings.Contains(w.Body.String(), "Service indisponible") {
		t.Errorf("%d, refresh %q:\n%s", w.Code, w.Header().Get("Refresh"), w.Body)
	}
}
