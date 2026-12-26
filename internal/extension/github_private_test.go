package extension

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A private repository answers "not found" without the token, and the token
// never leaves the API.
func TestPrivateRepository(t *testing.T) {
	const token = "github_pat_test"
	leaked := false
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = leaked || r.Header.Get("Authorization") != ""
		io.WriteString(w, "archive")
	}))
	defer files.Close()
	elsewhere := strings.Replace(files.URL, "127.0.0.1", "localhost", 1)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := r.Header.Get("Authorization"); a != "Bearer "+token {
			if a != "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/repos/owner/private/contents/lists/all.json":
			io.WriteString(w, `{"schema":1,"name":"Privé","extensions":[]}`)
		case "/repos/owner/private/releases/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.0.0", "assets": []map[string]string{
				{"name": "x.tar.gz", "browser_download_url": elsewhere + "/page", "url": srv.URL + "/repos/owner/private/releases/assets/1"}}})
		case "/repos/owner/private/releases/assets/1":
			if r.Header.Get("Accept") != "application/octet-stream" {
				t.Errorf("asset asked as %q", r.Header.Get("Accept"))
			}
			http.Redirect(w, r, elsewhere+"/file", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	const list = "github:owner/private/lists/all.json"
	if !CheckCatalogueURL(list) {
		t.Fatal("address refused")
	}
	for given, want := range map[string]string{"": "il faut un jeton", "wrong": "refuse le jeton", token: ""} {
		g := &GitHub{API: srv.URL, Client: srv.Client(), Token: given}
		c, err := ReadCatalogue(t.Context(), nil, g, list)
		if want == "" && (err != nil || c.Name != "Privé") || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("token %q: %v", given, err)
		}
	}

	g := &GitHub{API: srv.URL, Client: srv.Client(), Token: token}
	rel, err := g.Release(t.Context(), "owner/private", "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := g.small(t.Context(), g.from(rel.archive), "application/octet-stream", 100)
	if err != nil || string(raw) != "archive" || leaked {
		t.Errorf("%q %v, token given to another host: %v", raw, err, leaked)
	}
	// An address that only looks like the API does not get it either.
	if a := (asset{URL: "public", API: srv.URL + ".example.com/x"}); g.from(a) != "public" {
		t.Error("an address outside the API is trusted")
	}
}
