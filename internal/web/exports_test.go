package web

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/store"
)

func TestExport(t *testing.T) {
	s, st, p, from, _, wait := moveServer(t)
	h := handler(t, s)
	ops, compta := loginAs(t, st, h, "ops"), loginAs(t, st, h, "compta")
	ref := from.Ref.String()
	form := transfersPath + "/exporter?source=" + url.QueryEscape(ref)
	p.dbs = 2
	if res, body := ops.get(form); res.StatusCode != 200 || !strings.Contains(body, "Faire l'archive</button>") || !strings.Contains(body, "Le serveur tourne") {
		t.Errorf("the form: %d", res.StatusCode)
	}
	if len(p.snaps) != 0 {
		t.Error("looking made an archive")
	}
	start := url.Values{"source": {ref}}
	if res, _ := compta.post("/", transfersPath+"/exporter", start); res.StatusCode != http.StatusForbidden {
		t.Errorf("compta exports: %d", res.StatusCode)
	}
	if res, _ := ops.post(form, transfersPath+"/exporter", url.Values{"source": {"p:eu:nope"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("unknown server: %d", res.StatusCode)
	}
	res, _ := ops.post(form, transfersPath+"/exporter", start)
	page := res.Header.Get("Location")
	id := strings.TrimPrefix(page, exportsPath+"/")
	if res.StatusCode != http.StatusSeeOther || id == page {
		t.Fatalf("start: %d %s", res.StatusCode, page)
	}
	wait(transfersPath + "/" + id)
	e, err := st.Export(t.Context(), id)
	if err != nil || e.State != store.ExportReady || e.Files != 2 || e.Bytes != 7 || e.Databases != 2 {
		t.Fatalf("%+v, %v", e, err)
	}
	if res, _ := ops.post(form, transfersPath+"/exporter", start); res.StatusCode != http.StatusConflict {
		t.Errorf("twice: %d", res.StatusCode)
	}

	// The archive, whole, for those who may act only.
	if res, _ := compta.get(page + "/archive"); res.StatusCode != http.StatusForbidden {
		t.Errorf("compta downloads: %d", res.StatusCode)
	}
	res, body := ops.get(page + "/archive")
	if !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment; filename=\"") || !strings.HasSuffix(res.Header.Get("Content-Disposition"), ".tar.gz\"") {
		t.Errorf("headers: %v", res.Header)
	}
	gz, err := gzip.NewReader(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for tr := tar.NewReader(gz); ; {
		f, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		got[f.Name] = string(b)
	}
	if len(got) != 2 || got["world/a"] != "new" {
		t.Errorf("%v", got)
	}

	// Deleted on the panel, and the server itself is as before.
	ops.post(page, page+"/supprimer", url.Values{})
	if e, _ = st.Export(t.Context(), id); e.State != store.ExportDeleted || len(p.snaps) != 0 || len(p.files[from.Ref.ID]) != 2 {
		t.Errorf("%+v, %d left", e, len(p.snaps))
	}
	if res, _ := ops.get(page + "/archive"); res.StatusCode != http.StatusNotFound {
		t.Errorf("downloaded after the deletion: %d", res.StatusCode)
	}
	if _, body := ops.get(transfersPath); !strings.Contains(body, page) {
		t.Error("not in the list")
	}
}

func TestExportFile(t *testing.T) {
	for name, want := range map[string]string{"mc alice\"\r\n é · eu n° 3": "mc-alice-0001-01-01.tar.gz", "": "serveur-0001-01-01.tar.gz", "../..": "serveur-0001-01-01.tar.gz"} {
		if got := exportFile(store.Export{Name: name}); got != want {
			t.Errorf("%q: %s", name, got)
		}
	}
}
