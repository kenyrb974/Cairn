package pterodactyl

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestServerPage(t *testing.T) {
	for in, want := range map[string][2]string{
		"https://p.example.net/server/1a2b3c4d":                             {"https://p.example.net", "1a2b3c4d"},
		"https://p.example.net:8443/x/server/1a2b3c4d/files?a=1":            {"https://p.example.net:8443/x", "1a2b3c4d"},
		"https://p.example.net/server/1a2b3c4d-0000-4000-8000-1a2b3c4d5e6f": {"https://p.example.net", "1a2b3c4d-0000-4000-8000-1a2b3c4d5e6f"},
		"https://p.example.net/server/world.zip":                            {},
		"https://p.example.net/":                                            {},
	} {
		u, _ := url.Parse(in)
		panel, srv, ok := ServerPage(u)
		if panel != want[0] || srv != want[1] || ok != (want[1] != "") {
			t.Errorf("%s: %q %q %v", in, panel, srv, ok)
		}
	}
}

// The panel of someone else: only the Client API, with the key given.
func TestOutside(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/client/servers/1a2b3c4d", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = w.Write([]byte(`{"attributes":{"limits":{"disk":1024},"feature_limits":{"backups":2}}}`))
	})
	mux.HandleFunc("GET /api/client/servers/1a2b3c4d/resources", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"attributes":{"current_state":"offline","resources":{"disk_bytes":5}}}`))
	})
	mux.HandleFunc("GET /api/client/servers/1a2b3c4d/backups", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[],"meta":{"pagination":{"total_pages":1}}}`))
	})
	mux.HandleFunc("GET /api/client/servers/1a2b3c4d/databases", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"attributes":{"id":"a"}},{"attributes":{"id":"b"}}]}`))
	})
	mux.HandleFunc("/", func(_ http.ResponseWriter, r *http.Request) { t.Errorf("asked for %s", r.URL) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	st, err := Outside(srv.URL, "1a2b3c4d", "k", http.DefaultTransport).State(t.Context())
	if err != nil || st.Power != "offline" || st.DiskUsed != 5 || st.Snapshots != 2 || st.Databases != 2 {
		t.Errorf("%+v, %v", st, err)
	}
	if _, err := Outside(srv.URL, "1a2b3c4d", "wrong", http.DefaultTransport).State(t.Context()); err == nil {
		t.Error("wrong key accepted")
	}
}
