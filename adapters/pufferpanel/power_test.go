package pufferpanel

import (
	"errors"
	"net/http"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func TestPower(t *testing.T) {
	status, restarts := `{"running":true,"installing":false}`, 0
	code, signIn := http.StatusNoContent, 0
	a := panel(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case signIn != 0 && r.URL.Path == "/oauth2/token":
			w.WriteHeader(signIn)
		case r.URL.Path == "/oauth2/token":
			return false
		case r.Header.Get("Authorization") != "Bearer tok":
			t.Errorf("%s without the token", r.URL)
		case r.Method+r.URL.RequestURI() == "GET/api/servers/srvalice":
			_, _ = w.Write(fixture(t, "server.json"))
		case r.Method+r.URL.RequestURI() == "GET/api/servers/srvalice/status":
			_, _ = w.Write([]byte(status))
		case r.Method+r.URL.RequestURI() == "POST/api/servers/srvalice/restart?wait=true":
			restarts++
			w.WriteHeader(code)
		case r.URL.EscapedPath() == "/api/servers/..%2Fusers":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		return true
	})
	srv, err := a.Server(t.Context(), "srvalice")
	if err != nil || srv.Ref.String() != "pufferpanel:jeux:srvalice" || srv.Name != "Minecraft Alice" || len(srv.Endpoints) != 1 {
		t.Fatalf("%+v, %v", srv, err)
	}
	if _, err := a.Server(t.Context(), "../users"); err == nil {
		t.Error("an id that leaves the servers")
	}
	for body, want := range map[string]string{status: "running", `{"running":false}`: "offline", `{"running":false,"installing":true}`: "installing", `{}`: ""} {
		status = body
		st, err := a.PowerState(t.Context(), srv)
		if st.State != want || (err != nil) != (want == "") || err == nil && !st.NoUptime {
			t.Errorf("%s: %+v, %v", body, st, err)
		}
	}
	if err := a.Restart(t.Context(), srv); err != nil || restarts != 1 {
		t.Errorf("%d restarts, %v", restarts, err)
	}
	code = http.StatusInternalServerError // sent once, never again
	var se *httpx.StatusError
	if err := a.Restart(t.Context(), srv); !errors.As(err, &se) || restarts != 2 {
		t.Errorf("%d restarts, %v", restarts, err)
	}
	signIn = http.StatusBadGateway // nothing was asked
	var no *core.Refusal
	if err := a.Restart(t.Context(), srv); !errors.As(err, &no) || restarts != 2 {
		t.Errorf("%d restarts, %v", restarts, err)
	}
}
