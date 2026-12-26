package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/extension/sandbox"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == sandbox.LaunchArg { // starting an extension
		sandbox.Launch(os.Args[2:])
	}
	os.Exit(m.Run())
}

const exampleID = "org.cairn.example"

// exampleProgram compiles the demonstration extension once.
var exampleProgram = sync.OnceValues(func() ([]byte, error) {
	if path := os.Getenv("CAIRN_TEST_EXAMPLE"); path != "" { // already built, to run without Go
		return os.ReadFile(path)
	}
	dir, err := os.MkdirTemp("", "example")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "example.exe")
	cmd := exec.Command("go", "build", "-o", out, "../../examples/cairn-extension-example")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if msg, err := cmd.CombinedOutput(); err != nil {
		return msg, err
	}
	return os.ReadFile(out)
})

// exampleArchive packs the demonstration extension for this machine.
func exampleArchive(t testing.TB, edit func(m map[string]any)) (raw []byte, sum string) {
	t.Helper()
	prog, err := exampleProgram()
	if err != nil {
		t.Fatalf("%v\n%s", err, prog)
	}
	manifest, err := os.ReadFile("../../examples/cairn-extension-example/cairn-extension.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	m["runtime"].(map[string]any)["commands"] = map[string]string{runtime.GOOS + "/" + runtime.GOARCH: "example.exe"}
	if edit != nil {
		edit(m)
	}
	manifest, _ = json.Marshal(m)
	dir := t.TempDir()
	for name, b := range map[string][]byte{"cairn-extension.json": manifest, "example.exe": prog} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_, raw, sum, err = extension.Pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	return raw, sum
}

func newVersion(v string, more ...string) func(map[string]any) {
	return func(m map[string]any) {
		m["version"] = v
		for _, p := range more {
			m["permissions"] = append(m["permissions"].([]any), p)
		}
	}
}

// withExtensionManager gives the server what `cairn web` gives it.
func withExtensionManager(t testing.TB, s *Server, st *memory.Store) {
	t.Helper()
	box := &secret.Box{Env: strings.Repeat("k", 40)}
	s.Extensions = &extension.Admin{Store: st, Dir: filepath.Join(t.TempDir(), "ext"), Version: "0.3.0", Secrets: box}
	timing := extension.DefaultTiming
	timing.Poll, timing.Trial, timing.Stop = 50*time.Millisecond, 300*time.Millisecond, time.Second
	s.Running = &extension.Supervisor{Store: st, Dir: s.Extensions.Dir, Version: "0.3.0", Secrets: box, Zone: "Europe/Paris", Timing: timing, Portal: st,
		Logf: func(string, ...any) {}}
	s.Extensions.Wake, s.Extensions.Cut = s.Running.Wake, s.Running.Cut
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Running.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func needSandbox(t *testing.T) {
	t.Helper()
	if _, err := sandbox.Check(); err != nil {
		if os.Getenv("CAIRN_TEST_SANDBOX") == "required" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
}

// send posts the installation form.
func (b *browser) send(fields map[string]string, files map[string][]byte) (*http.Response, string) {
	b.t.Helper()
	_, page := b.get(extensionsPath)
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	m.WriteField("csrf", csrfRe.FindStringSubmatch(page)[1])
	for k, v := range fields {
		m.WriteField(k, v)
	}
	for k, v := range files {
		f, _ := m.CreateFormFile(k, k+".tar.gz")
		f.Write(v)
	}
	m.Close()
	req := httptest.NewRequest(http.MethodPost, "http://cairn.test"+extensionsPath, &body)
	req.Header.Set("Content-Type", m.FormDataContentType())
	req.Header.Set("Origin", "http://cairn.test")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: b.cookie})
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	return rec.Result(), rec.Body.String()
}

func (b *browser) install(raw []byte) *http.Response {
	b.t.Helper()
	res, body := b.send(map[string]string{"unsigned": "1"}, map[string][]byte{"archive": raw})
	if res.StatusCode != http.StatusSeeOther {
		b.t.Fatalf("installation: %d %s", res.StatusCode, tagRe.ReplaceAllString(body, ""))
	}
	return res
}

var hiddenRe = regexp.MustCompile(`name="(version|permission)" value="([^"]*)"`)

// approve sends the approval form as the page shows it.
func (b *browser) approve(id string) (*http.Response, string) {
	b.t.Helper()
	page := extensionsPath + "/" + id + "/approuver"
	_, body := b.get(page)
	form := url.Values{}
	for _, m := range hiddenRe.FindAllStringSubmatch(body, -1) {
		form.Add(m[1], m[2])
	}
	return b.post(page, page, form)
}

func waitVersion(t *testing.T, st *memory.Store, id, version string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		all, _ := st.ExtensionStatuses(context.Background())
		s := all[id]
		if s.State == extension.StateRunning && s.Version == version {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s %s: %s %s %q", id, version, s.State, s.Version, s.Detail)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// checkExampleForm uses the second page of the example, and its form.
func checkExampleForm(t *testing.T, s *Server, st *memory.Store, h http.Handler, b *browser) {
	t.Helper()
	const notes = "/extensions/" + exampleID + "/notes"
	_, body := b.get(notes)
	if !strings.Contains(body, `href="`+notes+`" title="Exemple Cairn" aria-current="page"`) || strings.Count(body, `aria-current="page"`) != 1 {
		t.Error("the second page is not in the menu, or not marked")
	}
	if !strings.Contains(body, "Ajouter la note") || !strings.Contains(body, `name="champ.until"`) {
		t.Fatal("no form")
	}
	send := func(who *browser, v url.Values) (*http.Response, string) {
		v.Set("formulaire", "add")
		return who.post("/compte", notes, v)
	}
	for name, c := range map[string]struct {
		v    url.Values
		want string
	}{
		"empty":        {url.Values{"champ.about": {"server"}}, "Ce champ est obligatoire."},
		"other choice": {url.Values{"champ.about": {"root"}, "champ.text": {"abc"}}, "Choisis dans la liste."},
		"bad date":     {url.Values{"champ.about": {"server"}, "champ.until": {"demain"}, "champ.text": {"abc"}}, "Écris une date."},
		"its own rule": {url.Values{"champ.about": {"server"}, "champ.text": {"é"}}, "Écris au moins trois lettres."},
	} {
		if res, body := send(b, c.v); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d without %q", name, res.StatusCode, c.want)
		}
	}
	if _, body := send(b, url.Values{"champ.about": {"other"}, "champ.until": {"demain"}, "champ.text": {"<b>garde-moi</b>"}}); !strings.Contains(body, "&lt;b&gt;garde-moi&lt;/b&gt;</textarea>") || !strings.Contains(body, `value="other" selected`) {
		t.Error("what was typed is lost, or is not escaped")
	}
	res, _ := send(b, url.Values{"champ.about": {"server"}, "champ.text": {"mot-de-la-note"}, "champ.admin": {"1"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != notes {
		t.Fatalf("sent: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, body := b.get(notes); !strings.Contains(body, "Note ajoutée.") || !strings.Contains(body, "mot-de-la-note") {
		t.Error("the note is not there")
	}
	if log := auditText(t, st); !strings.Contains(log, "extension.form") || strings.Contains(log, "mot-de-la-note") {
		t.Error("the audit log misses the form, or holds what was typed")
	}
	if res, _ := b.do(http.MethodPost, notes, url.Values{"formulaire": {"add"}, "champ.about": {"server"}, "champ.text": {"abc"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("without the token of the session: %d", res.StatusCode)
	}
	if res, _ := b.post("/compte", notes, url.Values{"formulaire": {"nope"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("unknown form: %d", res.StatusCode)
	}
	// Staff reads the servers, so sees the page, but cannot act on them.
	staff := loginAs(t, st, h, "lectrice", store.RoleStaff)
	if res, body := staff.get(notes); res.StatusCode != 200 || strings.Contains(body, "Ajouter la note") || !strings.Contains(body, "Ton compte ne permet pas") {
		t.Errorf("reader: %d, or a button that does nothing", res.StatusCode)
	}
	if res, _ := send(staff, url.Values{"champ.about": {"server"}, "champ.text": {"abc"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("reader sends: %d", res.StatusCode)
	}
	checkExampleRight(t, st, b, staff)
}

// checkExampleRight: nobody but administrators, then one role, then nobody.
func checkExampleRight(t *testing.T, st *memory.Store, admin, staff *browser) {
	t.Helper()
	const page, notes = extensionsPath + "/" + exampleID, "/extensions/" + exampleID + "/notes"
	give := func(want int, rights ...string) {
		t.Helper()
		if res, _ := admin.post(page, page+"/droits", url.Values{"droit": rights}); res.StatusCode != want {
			t.Fatalf("rights %v: %d", rights, res.StatusCode)
		}
	}
	shows := func(want bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, body := staff.get(notes); strings.Contains(body, "Tout effacer") == want {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("form shown: want %t", want)
			}
		}
	}
	clear := url.Values{"formulaire": {"clear"}, "confirmation": {"oui"}}
	_, body := admin.get(notes)
	if !strings.Contains(body, "Tout effacer") {
		t.Error("an administrator lacks a right")
	}
	shows(false)
	staff.post("/compte", notes, clear)
	if _, body := staff.get(notes); !strings.Contains(body, "mot-de-la-note") {
		t.Fatal("cleared without the right")
	}
	give(http.StatusUnprocessableEntity, "clear_notes:root")
	give(http.StatusUnprocessableEntity, "other:staff")
	give(http.StatusSeeOther, "clear_notes:tech")
	if _, body := admin.get(page); !strings.Contains(body, `value="clear_notes:tech" checked`) || strings.Contains(body, `value="clear_notes:staff" checked`) {
		t.Error("the page does not show who holds the right")
	}
	shows(false)
	give(http.StatusSeeOther, "clear_notes:staff")
	shows(true)
	if res, _ := staff.post("/compte", notes, clear); res.StatusCode != http.StatusSeeOther {
		t.Errorf("clear: %d", res.StatusCode)
	}
	if _, body := staff.get(notes); strings.Contains(body, "mot-de-la-note") || !strings.Contains(body, "Notes effacées.") {
		t.Error("not cleared")
	}
	give(http.StatusSeeOther)
	if e, _ := st.ExtensionByID(t.Context(), exampleID); len(e.Rights) != 0 {
		t.Errorf("left: %v", e.Rights)
	}
	if log := auditText(t, st); !strings.Contains(log, "clear_notes : staff") {
		t.Error("the audit log does not say who got the right")
	}
}

// checkExampleHook makes the address in the console, and writes to it from
// outside: without a session.
func checkExampleHook(t *testing.T, st *memory.Store, h http.Handler, b *browser) {
	t.Helper()
	const page = extensionsPath + "/" + exampleID
	if _, body := b.get(page); !strings.Contains(body, "Un logiciel qui envoie des notes") || !strings.Contains(body, "Créer l'adresse") {
		t.Fatal("no address to create")
	}
	if res, _ := b.post(page, page+"/adresse", url.Values{"nom": {"note"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", res.StatusCode)
	}
	_, body := b.get(page)
	path := regexp.MustCompile(`/hooks/org\.cairn\.example/note/[\w-]{43}`).FindString(body)
	if path == "" {
		t.Fatal("the address is not shown")
	}
	if _, body := b.get(page); strings.Contains(body, path) {
		t.Error("the address is shown twice")
	}
	send := func(method, path, body string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if len(w.Result().Cookies()) > 0 {
			t.Error("a cookie for a program")
		}
		return w.Code
	}
	const message = `{"text":"<i>venu d'ailleurs</i>"}`
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", path, message, http.StatusNoContent},
		{"POST", "/admin" + path, message, http.StatusNoContent},
		{"POST", path + "x", message, http.StatusNotFound},
		{"POST", strings.Replace(path, "/note/", "/autre/", 1), message, http.StatusNotFound},
		{"POST", strings.Replace(path, "example", "nothing", 1), message, http.StatusNotFound},
		{"POST", path, "\xff", http.StatusUnsupportedMediaType},
		{"POST", path, strings.Repeat("x", extension.MaxHookBody+1), http.StatusRequestEntityTooLarge},
	} {
		if got := send(c.method, c.path, c.body); got != c.want {
			t.Errorf("%s %.60s: %d, not %d", c.method, c.path, got, c.want)
		}
	}
	if got := send("GET", path, ""); got == http.StatusNoContent {
		t.Error("read with GET")
	}
	if _, body := b.get("/extensions/" + exampleID + "/notes"); !strings.Contains(body, "&lt;i&gt;venu d&#39;ailleurs") {
		t.Error("the message did not become a note")
	}
	if strings.Contains(auditText(t, st), path[len(path)-43:]) {
		t.Error("the audit log holds the secret")
	}
	if res, _ := b.post(page, page+"/fermer-adresse", url.Values{"nom": {"note"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("close: %d", res.StatusCode)
	}
	if got := send("POST", path, message); got != http.StatusNotFound {
		t.Errorf("closed: %d", got)
	}
}

func TestExtensionFromTheConsole(t *testing.T) {
	needSandbox(t)
	s, st, _, h := liveServer(t)
	withExtensionManager(t, s, st)
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	const page = extensionsPath + "/" + exampleID

	if _, body := b.get(extensionsPath); !strings.Contains(body, "Aucune extension installée") {
		t.Error("the empty list says nothing")
	}
	raw, _ := exampleArchive(t, nil)
	if res, body := b.send(nil, map[string][]byte{"archive": raw}); res.StatusCode != 422 || !strings.Contains(body, "pas signée") {
		t.Fatalf("unsigned: %d", res.StatusCode)
	}
	if res, body := b.send(map[string]string{"unsigned": "1"}, map[string][]byte{"archive": []byte("rubbish")}); res.StatusCode != 422 || !strings.Contains(body, "Rien n&#39;a été fait") {
		t.Errorf("rubbish: %d", res.StatusCode)
	}
	if res, _ := b.send(nil, nil); res.StatusCode != 422 {
		t.Errorf("empty form: %d", res.StatusCode)
	}

	// Installed, not started; its page does not exist yet.
	if to := b.install(raw).Header.Get("Location"); to != page+"/approuver" {
		t.Fatalf("after the installation: %s", to)
	}
	if res, _ := b.get("/extensions/" + exampleID); res.StatusCode != 404 {
		t.Errorf("page before approval: %d", res.StatusCode)
	}
	_, ask := b.get(page + "/approuver")
	for _, want := range []string{"Voir les serveurs, les machines", "Envoyer des alertes", "Non signée", "Rien d'autre", "archive.tar.gz"} {
		if !strings.Contains(ask, want) {
			t.Errorf("approval page without %q", want)
		}
	}
	// Someone who approves less, or something else, approves nothing.
	res, _ := b.post(page+"/approuver", page+"/approuver", url.Values{"version": {"1.0.0"}, "permission": {"ui:page"}})
	if e, _ := st.ExtensionByID(t.Context(), exampleID); res.StatusCode != 422 || e.Enabled {
		t.Errorf("wrong approval: %d, enabled=%t", res.StatusCode, e.Enabled)
	}
	if res, body := b.approve(exampleID); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("approval: %d %s", res.StatusCode, tagRe.ReplaceAllString(body, ""))
	}
	waitVersion(t, st, exampleID, "1.0.0")

	// Page, links, widget, menu.
	_, body := b.get("/extensions/" + exampleID)
	for _, want := range []string{"Bonjour ! Cette page vient d", "Page fournie par", `href="/extensions/org.cairn.example/history"`, `aria-current="page"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page without %q", want)
		}
	}
	if _, body := b.get("/extensions/" + exampleID + "/permissions"); !strings.Contains(body, "a été refusé, comme prévu") {
		t.Error("the customers were not refused")
	}
	if res, _ := b.get("/extensions/" + exampleID + "/nowhere"); res.StatusCode != 404 {
		t.Errorf("unknown path: %d", res.StatusCode)
	}
	if _, body := b.get("/extensions/" + exampleID + "/history"); !strings.Contains(body, `<a href="/extensions/org.cairn.example/history" aria-current="page">Événements reçus</a>`) || !strings.Contains(body, `<a href="/extensions/org.cairn.example">Exemple</a>`) {
		t.Error("the tabs are missing")
	}
	if _, body := b.get("/extensions/" + exampleID + "/notes"); strings.Contains(body, "/history") {
		t.Error("the tabs of another page, or a tab in the menu")
	}
	inv, _, err := s.loadInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, body := b.get("/infra/serveurs/" + refURL(inv.Servers[0].Ref)); !strings.Contains(body, "Sur la même machine") || strings.Contains(body, "pas répondu") {
		t.Error("no block on the page of a server")
	}
	if _, body := b.get("/"); !strings.Contains(body, "Exemple") || !strings.Contains(body, `href="/extensions/org.cairn.example"`) {
		t.Error("no widget or menu entry")
	}

	checkExampleForm(t, s, st, h, b)
	checkExampleBlocks(t, b)
	checkExampleHook(t, st, h, b)

	// Settings.
	b.post(page, page+"/reglages", url.Values{"reglage.greeting": {"<b>Salut</b>"}, "reglage.max_suspended": {"0"}})
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, body = b.get("/extensions/" + exampleID); strings.Contains(body, "&lt;b&gt;Salut&lt;/b&gt;") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the new setting never shows")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if strings.Contains(body, "<b>Salut") {
		t.Error("HTML of an extension reaches the page")
	}
	if res, _ := b.post(page, page+"/reglages", url.Values{"reglage.max_suspended": {"many"}}); res.StatusCode != 422 {
		t.Errorf("bad number: %d", res.StatusCode)
	}

	// Who may read what it reads may see it, nobody else.
	addUser(t, st, "books", store.RoleAccountant)
	addUser(t, st, "tech", store.RoleTech)
	for name, want := range map[string]int{"books": 404, "tech": 200} {
		o := &browser{t: t, h: h}
		o.login(name, testPassword)
		if res, _ := o.get("/extensions/" + exampleID); res.StatusCode != want {
			t.Errorf("%s: %d, want %d", name, res.StatusCode, want)
		}
		if _, body := o.get("/"); strings.Contains(body, "/extensions/") != (want == 200) {
			t.Errorf("%s: menu or widget", name)
		}
		if res, _ := o.get(page); res.StatusCode != 403 {
			t.Errorf("%s manages extensions: %d", name, res.StatusCode)
		}
	}

	// An event it could not handle: shown, sent again, forgotten.
	fail := func(ev string) {
		if err := errors.Join(st.QueueEvents(t.Context(), []store.ExtensionEvent{{Key: store.EventKey(exampleID, ev), Extension: exampleID, ID: ev, Type: "server.created",
			Body: `{"id":"` + ev + `","type":"server.created"}`, Seq: 1, State: store.EventWaiting}}),
			st.EndEvent(t.Context(), store.EventKey(exampleID, ev), store.EventFailed, "no <b>room</b>", time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	if _, body := b.get(page); strings.Contains(body, "Mis de côté") {
		t.Error("nothing failed, yet it shows")
	}
	fail("ev1")
	if _, body := b.get(page); !strings.Contains(body, "Mis de côté") || !strings.Contains(body, "no &lt;b&gt;room") {
		t.Error("the failed event does not show")
	}
	if res, _ := b.post(page, page+"/oublier", url.Values{"evenement": {"ev1"}}); res.StatusCode != 303 {
		t.Errorf("forget: %d", res.StatusCode)
	}
	if res, _ := b.post(page, page+"/renvoyer", url.Values{"evenement": {"ev1"}}); res.StatusCode != 422 {
		t.Errorf("sent again once forgotten: %d", res.StatusCode)
	}
	fail("ev2")
	if res, _ := b.post(page, page+"/renvoyer", url.Values{}); res.StatusCode != 303 {
		t.Errorf("send again: %d", res.StatusCode)
	}
	if n, err := st.CountEvents(t.Context(), exampleID, store.EventFailed); err != nil || n != 0 {
		t.Errorf("%d left, %v", n, err)
	}

	// API.
	const api = "/api/v1/extensions/" + exampleID
	full := newToken(t, st, store.PermExtensions, store.PermInfra)
	if code, body := apiGet(t, h, full, api+"/data/summary"); code != 200 || body["servers"] != 5.0 {
		t.Errorf("API: %d %v", code, body)
	}
	if code, _ := apiGet(t, h, full, api+"/data/other"); code != 404 {
		t.Errorf("API, unknown path: %d", code)
	}
	if code, body := apiGet(t, h, full, api); code != 200 || body["state"] != "running" {
		t.Errorf("API, state: %d %v", code, body)
	}
	if code, _ := apiGet(t, h, newToken(t, st, store.PermExtensions), api+"/data/summary"); code != 403 {
		t.Errorf("API without the permission it reads with: %d", code)
	}
	if code, _ := apiGet(t, h, newToken(t, st, store.PermInfra), api+"/data/summary"); code != 403 {
		t.Errorf("API without the extensions permission: %d", code)
	}

	// Update, then one that wants more.
	raw, _ = exampleArchive(t, newVersion("1.1.0"))
	b.install(raw)
	waitVersion(t, st, exampleID, "1.1.0")
	raw, _ = exampleArchive(t, newVersion("1.2.0", "inventory:customers"))
	b.install(raw)
	if _, body := b.get(page + "/approuver"); !strings.Contains(body, "Nouvelle") || !strings.Contains(body, "adresses e-mail") {
		t.Error("the new permission does not stand out")
	}
	if _, body := b.get(page); !strings.Contains(body, "attend ton accord") {
		t.Error("no word of the waiting update")
	}
	waitVersion(t, st, exampleID, "1.1.0")
	if _, body := b.get("/extensions/" + exampleID + "/history"); !strings.Contains(body, "Événements reçus") {
		t.Error("the former version no longer answers")
	}

	// Back, off, gone.
	b.post(page, page+"/revenir", url.Values{"donnees": {"1"}})
	waitVersion(t, st, exampleID, "1.0.0")
	if res, _ := b.post(page, page+"/desinstaller", url.Values{"confirm": {exampleID}}); res.StatusCode != 422 {
		t.Errorf("uninstalled while on: %d", res.StatusCode)
	}
	b.post(page, page+"/revoquer", url.Values{})
	if res, _ := b.get("/extensions/" + exampleID); res.StatusCode != 404 {
		t.Errorf("page after the revocation: %d", res.StatusCode)
	}
	if res, _ := b.post(page, page+"/activer", url.Values{}); res.Header.Get("Location") != page+"/approuver" {
		t.Error("a revoked extension starts without a new approval")
	}
	if res, _ := b.post(page, page+"/desinstaller", url.Values{"confirm": {"yes"}}); res.StatusCode != 422 {
		t.Errorf("uninstalled without confirmation: %d", res.StatusCode)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if res, _ := b.post(page, page+"/desinstaller", url.Values{"confirm": {exampleID}}); res.StatusCode == http.StatusSeeOther {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cannot uninstall")
		}
	}
	if list, _ := st.Extensions(t.Context()); len(list) != 0 {
		t.Error("still there")
	}
	ev, _ := st.ListAudit(t.Context(), store.AuditFilter{Target: "extension:" + exampleID, Limit: 100})
	var acts []string
	for _, e := range ev {
		if e.Step == store.StepDone && e.Actor == "keny" {
			acts = append(acts, e.Action)
		}
	}
	for _, want := range []string{"install", "enable", "configure", "update", "rollback", "revoke", "uninstall"} {
		if !slices.Contains(acts, "extension."+want) {
			t.Errorf("audit log without %s: %v", want, acts)
		}
	}
}

// A page in English shows no French but what the extension wrote.
func TestExtensionSecrets(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.Extensions = &extension.Admin{Store: st, Dir: filepath.Join(t.TempDir(), "ext"), Version: "0.3.0", Secrets: &secret.Box{Env: strings.Repeat("k", 40)}}
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	raw, _ := exampleArchive(t, func(m map[string]any) {
		m["config"] = append(m["config"].([]any), map[string]any{"key": "token", "label": "Jeton <de> test", "type": "secret"})
		m["dependencies"] = []any{map[string]any{"id": "org.cairn.maybe", "version": "^1.0.0", "optional": true}}
		m["conflicts"] = []any{map[string]any{"id": "org.cairn.twin", "reason": "Même <page>"}}
	})
	b.install(raw)
	const page = extensionsPath + "/" + exampleID
	_, body := b.get(page)
	for _, want := range []string{"Marche aussi avec", "org.cairn.maybe", "Incompatible avec", "Même &lt;page&gt;"} {
		if !strings.Contains(body, want) {
			t.Errorf("page without %q", want)
		}
	}
	if strings.Contains(body, "Secrets enregistrés") {
		t.Error("no secret yet, but a list of them")
	}
	b.post(page, page+"/reglages", url.Values{"reglage.token": {"tok-123"}, "reglage.max_suspended": {"0"}})
	if _, body = b.get(page); !strings.Contains(body, "Secrets enregistrés") || !strings.Contains(body, "Jeton &lt;de&gt; test") || strings.Contains(body, "tok-123") {
		t.Error("the saved secret is not listed, or shows its value")
	}
	if res, _ := b.post(page, page+"/effacer-secret", url.Values{"nom": {"greeting"}}); res.StatusCode != 422 {
		t.Errorf("not a secret: %d", res.StatusCode)
	}
	addUser(t, st, "tech", store.RoleTech)
	o := &browser{t: t, h: h}
	o.login("tech", testPassword)
	if res, _ := o.post("/compte", page+"/effacer-secret", url.Values{"nom": {"token"}}); res.StatusCode != 403 {
		t.Errorf("a technician erases a secret: %d", res.StatusCode)
	}
	if res, _ := b.post(page, page+"/effacer-secret", url.Values{"nom": {"token"}}); res.StatusCode != 303 {
		t.Errorf("erased: %d", res.StatusCode)
	}
	if e, err := st.ExtensionByID(t.Context(), exampleID); err != nil || e.Config["token"] != "" || e.Config["max_suspended"] != "0" {
		t.Errorf("after: %v, %v", e.Config, err)
	}
}

func TestExtensionPagesInEnglish(t *testing.T) {
	s, st, _, h := liveServer(t)
	s.Lang = "en"
	withExtensionManager(t, s, st)
	raw, _ := exampleArchive(t, func(m map[string]any) {
		m["config"] = append(m["config"].([]any), map[string]any{"key": "k", "label": "Key", "type": "secret"})
	})
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	b.install(raw)
	for _, page := range []string{extensionsPath, extensionsPath + "/" + exampleID, extensionsPath + "/" + exampleID + "/approuver", "/extensions/none"} {
		_, body := b.get(page)
		for line := range strings.SplitSeq(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "keny · fichier") && !strings.HasPrefix(line, "fichier ") && isFrench(line) {
				t.Errorf("%s: French left: %q", page, line)
			}
		}
	}
}

// Installing from GitHub, and finding updates there.
func TestExtensionFromGitHub(t *testing.T) {
	s, st, _, h := liveServer(t)
	withExtensionManager(t, s, st)
	latest := "v1.0.0"
	archives := map[string][]byte{}
	archives["v1.0.0"], _ = exampleArchive(t, nil)
	archives["v1.1.0"], _ = exampleArchive(t, newVersion("1.1.0"))
	broken := false
	var gh *httptest.Server
	gh = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tag, ok := strings.CutPrefix(r.URL.Path, "/dl/"); ok {
			w.Write(archives[tag])
			return
		}
		tag := latest
		switch r.URL.Path {
		case "/repos/kenyrb974/demo/releases":
			w.Write([]byte(`[{"tag_name":"v1.3.0-beta.2","assets":[{"name":"a.tar.gz"}]}]`))
			return
		case "/repos/kenyrb974/demo/releases/latest":
		case "/repos/kenyrb974/demo/releases/tags/v1.0.0", "/repos/kenyrb974/demo/releases/tags/v1.1.0":
			tag = path.Base(r.URL.Path)
		default:
			http.NotFound(w, r)
			return
		}
		sum := sha256.Sum256(archives[tag])
		if broken {
			sum[0]++
		}
		json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "html_url": "https://github.com/kenyrb974/demo/releases/tag/" + tag, "assets": []map[string]string{
			{"name": "example-plan9-mips.tar.gz.txt", "browser_download_url": gh.URL + "/no"},
			{"name": "example.tar.gz", "browser_download_url": gh.URL + "/dl/" + tag, "digest": "sha256:" + hex.EncodeToString(sum[:])}}})
	}))
	defer gh.Close()
	s.GitHub = &extension.GitHub{API: gh.URL, Client: gh.Client()}
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	const page = extensionsPath + "/" + exampleID

	for _, bad := range []string{"kenyrb974", "../../x", "https://example.com/a/b", "kenyrb974/unknown"} {
		if res, _ := b.send(map[string]string{"repo": bad, "unsigned": "1"}, nil); res.StatusCode != 422 {
			t.Errorf("%s: %d", bad, res.StatusCode)
		}
	}
	broken = true
	if res, body := b.send(map[string]string{"repo": "kenyrb974/demo", "unsigned": "1"}, nil); res.StatusCode != 422 || !strings.Contains(body, "somme de contrôle fausse") {
		t.Errorf("wrong checksum: %d", res.StatusCode)
	}
	broken = false
	if res, body := b.send(map[string]string{"repo": "https://github.com/kenyrb974/demo", "unsigned": "1"}, nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("installation: %d %s", res.StatusCode, tagRe.ReplaceAllString(body, ""))
	}
	b.post(extensionsPath, extensionsPath+"/mises-a-jour", url.Values{})
	if _, body := b.get(extensionsPath); !strings.Contains(body, "Aucune mise à jour trouvée") {
		t.Error("an update out of nowhere")
	}
	latest = "v1.1.0"
	b.post(extensionsPath, extensionsPath+"/mises-a-jour", url.Values{})
	if _, body := b.get(extensionsPath); !strings.Contains(body, "1.1.0 disponible") {
		t.Error("the update does not show")
	}
	if res, body := b.post(page, page+"/mettre-a-jour", url.Values{"unsigned": {"1"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("update: %d %s", res.StatusCode, tagRe.ReplaceAllString(body, ""))
	}
	if e, _ := st.ExtensionByID(t.Context(), exampleID); e.Version != "1.1.0" || e.Packages[len(e.Packages)-1].Source != "github:kenyrb974/demo@v1.1.0" {
		t.Errorf("after the update: %s %+v", e.Version, e.Packages)
	}
	if _, body := b.get(extensionsPath); strings.Contains(body, "disponible</span>") {
		t.Error("the update is still offered")
	}

	if res, _ := b.post(page, page+"/canal", url.Values{"canal": {"beta"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("channel: %d", res.StatusCode)
	}
	b.post(extensionsPath, extensionsPath+"/mises-a-jour", url.Values{})
	if _, body := b.get(page); !strings.Contains(body, "1.3.0-beta.2 disponible") || !strings.Contains(body, `value="beta" checked`) {
		t.Error("the beta is not offered")
	}
	b.post(page, page+"/canal", url.Values{"canal": {"stable"}})
	if _, body := b.get(page); strings.Contains(body, "beta.2 disponible") {
		t.Error("the beta is still offered to a stable installation")
	}
}

// demoExtension installs the example in the demonstration console. Where
// extensions cannot run, it stays installed and the console says why.
func demoExtension(t *testing.T, s *Server, st *memory.Store) {
	withExtensionManager(t, s, st)
	raw, _ := exampleArchive(t, nil)
	in, err := s.Extensions.Install(t.Context(), "demo", extension.Offer{Archive: bytes.NewReader(raw), Source: "example.tar.gz", AllowUnsigned: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Extensions.Enable(t.Context(), "demo", exampleID, in.Manifest.Version, in.Manifest.Permissions); err != nil {
		t.Fatal(err)
	}
	if s.Distribution == nil {
		return
	}
	// The author of a distribution comes to see their extensions at work.
	list, err := s.Distribution.Check("dev")
	if err != nil {
		t.Fatal(err)
	}
	s.Distribution.Install(t.Context(), s.Extensions, t.Logf)
	for _, m := range list {
		if err := s.Extensions.Enable(t.Context(), "demo", m.ID, m.Version, m.Permissions); err != nil {
			t.Fatal(err)
		}
	}
}
