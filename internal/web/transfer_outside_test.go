package web

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/transfer"
)

func TestImport(t *testing.T) {
	s, st, p, _, to, wait := moveServer(t)
	p.files["away"], p.power["away"] = map[string]string{"world/a": "theirs"}, "offline"
	s.AccountBox = &secret.Box{Env: strings.Repeat("k", 40)}
	var opened transfer.Outside
	s.Outside = func(o transfer.Outside) (core.Source, string, error) {
		if o.Key == "private" {
			return nil, "", fmt.Errorf("dial: %w", httpx.ErrNotPublic)
		}
		if opened = o; o.Key != "k3y" {
			return nil, "", &httpx.StatusError{Code: http.StatusForbidden}
		}
		return &movePlace{p, "away"}, "panel.example.net · away", nil
	}
	h := handler(t, s)
	ops, compta := loginAs(t, st, h, "ops"), loginAs(t, st, h, "compta")
	form := url.Values{"address": {"https://panel.example.net/server/1a2b3c4d"}, "key": {"k3y"}, "folder": {"srv"}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}}
	send := func(key, value string) (*http.Response, string) {
		f := maps.Clone(form)
		if key != "" {
			f[key] = []string{value}
		}
		return ops.post(importPath, importPath, f)
	}
	if res, _ := compta.get(importPath); res.StatusCode != http.StatusForbidden {
		t.Errorf("compta: %d", res.StatusCode)
	}
	for _, c := range [][3]string{
		{"address", "http://panel.example.net/server/1a2b3c4d", "https://"},
		{"address", "https://user:pw@panel.example.net/a.zip", "https://"},
		{"target", "pterodactyl:eu:nope", "Choisis le serveur"},
		{"confirm", "nope", "Rien n&#39;a été fait"},
		{"key", "wrong", ""},
		{"key", "private", "réseau privé"},
	} {
		if res, body := send(c[0], c[1]); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c[2]) || strings.Contains(body, "k3y") || strings.Contains(body, "wrong") {
			t.Errorf("%s=%s: %d", c[0], c[1], res.StatusCode)
		}
	}
	if list, _ := st.Transfers(t.Context(), 1); len(list) != 0 || p.n != 0 {
		t.Fatalf("refused, yet something was done: %+v", list)
	}
	// An SFTP server shows its fingerprint before it gets the password.
	open := s.Outside
	s.Outside = func(o transfer.Outside) (core.Source, string, error) {
		if o.HostKey != "SHA256:good" {
			return nil, "", &transfer.HostKeyError{Shown: "SHA256:good", Expected: o.HostKey}
		}
		return open(o)
	}
	// A dot is never in the random token of a form, unlike two letters.
	sftp := func(address, print string) string {
		f := maps.Clone(form)
		f["address"], f["host_key"] = []string{address}, []string{print}
		res, body := ops.post(importPath, importPath, f)
		if res.StatusCode != http.StatusUnprocessableEntity || strings.Contains(body, "k3y") || strings.Contains(body, "p-w.d") {
			t.Errorf("%s: %d", address, res.StatusCode)
		}
		return body
	}
	if body := sftp("sftp://me@files.example.net:2022", ""); !strings.Contains(body, `name="host_key" value="SHA256:good"`) || !strings.Contains(body, `value="sftp://me@files.example.net:2022"`) {
		t.Error("the fingerprint to compare")
	}
	if body := sftp("sftp://me@files.example.net:2022", "SHA256:other"); strings.Contains(body, `value="SHA256:good"`) || !strings.Contains(body, "autre empreinte") {
		t.Error("a wrong fingerprint must not be replaced by the one shown")
	}
	sftp("sftp://me:p-w.d@files.example.net:2022", "")
	if list, _ := st.Transfers(t.Context(), 1); len(list) != 0 {
		t.Fatalf("not compared, yet started: %+v", list)
	}
	s.Outside = open
	before := maps.Clone(p.files[to.Ref.ID])

	p.fail = errors.New("node down")
	res, _ := send("", "")
	page := res.Header.Get("Location")
	wait(page)
	x, _ := st.Transfers(t.Context(), 1)
	if opened.Folder != "srv" || len(x) != 1 || !secret.Sealed(x[0].Access) || strings.Contains(x[0].Access, "k3y") {
		t.Fatalf("%+v", x)
	}
	list, _ := st.Jobs(t.Context(), 1)
	ops.post(page, jobURL(list[0].ID)+"/reprendre", url.Values{})
	wait(page)
	if _, body := ops.get(page); !strings.Contains(body, "À valider") || !strings.Contains(body, "panel.example.net · away") || strings.Contains(body, "/infra/serveurs/outside") {
		t.Error("the page of an import")
	}
	if p.files[to.Ref.ID]["world/a"] != "theirs" {
		t.Errorf("%v", p.files[to.Ref.ID])
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)
	if x, _ = st.Transfers(t.Context(), 1); x[0].State != store.TransferReturned || x[0].Access != "" || !maps.Equal(p.files[to.Ref.ID], before) || len(p.snaps) != 1 {
		t.Errorf("%+v, %d snapshots", x[0], len(p.snaps))
	}
	res, _ = send("", "")
	page = res.Header.Get("Location")
	wait(page)
	ops.post(page, page+"/garder", url.Values{})
	if x, _ = st.Transfers(t.Context(), 1); x[0].State != store.TransferAccepted || x[0].Access != "" || x[0].Copy != "" {
		t.Errorf("%+v", x[0])
	}
	if log := auditText(t, st); strings.Contains(log, "k3y") || !strings.Contains(log, "from=panel.example.net") {
		t.Error("the audit log")
	}
	// Without a key to seal with, nothing is offered.
	s.AccountBox = nil
	if res, _ := loginAs(t, st, handler(t, s), "ops").get(importPath); res.StatusCode == http.StatusOK {
		t.Error("import without a key")
	}
}

// The databases of the other provider: those its panel gives, and those a
// person described.
func TestImportDatabases(t *testing.T) {
	s, st, p, _, to, wait := moveServer(t)
	p.files["away"], p.power["away"] = map[string]string{"a": "theirs"}, "offline"
	s.AccountBox = &secret.Box{Env: strings.Repeat("k", 40)}
	d := &databasePanel{closed: map[string]error{}, broken: map[string]error{}, filled: map[string]string{}, list: map[string][]core.Database{
		"away": {{ID: "a", Name: "s9_plugins", Password: "x", Remote: "10.0.0.1"}, {ID: "b", Name: "s9_shut", Password: "x"}}}}
	p.data, s.Copier = d, d
	s.Outside = func(transfer.Outside) (core.Source, string, error) { return &movePlace{p, "away"}, "away", nil }
	ops := loginAs(t, st, handler(t, s), "ops")
	form := url.Values{"address": {"https://panel.example.net/server/1a2b3c4d"}, "key": {"k3y"}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}, "databases": {"1"},
		"db_address": {"mysql://me@sql.example.net/shop", "", ""}, "db_password": {"db-p.w", "", ""}}
	send := func(key string, value ...string) (*http.Response, string) {
		f := maps.Clone(form)
		if key != "" {
			f[key] = value
		}
		return ops.post(importPath, importPath, f)
	}
	refused := func(what, says string, res *http.Response, body string) {
		t.Helper()
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, says) || strings.Contains(body, "db-p.w") {
			t.Errorf("%s: %d", what, res.StatusCode)
		}
	}
	res, body := send("db_address", "sql.example.net")
	refused("an address", "mysql://", res, body)
	d.closed["shop"] = errors.New("closed-door")
	res, body = send("")
	refused("one Cairn cannot enter", "closed-door", res, body)
	if !strings.Contains(body, `value="mysql://me@sql.example.net/shop"`) {
		t.Error("the address has to be typed again")
	}
	delete(d.closed, "shop")
	p.room = 2
	res, body = send("")
	refused("more than the limit", "2 base(s)", res, body)
	p.room = -1

	d.closed["s9_shut"] = transfer.ErrPrivateDatabase
	res, _ = send("")
	page := res.Header.Get("Location")
	wait(page)
	x, _ := st.Transfers(t.Context(), 1)
	if len(x) != 1 || x[0].State != store.TransferReady || len(x[0].Databases) != 3 || len(x[0].Report.Copied) != 2 || strings.Contains(x[0].Access, "db-p.w") {
		t.Fatalf("%+v", x)
	}
	// One that is closed to us is told, and nothing is made for it.
	if l := d.list[to.Ref.ID]; len(l) != 2 || d.filled[l[0].ID] != "s9_plugins" || l[0].Remote != "%" || d.filled[l[1].ID] != "shop" {
		t.Errorf("%+v, %+v", l, d.filled)
	}
	if _, body := ops.get(page); !strings.Contains(body, "adresse privée") {
		t.Error("the closed one is not told")
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)
	if len(d.list[to.Ref.ID]) != 0 || len(d.list["away"]) != 2 {
		t.Errorf("%+v", d.list)
	}

	// Nothing asked, nothing copied.
	form.Del("databases")
	res, _ = send("db_address")
	wait(res.Header.Get("Location"))
	if x, _ := st.Transfers(t.Context(), 1); len(x[0].Databases) != 0 || x[0].Report.Alone() != 0 && len(x[0].Report.Copied) != 0 {
		t.Errorf("%+v", x[0])
	}
}
