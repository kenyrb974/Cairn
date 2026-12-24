package pterodactyl

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestPowerUsesTheClientKey(t *testing.T) {
	const uuid = "1a7ce997-259b-452e-8b4e-cecc464142ca"
	restarts := 0
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/client/servers/"+uuid+"/resources", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"object":"stats","attributes":{"current_state":"running","is_suspended":false,"resources":{"memory_bytes":1,"uptime":90000}}}`))
	})
	mux.HandleFunc("POST /api/client/servers/"+uuid+"/power", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		if in["signal"] == "restart" && len(in) == 1 {
			restarts++
		}
		w.WriteHeader(http.StatusNoContent)
	})
	admin := `true`
	mux.HandleFunc("GET /api/client/account", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"object":"user","attributes":{"username":"root","admin":` + admin + `}}`))
	})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ptlc_x" {
			t.Errorf("%s: wrong key", r.URL.Path)
		}
		mux.ServeHTTP(w, r)
	}))
	defer ts.Close()
	a, err := New("eu", "pterodactyl", ts.URL, "ptla_x", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, srv := context.Background(), core.Server{UUID: uuid}
	if err := a.Restart(ctx, srv); !errors.Is(err, core.ErrNoPower) {
		t.Errorf("without a client key: %v", err)
	}
	if err := a.AllowPower("ptlc_x", ""); err != nil {
		t.Fatal(err)
	}
	for value, want := range map[string]error{"true": nil, "null": nil, "false": core.ErrPowerKey} {
		admin = value
		if err := a.CheckPower(ctx); !errors.Is(err, want) {
			t.Errorf("admin %s: %v", value, err)
		}
	}
	st, err := a.PowerState(ctx, srv)
	if err != nil || st.State != "running" || st.Uptime != 90*time.Second {
		t.Errorf("state = %+v, %v", st, err)
	}
	if err := a.Restart(ctx, srv); err != nil || restarts != 1 {
		t.Errorf("restart: %v, %d", err, restarts)
	}
	if err := a.Restart(ctx, core.Server{}); err == nil {
		t.Error("a server without uuid must be refused")
	}
}
