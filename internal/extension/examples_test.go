package extension

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension/sandbox"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// The examples of the documentation: they must keep working.

const examples = "../../examples/"

// packExample packs an example as its author would. The Go ones are
// compiled for this machine only.
func packExample(t *testing.T, name string) (raw []byte, sum string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(filepath.FromSlash(examples), name)
	manifest, err := os.ReadFile(filepath.Join(src, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseManifest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, program := range m.Runtime.Commands {
		out := filepath.Join(dir, filepath.FromSlash(program))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			t.Fatal(err)
		}
		if m.Runtime.Interpreter != "" {
			body, err := os.ReadFile(filepath.Join(src, program))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(out, body, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if program != m.Command() {
			os.WriteFile(out, []byte("another platform"), 0o755)
			continue
		}
		if built := os.Getenv("CAIRN_TEST_EXAMPLES"); built != "" { // already compiled, to run without Go
			body, err := os.ReadFile(filepath.Join(built, name))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(out, body, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		cmd := exec.Command("go", "build", "-o", out, ".")
		cmd.Dir, cmd.Env = src, append(os.Environ(), "CGO_ENABLED=0")
		if msg, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, msg)
		}
	}
	_, raw, sum, err = Pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	return raw, sum
}

func TestExample(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	if err := b.st.SaveInventory(t.Context(), sampleInventory(time.Now().Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	raw, _ := packExample(t, "cairn-extension-example")
	id := b.install(raw).Extension.ID
	b.enable(id)
	b.waitState(id, StateRunning)
	time.Sleep(3 * fast.Poll) // the first inventory is read, not announced
	next := sampleInventory(time.Now())
	next.Servers = append(next.Servers, core.Server{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "2"}, Name: "beta", Suspended: true})
	if err := b.st.SaveInventory(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	b.wait(id, "the event in its history", func(store.ExtensionStatus) bool {
		v, _ := b.st.ExtensionData(t.Context(), id, "history")
		return strings.Contains(string(v), "beta")
	})
	for path, want := range map[string]string{"": "Exemple", "servers": "beta", "history": "server.created", "permissions": "a été refusé, comme prévu"} {
		v, err := b.sup.Page(t.Context(), id, protocol.PageParams{Path: path, Lang: "fr"})
		if err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		if out, _ := json.Marshal(v); !strings.Contains(string(out), want) {
			t.Errorf("%q without %q: %s", path, want, out)
		}
	}
	if _, err := b.sup.Widget(t.Context(), id, protocol.PageParams{}); err != nil {
		t.Error(err)
	}
	if out, err := b.sup.API(t.Context(), id, protocol.APIParams{Path: "summary"}); err != nil || string(out) != `{"servers":2,"suspended":1}` {
		t.Errorf("API: %s %v", out, err)
	}
	// A command runs next to it, in a process of its own.
	if v, err := b.a.Command(t.Context(), b.sup, "keny", id, "servers", []string{"bet"}); err != nil || len(v.Blocks) != 1 || len(v.Blocks[0].Rows) != 1 || v.Blocks[0].Rows[0][0] != "beta" {
		t.Errorf("command: %+v %v", v, err)
	}
	if _, err := b.a.Command(t.Context(), b.sup, "keny", id, "servers", []string{"a", "b"}); err == nil || !strings.Contains(err.Error(), "one text at most") {
		t.Errorf("command with too many arguments: %v", err)
	}
	if _, err := b.a.Command(t.Context(), b.sup, "keny", id, "unknown", nil); err == nil {
		t.Error("unknown command accepted")
	}
	// A customer answers its form: only their page changes, and the program
	// that runs all the time is told.
	b.portalFor(next)
	e := b.sendFrom(id, alice, "contact", "contact", map[string]string{"how": "phone", "phone": ""})
	if e.State != tenant.EntryDone || e.Errors["phone"] == "" {
		t.Errorf("without a number: %+v", e)
	}
	if e = b.sendFrom(id, alice, "contact", "contact", map[string]string{"how": "phone", "phone": "0102030405"}); !e.Written || len(e.Errors) > 0 {
		t.Errorf("form: %+v", e)
	}
	b.wait(id, "the form in its history", func(store.ExtensionStatus) bool {
		v, _ := b.st.ExtensionData(t.Context(), id, "history")
		return strings.Contains(string(v), alice+" phone")
	})
	// A setting it refuses is told to the administrator.
	if err := b.a.Configure(t.Context(), "keny", id, map[string]string{"max_suspended": "-1"}); err != nil {
		t.Fatal(err)
	}
	if st := b.waitState(id, StateFailed); !strings.Contains(st.Detail, "max_suspended") {
		t.Errorf("detail %q", st.Detail)
	}
}

func TestWebhookExample(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	const key = "a-long-shared-secret"
	type delivery struct {
		header http.Header
		body   []byte
	}
	got := make(chan delivery, 20)
	refused := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !refused { // the first attempt fails, Cairn sends it again
			refused = true
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		got <- delivery{r.Header, body}
	}))
	defer srv.Close()
	b := newBench(t, fast)
	if err := b.st.SaveInventory(t.Context(), sampleInventory(time.Now().Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	raw, _ := packExample(t, "cairn-extension-webhook")
	id := b.install(raw).Extension.ID
	if err := b.a.Configure(t.Context(), "keny", id, map[string]string{"url": srv.URL + "/hook", "secret": key}); err != nil {
		t.Fatal(err)
	}
	b.enable(id)
	b.waitState(id, StateRunning)
	time.Sleep(3 * fast.Poll)
	next := sampleInventory(time.Now())
	next.Servers = append(next.Servers, core.Server{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "2"}, Name: "beta"})
	if err := b.st.SaveInventory(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for range 2 {
		select {
		case d := <-got:
			mac := hmac.New(sha256.New, []byte(key))
			mac.Write(d.body)
			if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); d.header.Get("X-Cairn-Signature") != want {
				t.Errorf("signature %q", d.header.Get("X-Cairn-Signature"))
			}
			if d.header.Get("X-Cairn-Event") != "server.created" || !bytes.Contains(d.body, []byte("beta")) {
				t.Errorf("%s %s", d.header.Get("X-Cairn-Event"), d.body)
			}
			ids = append(ids, d.header.Get("X-Cairn-Delivery"))
		case <-time.After(15 * time.Second):
			t.Fatalf("%d deliveries", len(ids))
		}
	}
	if ids[0] == "" || ids[0] != ids[1] {
		t.Errorf("deliveries %v", ids)
	}
	if e, _ := b.st.ExtensionByID(t.Context(), id); strings.Contains(e.Config["secret"], key) {
		t.Error("the secret is stored in clear")
	}
}

func TestPythonExample(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	if _, _, err := sandbox.Interpreter("python3"); err != nil {
		t.Skip(err)
	}
	b := newBench(t, fast)
	if err := b.st.SaveInventory(t.Context(), sampleInventory(time.Now())); err != nil {
		t.Fatal(err)
	}
	raw, _ := packExample(t, "hello-python")
	id := b.install(raw).Extension.ID
	b.enable(id)
	b.waitState(id, StateRunning)
	if v := b.ask(id, "", ""); v != "Serveurs : 1" {
		t.Errorf("page: %q", v)
	}
}

// --- packing --------------------------------------------------------------------

func TestPackSignInstall(t *testing.T) {
	t.Parallel()
	a, _ := newAdmin(t)
	dir := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(body), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	write(ManifestFile, string(manifestJSON(t, probeManifest())))
	if _, _, _, err := Pack(dir); err == nil {
		t.Error("packed without its program")
	}
	write("bin/probe.exe", "x")
	_, raw, sum, err := Pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, again, _, _ := Pack(dir); !bytes.Equal(raw, again) {
		t.Error("the same files give two archives")
	}
	keyFile := filepath.Join(t.TempDir(), "key")
	pub, err := NewKey(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewKey(keyFile); err == nil {
		t.Error("an existing key is overwritten")
	}
	if fi, _ := os.Stat(keyFile); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("key: %v", fi.Mode())
	}
	key, err := ReadKey(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if encodeKey(key.Public().(ed25519.PublicKey)) != pub {
		t.Error("another key comes back")
	}
	sig, err := Sign(key, sum)
	if err != nil {
		t.Fatal(err)
	}
	in, err := a.Install(t.Context(), "keny", Offer{Archive: bytes.NewReader(raw), Signature: sig, Source: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := Package(in.Extension, "1.0.0"); p.SignedBy != pub {
		t.Errorf("signed by %q", p.SignedBy)
	}
	write(".env", "TOKEN=x")
	if _, _, _, err := Pack(dir); err == nil || !strings.Contains(err.Error(), ".env") {
		t.Errorf("hidden file: %v", err)
	}
	if _, err := ReadKey(filepath.Join(dir, ManifestFile)); err == nil {
		t.Error("a manifest read as a key")
	}
}

func TestCheckLink(t *testing.T) {
	for _, ok := range []string{"", "history", "a/b?q=1", "?page=2"} {
		if err := checkLink(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"/", "//evil.net", "https://evil.net", "javascript:alert(1)", "../../reglages", "a/../../b", "%2e%2e/x", "a#b", `a"b`, `\\evil`, strings.Repeat("a", 2000)} {
		if err := checkLink(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// --- GitHub ------------------------------------------------------------------------

func TestParseGitHub(t *testing.T) {
	for in, want := range map[string]string{
		"github:a/b": "a/b@", "a/b": "a/b@", "a/b@v1.0.0": "a/b@v1.0.0", "https://github.com/a/b": "a/b@", "https://github.com/a/b.git": "a/b@", "https://github.com/a/b/": "a/b@",
		"https://github.com/a/b/releases/latest": "a/b@", "https://github.com/a/b/releases/tag/v1.0.0": "a/b@v1.0.0",
	} {
		repo, tag, ok := ParseGitHub(in)
		if !ok || repo+"@"+tag != want {
			t.Errorf("%q: %q %q %t", in, repo, tag, ok)
		}
	}
	for _, bad := range []string{"", "a", "a/b/c", "../b", "a/..", "https://gitlab.com/a/b", "http://github.com/a/b", "a/b@v 1", "a/b?x", "https://github.com/a/b/tree/main"} {
		if repo, _, ok := ParseGitHub(bad); ok {
			t.Errorf("%q read as %q", bad, repo)
		}
	}
}

func TestPickArchive(t *testing.T) {
	list := func(names ...string) (l []asset) {
		for _, n := range names {
			l = append(l, asset{Name: n})
		}
		return l
	}
	for _, c := range []struct {
		in   []asset
		want string
	}{
		{list("x-linux-amd64.tar.gz", "x-linux-arm64.tar.gz", "x.zip"), "x-linux-arm64.tar.gz"},
		{list("x.tar.gz", "x-linux-arm64.tar.gz"), "x-linux-arm64.tar.gz"},
		{list("x.tar.gz", "x.tar.gz.sig"), "x.tar.gz"},
		{list("x.tar.gz", "x-linux-amd64.tar.gz"), "x.tar.gz"},
		{list("x-linux-amd64.tar.gz"), ""}, {list("x.tar.gz", "y.tar.gz"), ""}, {nil, ""},
	} {
		if got, err := pickArchive(c.in, "linux", "arm64"); got.Name != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%v: %q %v", c.in, got.Name, err)
		}
	}
}

// TestGitHubRelease: checksums and signatures published next to the archive
// count, and a redirection never leaves GitHub.
func TestGitHubRelease(t *testing.T) {
	t.Parallel()
	a, _ := newAdmin(t)
	raw := archiveOf(t, file{name: ManifestFile, body: manifestJSON(t, probeManifest())}, file{name: "bin/probe.exe", body: []byte("x")})
	_, key, _ := ed25519.GenerateKey(nil)
	sig, _ := Sign(key, sha(raw))
	sums := sha(raw) + "  probe.tar.gz\n"
	assets := []string{"probe.tar.gz", "probe.tar.gz.sig", "SHA256SUMS"}
	var agents []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agents = append(agents, r.UserAgent())
		switch r.URL.Path {
		case "/repos/a/limited/releases/latest":
			w.WriteHeader(http.StatusForbidden)
		case "/repos/a/b/releases/latest":
			var l []map[string]string
			for _, n := range assets {
				l = append(l, map[string]string{"name": n, "browser_download_url": srv.URL + "/" + n})
			}
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.0.0", "assets": l})
		case "/probe.tar.gz":
			w.Write(raw)
		case "/probe.tar.gz.sig":
			w.Write(sig)
		case "/SHA256SUMS":
			io.WriteString(w, sums)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := &GitHub{API: srv.URL, Client: srv.Client()}
	for repo, want := range map[string]string{"a/limited": "réessaie dans une heure", "a/none": "ne connaît pas"} {
		if _, err := g.Release(t.Context(), repo, ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", repo, err)
		}
	}
	sums = strings.Repeat("0", 64) + "  probe.tar.gz\n"
	if _, err := a.InstallGitHub(t.Context(), g, "keny", "a/b", "", "", false); err == nil {
		t.Error("wrong SHA256SUMS accepted")
	}
	sums = "nothing here\n"
	if _, err := a.InstallGitHub(t.Context(), g, "keny", "a/b", "", "", false); err == nil {
		t.Error("SHA256SUMS without the archive accepted")
	}
	sums = sha(raw) + "  probe.tar.gz\n"
	if _, err := a.InstallGitHub(t.Context(), g, "keny", "a/b", "", "org.cairn.other", false); err == nil {
		t.Error("another extension accepted as an update")
	}
	in, err := a.InstallGitHub(t.Context(), g, "keny", "a/b", "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if RepoOf(in.Extension) != "a/b" {
		t.Errorf("repository %q", RepoOf(in.Extension))
	}
	if rel, err := g.Newer(t.Context(), in.Extension); rel != nil || err != nil {
		t.Errorf("newer than itself: %v %v", rel, err)
	}
	if slices.ContainsFunc(agents, func(a string) bool { return a != "cairn" }) {
		t.Errorf("user agents %v", agents)
	}
	req := httptest.NewRequest(http.MethodGet, "https://evil.net/x", nil)
	check := (&GitHub{}).client().CheckRedirect
	if check(req, nil) == nil {
		t.Error("followed out of GitHub")
	}
	for _, u := range []string{"http://github.com/x", "https://githubusercontent.com.evil.net/x"} {
		if check(httptest.NewRequest(http.MethodGet, u, nil), nil) == nil {
			t.Errorf("%s followed", u)
		}
	}
	if err := check(httptest.NewRequest(http.MethodGet, "https://release-assets.githubusercontent.com/x", nil), nil); err != nil {
		t.Error(err)
	}
}
