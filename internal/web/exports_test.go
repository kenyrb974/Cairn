package web

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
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
	start := url.Values{"source": {ref}, "keep": {"7"}}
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
	if sum := sha256.Sum256([]byte(body)); e.Size != int64(len(body)) || e.Sum != hex.EncodeToString(sum[:]) {
		t.Errorf("size %d, sum %s", e.Size, e.Sum)
	}
	// Cut, it goes on where it stopped; of another file, it starts again.
	for _, c := range []struct {
		want, match string
		code        int
		body        string
	}{
		{"bytes=10-", `"` + e.Sum + `"`, http.StatusPartialContent, body[10:]},
		{"bytes=-5", "", http.StatusPartialContent, body[len(body)-5:]},
		{"bytes=10-", `"other"`, http.StatusOK, body},
		{"bytes=100000-", "", http.StatusRequestedRangeNotSatisfiable, ""},
	} {
		req := httptest.NewRequest(http.MethodGet, page+"/archive", nil)
		req.Header.Set("Range", c.want)
		if c.match != "" {
			req.Header.Set("If-Range", c.match)
		}
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: ops.cookie})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != c.code || c.body != "" && w.Body.String() != c.body {
			t.Errorf("%s %s: %d, %d bytes", c.want, c.match, w.Code, w.Body.Len())
		}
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

	// Its day is written down, and forgotten with it.
	planned := func() (j store.Job) {
		list, _ := st.Jobs(t.Context(), 100)
		for _, x := range list {
			if x.Kind == jobExpire && x.Subject == id {
				j = x
			}
		}
		return j
	}
	if j := planned(); e.ExpiresAt == nil || !j.Open() || j.NotBefore == nil || !j.NotBefore.Equal(*e.ExpiresAt) || !e.ExpiresAt.Equal(s.Now().UTC().AddDate(0, 0, 7)) {
		t.Errorf("%+v", j)
	}

	// Deleted on the panel, and the server itself is as before.
	ops.post(page, page+"/supprimer", url.Values{})
	if e, _ = st.Export(t.Context(), id); e.State != store.ExportDeleted || len(p.snaps) != 0 || len(p.files[from.Ref.ID]) != 2 {
		t.Errorf("%+v, %d left", e, len(p.snaps))
	}
	if res, _ := ops.get(page + "/archive"); res.StatusCode != http.StatusNotFound {
		t.Errorf("downloaded after the deletion: %d", res.StatusCode)
	}
	if j := planned(); j.State != store.JobCanceled {
		t.Errorf("still planned: %+v", j)
	}

	// When the day comes, only the archive goes.
	res, _ = ops.post(form, transfersPath+"/exporter", start)
	id = strings.TrimPrefix(res.Header.Get("Location"), exportsPath+"/")
	wait(transfersPath + "/" + id)
	steps, err := s.planExpire(t.Context(), planned())
	if err != nil || len(steps) != 1 {
		t.Fatal(steps, err)
	}
	if err := steps[0].Run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if e, _ = st.Export(t.Context(), id); e.State != store.ExportDeleted || e.DeletedBy != "Cairn" || len(p.snaps) != 0 || len(p.files[from.Ref.ID]) != 2 {
		t.Errorf("%+v, %d left", e, len(p.snaps))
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
