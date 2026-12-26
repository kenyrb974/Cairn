package extension

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store"
)

func TestChannelOf(t *testing.T) {
	for v, want := range map[string]string{"1.0.0": "", "1.0.0-beta": "beta", "1.0.0-beta.2": "beta", "1.0.0-beta2": "beta", "1.0.0-rc.1": "beta", "1.0.0-RC1": "beta",
		"1.0.0-alpha.1": "dev", "1.0.0-dev": "dev", "1.0.0-1": "dev", "1.0.0-betamax": "dev"} {
		s, err := ParseSemver(v)
		if err != nil {
			t.Fatal(err)
		}
		if got := channelOf(s); got != want {
			t.Errorf("%s: %q, expected %q", v, got, want)
		}
	}
}

func TestChannels(t *testing.T) {
	latest := "v1.0.0"
	doc := func(tag string, draft bool) string {
		return fmt.Sprintf(`{"tag_name":%q,"draft":%t,"assets":[{"name":"probe.tar.gz"}]}`, tag, draft)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/a/b/releases/latest":
			io.WriteString(w, doc(latest, false))
		case "/repos/a/b/releases": // not in order of version
			io.WriteString(w, "["+strings.Join([]string{doc("nightly", false), doc("v9.0.0", true), doc("v1.0.0", false), doc("v1.2.0-dev.7", false),
				doc("v1.1.0-beta.10", false), doc("v1.1.0-beta.9", false)}, ",")+"]")
		case "/repos/a/empty/releases":
			io.WriteString(w, "[]")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := &GitHub{API: srv.URL, Client: srv.Client()}
	installed := func(repo, version, channel string) store.Extension {
		return store.Extension{ID: probeID, Version: version, Channel: channel, Packages: []store.ExtensionPackage{{Version: version, Source: "github:" + repo + "@v" + version}}}
	}
	for _, c := range []struct{ repo, version, channel, want string }{
		{"a/b", "1.0.0", "", ""}, {"a/b", "0.9.0", "", "1.0.0"},
		{"a/b", "1.0.0", "beta", "1.1.0-beta.10"}, {"a/b", "1.1.0-beta.10", "beta", ""},
		{"a/b", "1.0.0", "dev", "1.2.0-dev.7"},
		{"a/b", "1.1.0-beta.10", "", ""}, // back to stable: wait for a newer one
		{"a/empty", "1.0.0", "beta", ""},
	} {
		rel, err := g.Newer(t.Context(), installed(c.repo, c.version, c.channel))
		got := ""
		if rel != nil {
			got = rel.Version
		}
		if err != nil || got != c.want {
			t.Errorf("%+v: %q %v", c, got, err)
		}
	}
	latest = "v2.0.0-beta.1" // its author forgot to mark it
	if rel, err := g.Newer(t.Context(), installed("a/b", "1.0.0", "")); rel != nil || err == nil || !strings.Contains(err.Error(), "pas une version stable") {
		t.Errorf("a beta offered as stable: %v %v", rel, err)
	}

	a, st := newAdmin(t)
	if _, err := st.SaveExtension(t.Context(), installed("a/b", "1.0.0", "")); err != nil {
		t.Fatal(err)
	}
	if err := a.SetChannel(t.Context(), "keny", probeID, "nightly"); err == nil {
		t.Error("unknown channel accepted")
	}
	if err := a.SetChannel(t.Context(), "keny", probeID, ChannelBeta); err != nil {
		t.Fatal(err)
	}
	if e, _ := st.ExtensionByID(t.Context(), probeID); e.Channel != ChannelBeta {
		t.Errorf("channel %q", e.Channel)
	}
}
