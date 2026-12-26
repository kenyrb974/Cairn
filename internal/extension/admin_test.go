package extension

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// newAdmin has no supervisor: nothing runs.
func newAdmin(t *testing.T) (*Admin, *memory.Store) {
	st := memory.New()
	return &Admin{Store: st, Dir: filepath.Join(t.TempDir(), "ext"), Version: "0.3.0", Secrets: &secret.Box{Env: strings.Repeat("k", 40)}}, st
}

func offer(raw []byte) Offer {
	return Offer{Archive: bytes.NewReader(raw), Source: "test", AllowUnsigned: true}
}

func sha(raw []byte) string { s := sha256.Sum256(raw); return hex.EncodeToString(s[:]) }

func TestHostileArchives(t *testing.T) {
	t.Parallel()
	good := file{name: ManifestFile, body: manifestJSON(t, probeManifest())}
	bin := file{name: "bin/probe.exe", body: []byte("x")}
	bomb := func() []byte { // 300 MiB of zeros in about 300 KiB
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		tw := tar.NewWriter(zw)
		_ = tw.WriteHeader(&tar.Header{Name: "zeros", Size: 300 << 20, Mode: 0o644})
		chunk := make([]byte, 1<<20)
		for range 300 {
			_, _ = tw.Write(chunk)
		}
		_ = tw.Close()
		_ = zw.Close()
		return buf.Bytes()
	}()
	many := []file{good, bin}
	for i := range maxFiles {
		many = append(many, file{name: "f/" + itoa(i)})
	}
	whole := archiveOf(t, good, bin)
	for name, raw := range map[string][]byte{
		"parent folder":          archiveOf(t, good, bin, file{name: "../evil", body: []byte("x")}),
		"parent folder inside":   archiveOf(t, good, bin, file{name: "bin/../../evil", body: []byte("x")}),
		"absolute path":          archiveOf(t, good, bin, file{name: "/tmp/evil", body: []byte("x")}),
		"windows path":           archiveOf(t, good, bin, file{name: `..\evil`, body: []byte("x")}),
		"windows drive":          archiveOf(t, good, bin, file{name: `C:evil`, body: []byte("x")}),
		"windows device":         archiveOf(t, good, bin, file{name: `bin/NUL.txt`, body: []byte("x")}),
		"symbolic link":          archiveOf(t, good, bin, file{name: "l", typ: tar.TypeSymlink, link: "/etc/passwd"}),
		"link then file in it":   archiveOf(t, file{name: "d", typ: tar.TypeSymlink, link: "/tmp"}, file{name: "d/evil", body: []byte("x")}, good, bin),
		"hard link":              archiveOf(t, good, bin, file{name: "l", typ: tar.TypeLink, link: "bin/probe.exe"}),
		"device":                 archiveOf(t, good, bin, file{name: "l", typ: tar.TypeChar}),
		"pipe":                   archiveOf(t, good, bin, file{name: "l", typ: tar.TypeFifo}),
		"file twice":             archiveOf(t, good, bin, bin),
		"file twice, other case": archiveOf(t, good, bin, file{name: "BIN/probe.EXE", body: []byte("y")}),
		"bomb":                   bomb,
		"too many files":         archiveOf(t, many...),
		"cut short":              whole[:len(whole)/2],
		"not an archive":         []byte("hello"),
		"empty":                  nil,
		"no manifest":            archiveOf(t, bin),
		"manifest not at root":   archiveOf(t, file{name: "x/" + ManifestFile, body: good.body}, bin),
		"program missing":        archiveOf(t, good),
		"invalid manifest":       archiveOf(t, file{name: ManifestFile, body: []byte(`{"manifest_version":1}`)}, bin),
	} {
		a, st := newAdmin(t)
		parent := filepath.Dir(a.Dir)
		if _, err := a.Install(t.Context(), "keny", offer(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if list, _ := st.Extensions(t.Context()); len(list) != 0 {
			t.Errorf("%s: recorded", name)
		}
		// Nothing outside, no leftover.
		if e, _ := os.ReadDir(parent); len(e) != 1 {
			t.Errorf("%s: files outside: %v", name, e)
		}
		if e, _ := filepath.Glob(filepath.Join(a.Dir, "staging-*")); len(e) != 0 {
			t.Errorf("%s: leftovers: %v", name, e)
		}
	}
	if _, err := os.Stat("/tmp/evil"); err == nil {
		t.Error("/tmp/evil was written")
	}
}

func TestInstallChecksSumAndSignature(t *testing.T) {
	t.Parallel()
	a, st := newAdmin(t)
	raw := archiveOf(t, file{name: ManifestFile, body: manifestJSON(t, probeManifest())}, file{name: "bin/probe.exe", body: []byte("x")})
	pub, key, _ := ed25519.GenerateKey(nil)
	_ = pub
	sig, err := Sign(key, sha(raw))
	if err != nil {
		t.Fatal(err)
	}
	try := func(o Offer) error {
		o.Archive = bytes.NewReader(raw)
		_, err := a.Install(t.Context(), "keny", o)
		return err
	}
	if err := try(Offer{}); !errors.Is(err, ErrUnsigned) {
		t.Errorf("unsigned: %v", err)
	}
	if err := try(Offer{AllowUnsigned: true, SHA256: strings.Repeat("0", 64)}); err == nil {
		t.Error("wrong sum accepted")
	}
	wrong, _ := Sign(key, sha([]byte("other")))
	if err := try(Offer{Signature: wrong, AllowUnsigned: true}); err == nil {
		t.Error("signature of another archive accepted, even with AllowUnsigned")
	}
	if err := try(Offer{Signature: []byte("{}"), AllowUnsigned: true}); err == nil {
		t.Error("unreadable signature accepted")
	}
	if err := try(Offer{Signature: sig, SHA256: strings.ToUpper(sha(raw))}); err != nil {
		t.Fatal(err)
	}
	e, _ := st.ExtensionByID(t.Context(), probeID)
	if e.Enabled || !e.GrantedAt.IsZero() || len(e.Granted) != 0 || e.Packages[0].SignedBy == "" {
		t.Errorf("after install: %+v", e)
	}
	if fi, err := os.Stat(filepath.Join(a.packageDir(probeID, "1.0.0"), "bin", "probe.exe")); err != nil || runtime.GOOS != "windows" && fi.Mode()&(os.ModeSetuid|0o022) != 0 { // Windows has no such modes
		t.Errorf("program: %v %v", fi, err)
	}

	// Updates must carry the same signature.
	next := archiveOf(t, file{name: ManifestFile, body: manifestJSON(t, probeManifest(version("1.1.0")))}, file{name: "bin/probe.exe", body: []byte("y")})
	if _, err := a.Install(t.Context(), "keny", offer(next)); err == nil {
		t.Error("unsigned update of a signed extension accepted")
	}
	_, other, _ := ed25519.GenerateKey(nil)
	forged, _ := Sign(other, sha(next))
	if _, err := a.Install(t.Context(), "keny", Offer{Archive: bytes.NewReader(next), Signature: forged}); err == nil {
		t.Error("update signed with another key accepted")
	}
	same, _ := Sign(key, sha(next))
	if _, err := a.Install(t.Context(), "keny", Offer{Archive: bytes.NewReader(next), Signature: same}); err != nil {
		t.Error(err)
	}
	if _, err := a.Install(t.Context(), "keny", Offer{Archive: bytes.NewReader(raw), Signature: sig}); err == nil {
		t.Error("older version accepted as an update")
	}

	// Each attempt that reached the disk is in the audit log, by name.
	log, _ := st.ListAudit(t.Context(), store.AuditFilter{Target: "extension:" + probeID})
	if len(log) != 4 || log[0].Action != "extension.update" || log[0].Step != store.StepDone || log[0].Actor != "keny" {
		t.Errorf("audit: %+v", log)
	}
}

func TestIncompatibleRefused(t *testing.T) {
	t.Parallel()
	a, _ := newAdmin(t)
	for _, edit := range []func(*Manifest){
		func(m *Manifest) { m.Compatibility.APIVersion = "v9" },
		func(m *Manifest) { m.Compatibility.Cairn = ">=2.0.0" },
	} {
		raw := archiveOf(t, file{name: ManifestFile, body: manifestJSON(t, probeManifest(edit))}, file{name: "bin/probe.exe", body: []byte("x")})
		if _, err := a.Install(t.Context(), "keny", offer(raw)); !errors.Is(err, ErrIncompatible) {
			t.Errorf("got %v", err)
		}
	}
}

func TestApproval(t *testing.T) {
	t.Parallel()
	a, st := newAdmin(t)
	pack := func(edit ...func(*Manifest)) []byte {
		return archiveOf(t, file{name: ManifestFile, body: manifestJSON(t, probeManifest(edit...))}, file{name: "bin/probe.exe", body: []byte("x")})
	}
	mustInstall := func(raw []byte) *Installed {
		t.Helper()
		in, err := a.Install(t.Context(), "keny", offer(raw))
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	mustInstall(pack())
	ctx := t.Context()
	for name, approved := range map[string][]string{
		"none": nil, "part": {PermPage}, "more": {PermPage, PermInfra, PermCustomers},
	} {
		if err := a.Enable(ctx, "keny", probeID, "1.0.0", approved); !errors.Is(err, ErrPermissions) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := a.Enable(ctx, "keny", probeID, "0.9.0", []string{PermPage, PermInfra}); err == nil {
		t.Error("approval of a version that was not shown")
	}
	if err := a.Enable(ctx, "keny", probeID, "1.0.0", []string{PermPage, PermInfra}); err != nil {
		t.Fatal(err)
	}

	// Same permissions: the update applies. More: it waits.
	if in := mustInstall(pack(version("1.1.0"))); len(in.NewPermissions) != 0 || in.Extension.Version != "1.1.0" || !in.Extension.Trial || in.Extension.Previous != "1.0.0" {
		t.Errorf("update: %+v", in.Extension)
	}
	in := mustInstall(pack(version("1.2.0"), perms(PermInfra, PermCustomers)))
	if !slices.Equal(in.NewPermissions, []string{PermCustomers}) || in.Extension.Version != "1.1.0" || in.Extension.Pending != "1.2.0" || slices.Contains(in.Extension.Granted, PermCustomers) {
		t.Errorf("update with more permissions: %+v", in.Extension)
	}
	if err := a.Enable(ctx, "keny", probeID, "1.2.0", []string{PermPage, PermInfra}); !errors.Is(err, ErrPermissions) {
		t.Errorf("approval with the old permissions: %v", err)
	}
	if err := a.Enable(ctx, "keny", probeID, "1.2.0", []string{PermPage, PermInfra, PermCustomers}); err != nil {
		t.Fatal(err)
	}
	e, _ := st.ExtensionByID(ctx, probeID)
	if e.Version != "1.2.0" || e.Pending != "" || !slices.Contains(e.Granted, PermCustomers) {
		t.Errorf("approved: %+v", e)
	}
	if err := a.Rollback(ctx, "keny", probeID, false); err != nil {
		t.Fatal(err)
	}
	if e, _ = st.ExtensionByID(ctx, probeID); e.Version != "1.1.0" || slices.Contains(e.Granted, PermCustomers) {
		t.Errorf("rollback keeps the wider permissions: %+v", e)
	}
	if err := a.Rollback(ctx, "keny", probeID, false); err == nil {
		t.Error("second rollback accepted")
	}

	if err := a.Uninstall(ctx, "keny", probeID); err == nil {
		t.Error("uninstalled while enabled")
	}
	if err := a.Disable(ctx, "keny", probeID); err != nil {
		t.Fatal(err)
	}
	_ = st.SetExtensionData(ctx, probeID, "k", []byte(`1`), storageQuota)
	if err := a.Uninstall(ctx, "keny", probeID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.Dir, "packages", probeID)); !os.IsNotExist(err) {
		t.Errorf("files left: %v", err)
	}
	if keys, _ := st.ExtensionKeys(ctx, probeID, "", 10); len(keys) != 0 {
		t.Errorf("data left: %v", keys)
	}
	if err := a.Uninstall(ctx, "keny", "../.."); err == nil {
		t.Error("path accepted as an id")
	}
}

func TestDependencies(t *testing.T) {
	t.Parallel()
	a, _ := newAdmin(t)
	ctx := t.Context()
	put := func(edit ...func(*Manifest)) {
		t.Helper()
		raw := archiveOf(t, file{name: ManifestFile, body: manifestJSON(t, probeManifest(edit...))}, file{name: "bin/probe.exe", body: []byte("x")})
		if _, err := a.Install(ctx, "keny", offer(raw)); err != nil {
			t.Fatal(err)
		}
	}
	const child = "org.cairn.child"
	all := []string{PermInfra, PermPage}
	put(id(child), func(m *Manifest) { m.Dependencies = []Dependency{{ID: probeID, Version: "^1.1.0"}} })
	if err := a.Enable(ctx, "keny", child, "1.0.0", all); err == nil {
		t.Error("enabled without its dependency")
	}
	put()
	if err := a.Enable(ctx, "keny", child, "1.0.0", all); err == nil {
		t.Error("enabled with a dependency too old")
	}
	put(version("1.1.0"))
	if err := a.Enable(ctx, "keny", child, "1.0.0", all); err == nil {
		t.Error("enabled with a dependency that is off")
	}
	if err := errors.Join(a.Enable(ctx, "keny", probeID, "1.1.0", all), a.Enable(ctx, "keny", child, "1.0.0", all)); err != nil {
		t.Fatal(err)
	}
	if err := a.Disable(ctx, "keny", probeID); err == nil || !strings.Contains(err.Error(), child) {
		t.Errorf("dependency disabled: %v", err)
	}
	if err := errors.Join(a.Disable(ctx, "keny", child), a.Disable(ctx, "keny", probeID)); err != nil {
		t.Error(err)
	}
}

func TestRelations(t *testing.T) {
	t.Parallel()
	a, st := newAdmin(t)
	ctx := t.Context()
	const other = "org.cairn.other"
	install := func(edit ...func(*Manifest)) error {
		raw := archiveOf(t, file{name: ManifestFile, body: manifestJSON(t, probeManifest(edit...))}, file{name: "bin/probe.exe", body: []byte("x")})
		_, err := a.Install(ctx, "keny", offer(raw))
		return err
	}
	enable := func(id, v string) error { return a.Enable(ctx, "keny", id, v, []string{PermInfra, PermPage}) }
	refused := func(what string, err error, parts ...string) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: accepted", what)
			return
		}
		for _, p := range parts {
			if !strings.Contains(err.Error(), p) {
				t.Errorf("%s: %q does not say %q", what, err, p)
			}
		}
	}
	ok := func(errs ...error) {
		t.Helper()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	optional := func(m *Manifest) { m.Dependencies = []Dependency{{ID: probeID, Version: "^1.0.0", Optional: true}} }
	clash := func(m *Manifest) { m.Conflicts = []Conflict{{ID: probeID, Version: ">=1.5.0", Reason: "same page"}} }

	// Works alone, and does not keep the other from stopping.
	ok(install(id(other), optional), enable(other, "1.0.0"), install(), enable(probeID, "1.0.0"), a.Disable(ctx, "keny", probeID), enable(probeID, "1.0.0"))

	// An update that another one does not fit is refused, and changes nothing.
	refused("update a dependent cannot follow", install(version("2.0.0")), other, "^1.0.0")
	if e, err := st.ExtensionByID(ctx, probeID); err != nil || e.Version != "1.0.0" || len(e.Packages) != 1 {
		t.Errorf("after a refused update: %+v, %v", e, err)
	}
	ok(a.Disable(ctx, "keny", other), install(version("2.0.0")))
	refused("optional dependency of another version", enable(other, "1.0.0"), probeID, "2.0.0")

	// A conflict counts whichever of the two is enabled last.
	ok(install(id(other), version("1.1.0"), clash))
	refused("conflict", enable(other, "1.1.0"), probeID, "same page")
	ok(a.Disable(ctx, "keny", probeID), enable(other, "1.1.0"))
	refused("conflict, seen from the other side", enable(probeID, "2.0.0"), other, "same page")
	// It is only with some versions.
	if err := checkRelations(probeManifest(version("1.4.0")), must(st.Extensions(ctx))(t)); err != nil {
		t.Errorf("version out of the conflict: %v", err)
	}
}

func must[T any](v T, err error) func(testing.TB) T {
	return func(t testing.TB) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func TestForgetSecret(t *testing.T) {
	t.Parallel()
	a, st := newAdmin(t)
	ctx := t.Context()
	put := func(edit ...func(*Manifest)) {
		t.Helper()
		raw := archiveOf(t, file{name: ManifestFile, body: manifestJSON(t, probeManifest(edit...))}, file{name: "bin/probe.exe", body: []byte("x")})
		if _, err := a.Install(ctx, "keny", offer(raw)); err != nil {
			t.Fatal(err)
		}
	}
	key := ConfigField{Key: "key", Label: "API key", Type: "secret", Required: true}
	put(func(m *Manifest) {
		m.Config = []ConfigField{key, {Key: "old", Label: "Old key", Type: "secret"}, {Key: "n", Label: "Number", Type: "number"}}
	})
	if err := errors.Join(a.Configure(ctx, "keny", probeID, map[string]string{"key": "s3cret", "old": "0ld", "n": "4"}),
		a.Enable(ctx, "keny", probeID, "1.0.0", []string{PermInfra, PermPage})); err != nil {
		t.Fatal(err)
	}
	put(version("1.1.0"), func(m *Manifest) { m.Config = []ConfigField{key} })
	record := func() store.Extension { t.Helper(); return must(st.ExtensionByID(ctx, probeID))(t) }
	if got, want := Secrets(record()), []Secret{{Key: "key", Label: "API key", Required: true}, {Key: "old", Label: "Old key", Unused: true}}; !slices.Equal(got, want) {
		t.Errorf("secrets %+v, want %+v", got, want)
	}
	before := runKey(record())
	for _, k := range []string{"key", "n", "nothing"} { // required, not a secret, unknown
		if err := a.ForgetSecret(ctx, "keny", probeID, k); err == nil {
			t.Errorf("%s: erased", k)
		}
	}
	if err := a.ForgetSecret(ctx, "keny", probeID, "old"); err != nil {
		t.Fatal(err)
	}
	e := record()
	if e.Config["old"] != "" || e.Config["key"] == "" || e.Config["n"] != "4" {
		t.Errorf("config after: %v", e.Config)
	}
	if runKey(e) == before {
		t.Error("a running extension would keep the secret")
	}
	if err := errors.Join(a.Disable(ctx, "keny", probeID), a.ForgetSecret(ctx, "keny", probeID, "key")); err != nil {
		t.Fatal(err)
	}
	if e := record(); len(Secrets(e)) != 0 {
		t.Errorf("left: %v", Secrets(e))
	}
	if err := a.Enable(ctx, "keny", probeID, "1.1.0", []string{PermInfra, PermPage}); err == nil {
		t.Error("enabled without its required secret")
	}
}

func TestConfigure(t *testing.T) {
	t.Parallel()
	a, st := newAdmin(t)
	ctx := t.Context()
	m := probeManifest(func(m *Manifest) {
		m.Config = []ConfigField{{Key: "key", Label: "API key", Type: "secret", Required: true}, {Key: "n", Label: "Number", Type: "number", Default: "5"},
			{Key: "url", Label: "Address", Type: "url"}}
	})
	raw := archiveOf(t, file{name: ManifestFile, body: manifestJSON(t, m)}, file{name: "bin/probe.exe", body: []byte("x")})
	if _, err := a.Install(ctx, "keny", offer(raw)); err != nil {
		t.Fatal(err)
	}
	if err := a.Enable(ctx, "keny", probeID, "1.0.0", m.Permissions); err == nil {
		t.Error("enabled without a required setting")
	}
	for _, bad := range []map[string]string{{"n": "abc"}, {"url": "file:///etc/passwd"}, {"url": "http://u:p@h/"}, {"other": "x"}, {"key": ""}} {
		if err := a.Configure(ctx, "keny", probeID, bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if err := a.Configure(ctx, "keny", probeID, map[string]string{"key": "s3cret", "url": "http://10.0.0.5:9090"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Configure(ctx, "keny", probeID, map[string]string{"key": "", "n": "7"}); err != nil { // the secret stays
		t.Fatal(err)
	}
	e, _ := st.ExtensionByID(ctx, probeID)
	if strings.Contains(e.Config["key"], "s3cret") {
		t.Error("secret stored in clear")
	}
	got, err := openConfig(m, e, a.Secrets)
	if err != nil || got["key"] != "s3cret" || got["n"] != "7" || got["url"] != "http://10.0.0.5:9090" {
		t.Errorf("config: %v %v", got, err)
	}
	// Sealed for this extension: another one cannot take it.
	thief := e
	thief.ID = "org.cairn.thief"
	if _, err := openConfig(m, thief, a.Secrets); err == nil {
		t.Error("another extension opened the secret")
	}
	log, _ := st.ListAudit(ctx, store.AuditFilter{})
	for _, l := range log {
		if strings.Contains(l.Detail, "s3cret") {
			t.Error("secret in the audit log")
		}
	}
}
