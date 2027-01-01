package web

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// keeper is a storage of backups, next to the panel.
type keeper map[string][]byte

func (k keeper) OpenBackup(_ context.Context, id string, from, to int64) (core.BackupPart, error) {
	raw, ok := k[id]
	if !ok {
		return core.BackupPart{}, core.ErrBackupGone
	}
	if to == 0 {
		to = int64(len(raw))
	}
	return core.BackupPart{Body: io.NopCloser(bytes.NewReader(raw[from:min(to, int64(len(raw)))])), Size: int64(len(raw)), Mark: "m"}, nil
}

type keeperOperator struct {
	Operator
	k keeper
}

func (o keeperOperator) Adapter(name string) (any, bool) {
	if name == "b2" {
		return o.k, true
	}
	return o.Operator.Adapter(name)
}

func TestRestoreStoredBackup(t *testing.T) {
	s, st, p, _, to, wait := moveServer(t)
	s.AccountBox, s.PortalBox = &secret.Box{Env: strings.Repeat("k", 40)}, &secret.Box{Env: strings.Repeat("p", 40)}
	s.Outside = func(transfer.Outside) (core.Source, string, error) {
		t.Error("another provider was asked")
		return nil, "", io.EOF
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "world/a", Size: 5, Mode: 0o644, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("saved"))
	tw.Close()
	gz.Close()
	k := keeper{"d/good.tar.gz": buf.Bytes(), "d/sealed.tar.gz": []byte("age-encryption.org")}
	s.Operator = keeperOperator{s.Operator, k}

	ctx := t.Context()
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next := *inv
	next.CollectedAt = s.Now()
	add := func(id string, target *core.SourceRef) core.Backup {
		b := core.Backup{Ref: core.SourceRef{System: "s3", Instance: "b2", ID: "d/" + id}, Name: id, Status: core.BackupOK, CreatedAt: s.Now(), Target: target}
		next.Backups = append(next.Backups, b)
		return b
	}
	good, sealed, gone, other := add("good.tar.gz", &to.Ref), add("sealed.tar.gz", &to.Ref), add("gone.tar.gz", nil), add("notes.txt", nil)
	if err := st.SaveInventory(ctx, &next); err != nil {
		t.Fatal(err)
	}

	h := handler(t, s)
	ops, compta := loginAs(t, st, h, "ops"), loginAs(t, st, h, "compta")
	at := func(b core.Backup) string { return importPath + "?sauvegarde=" + url.QueryEscape(b.Ref.String()) }
	if _, body := ops.get("/infra/sauvegardes"); !strings.Contains(body, at(good)) || strings.Contains(body, at(other)) {
		t.Error("the list of backups")
	}
	if res, _ := compta.get(at(good)); res.StatusCode != http.StatusForbidden {
		t.Errorf("compta: %d", res.StatusCode)
	}
	if res, _ := ops.get(at(other)); res.StatusCode != http.StatusNotFound {
		t.Errorf("not an archive: %d", res.StatusCode)
	}
	if _, body := ops.get(at(good)); !strings.Contains(body, `value="`+to.Ref.String()+`" selected`) || strings.Contains(body, `name="address"`) {
		t.Error("its server is not chosen, or an address is asked")
	}
	send := func(b core.Backup, confirm string) (*http.Response, string) {
		return ops.post(at(b), importPath, url.Values{"sauvegarde": {b.Ref.String()}, "target": {to.Ref.String()}, "confirm": {confirm}, "address": {"https://evil.example.net/x.zip"}})
	}
	for name, c := range map[string]struct {
		b             core.Backup
		confirm, want string
	}{"wrong number": {good, "nope", "Rien n&#39;a été fait"}, "encrypted": {sealed, to.Ref.ID, "chiffrée"}, "deleted since": {gone, to.Ref.ID, "plus dans son stockage"}} {
		if res, body := send(c.b, c.confirm); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if list, _ := st.Transfers(ctx, 1); len(list) != 0 || p.n != 0 {
		t.Fatalf("refused, yet something was done: %+v", list)
	}

	before := maps.Clone(p.files[to.Ref.ID])
	res, _ := send(good, to.Ref.ID)
	page := res.Header.Get("Location")
	wait(page)
	if _, body := ops.get(page); !strings.Contains(body, "good.tar.gz") || !strings.Contains(body, "À valider") {
		t.Error("the page of the restore")
	}
	if f := p.files[to.Ref.ID]; f["world/a"] != "saved" || f["mine"] != "kept" {
		t.Errorf("%v", f)
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)
	if !maps.Equal(p.files[to.Ref.ID], before) {
		t.Errorf("not as before: %v", p.files[to.Ref.ID])
	}

	// On Google Drive the identifier says nothing: the name of the file is shown.
	k["1AbC_x"] = buf.Bytes()
	drive := core.Backup{Ref: core.SourceRef{System: "gdrive", Instance: "b2", ID: "1AbC_x"}, Name: "drive.tar.gz", Status: core.BackupOK, CreatedAt: s.Now()}
	next.Backups = append(next.Backups, drive)
	if err := st.SaveInventory(ctx, &next); err != nil {
		t.Fatal(err)
	}
	res, _ = send(drive, to.Ref.ID)
	page = res.Header.Get("Location")
	wait(page)
	if _, body := ops.get(page); !strings.Contains(body, "drive.tar.gz") || strings.Contains(body, "1AbC_x") || !strings.Contains(body, "À valider") {
		t.Error("the restore from Google Drive")
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)

	// Asked by a customer: only the backup of the server of their service.
	var link core.Link
	for _, l := range next.Links {
		if l.Safe() && l.Server == to.Ref {
			link = l
		}
	}
	ask := func(id string, service core.SourceRef, b core.Backup) {
		t.Helper()
		if err := tenant.SendRequest(ctx, st, tenant.Request{ID: id, Customer: "clientxcms:main:1", Service: service.String(), Name: "mc", From: b.Name, Backup: tenant.BackupID(b.Ref)}, s.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range next.Links {
		if l.Safe() && l.Server != to.Ref {
			ask("wrong", l.Service, good)
			break
		}
	}
	answer := func(id string) (*http.Response, string) {
		return ops.post(importPath+"?demande="+id, importPath, url.Values{"demande": {id}, "sauvegarde": {good.Ref.String()}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}})
	}
	if _, body := ops.get(importPath + "?demande=wrong"); !strings.Contains(body, "plus rattachée") {
		t.Error("the backup of another server")
	}
	if res, _ := answer("wrong"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("the backup of another server: %d", res.StatusCode)
	}
	if link.Service.ID == "" {
		t.Fatal("no service on the target")
	}
	ask("right", link.Service, good)
	res, _ = answer("right")
	page = res.Header.Get("Location")
	wait(page)
	ops.post(page, page+"/garder", url.Values{})
	if q, _ := st.ClientRequest(ctx, "right"); q.State != tenant.RequestDone {
		t.Errorf("%+v", q)
	}
	if x, _ := st.Transfers(ctx, 1); x[0].State != store.TransferAccepted || p.files[to.Ref.ID]["world/a"] != "saved" {
		t.Errorf("%+v", x[0])
	}
}
