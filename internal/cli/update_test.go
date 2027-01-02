package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/extension"
)

func TestNewerOnly(t *testing.T) {
	for _, tc := range []struct {
		to, from string
		ok       bool
	}{
		{"v0.2.0", "v0.1.0", true},
		{"v0.2.0", "v0.2.0-beta.1", true},
		{"v0.2.0", "dev", true},                 // built from the source: nobody can tell
		{"v0.1.0", "v0.1.0-239-g94f96aa", true}, // asked for by name
		{"v0.1.0", "v0.1.0", false},
		{"v0.1.0", "v0.2.0", false},
		{"v0.2.0-beta.1", "v0.2.0", false},
	} {
		if err := newerOnly(tc.to, tc.from); (err == nil) != tc.ok {
			t.Errorf("%s over %s: %v", tc.to, tc.from, err)
		}
	}
}

// A build of the main branch is newer than the version it is named after.
func TestUnpublishedVersion(t *testing.T) {
	for _, v := range []string{"dev", "v0.1.0-239-g94f96aa", "v0.1.0-239-g94f96aa-dirty", "main-db87e88"} {
		if _, ok := compareVersions("v0.1.0", v); ok {
			t.Errorf("%s compared", v)
		}
	}
	if order, ok := compareVersions("v0.2.0", "v0.2.0-beta.1"); !ok || order <= 0 {
		t.Error("a beta is a published version")
	}
}

// Nothing is looked at, still less stopped, when the request makes no sense.
func TestUpdateArguments(t *testing.T) {
	for _, args := range [][]string{
		{"update", "apply", "-archive", "x.tar.gz"},
		{"update", "apply", "-sha256", "00"},
		{"update", "apply", "-archive", "x.tar.gz", "-sha256", "00", "-version", "v0.2.0"},
	} {
		var out bytes.Buffer
		if err := Run(args, Env{In: strings.NewReader(""), Out: &out, Err: &out, Getenv: func(string) string { return "" }}); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

// Who runs a beta hears of the next one; who runs a stable version does not.
func TestBetasAreForBetas(t *testing.T) {
	release := func(tag string, pre bool) string {
		return fmt.Sprintf(`{"tag_name":%q,"prerelease":%v,"html_url":"https://example.test/%s","assets":[{"name":"cairn.tar.gz","url":"https://example.test/a"}]}`, tag, pre, tag)
	}
	stable := "v0.1.0"
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/o/r/releases/latest", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, release(stable, false)) })
	mux.HandleFunc("/repos/o/r/releases", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "["+release("v0.2.0-beta.2", true)+","+release("v0.2.0-beta.1", true)+","+release(stable, false)+"]")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	g := &extension.GitHub{API: srv.URL, Client: srv.Client()}

	for _, tc := range []struct{ stable, running, want, install string }{
		{"v0.1.0", "v0.2.0-beta.1", "apply -version v0.2.0-beta.2", ""},
		{"v0.1.0", "v0.2.0-beta.2", "Rien à faire.", "v0.2.0-beta.2"}, // refused next: already running
		{"v0.1.0", "v0.1.0", "Rien à faire.", "v0.1.0"},
		{"v0.2.0", "v0.2.0-beta.1", "sudo cairn update apply\n", "v0.2.0"},
		{"v0.1.0", "dev", "apply -version v0.1.0", "v0.1.0"},
		{"v0.1.0", "v0.2.0-beta.1-12-g94f96aa", "apply -version v0.1.0", "v0.1.0"},
	} {
		stable = tc.stable
		var out bytes.Buffer
		if err := checkUpdate(t.Context(), &out, g, "o/r", tc.running); err != nil || !strings.Contains(out.String(), tc.want) {
			t.Errorf("%s, stable %s: %v\n%s", tc.running, tc.stable, err, &out)
		}
		rel, err := releaseToInstall(t.Context(), g, "o/r", "", tc.running)
		switch {
		case tc.install == "" && (err == nil || !strings.Contains(err.Error(), "-version v0.2.0-beta.2")):
			t.Errorf("%s: a beta taken without being named: %v", tc.running, err)
		case tc.install != "" && (err != nil || rel.Tag != tc.install):
			t.Errorf("%s: %v, %v", tc.running, rel, err)
		}
	}
}
