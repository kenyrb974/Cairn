package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestBackupInTheBackground(t *testing.T) {
	s, st, _ := settingsBrowser(t)
	withSelfBackup(t, s)
	s.Jobs = &jobs.Runner{Store: st, Lock: s.actionLock(), Now: s.Now, Logf: s.Logf}
	s.RegisterJobs()
	b := loginAs(t, st, handler(t, s), "keny")
	const secret = "cheval pile agrafe correct"
	b.post(selfBackupPath, selfBackupPath, url.Values{"new_password": {secret}, "again": {secret}, "password": {testPassword}, "keep": {"14"}, "version": {"0"}})
	res, _ := b.post(selfBackupPath, selfBackupPath+"/lancer", url.Values{})
	page := res.Header.Get("Location")
	if !strings.HasPrefix(page, jobsPath+"/") {
		t.Fatalf("%d %s", res.StatusCode, page)
	}
	// A backup touches no system: an action under way does not hold it back.
	s.actionLock().TryLock()
	defer s.actionLock().Unlock()
	loop, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); s.Jobs.Loop(loop) }()
	id := strings.TrimPrefix(page, jobsPath+"/")
	for range 200 {
		if j, _ := st.JobByID(loop, id); !j.Open() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	<-ended
	if j, _ := st.JobByID(context.Background(), id); j.State != store.JobDone || len(j.Steps) != 1 || j.Steps[0].Total != 2 || j.Steps[0].Done != 1 {
		t.Fatalf("%+v", j)
	}
	if list, _ := s.SelfBackup.Folder.List(); len(list) != 1 {
		t.Errorf("list: %v", list)
	}
	if _, body := b.get(page); !strings.Contains(body, "relue et complète") {
		t.Error("the result is not on the page")
	}
	if _, body := b.get(selfBackupPath); !strings.Contains(body, "relue et complète") {
		t.Error("the backup page does not know")
	}
}

func TestImportInTheBackground(t *testing.T) {
	s, st, _, _ := liveServer(t)
	s.Jobs = &jobs.Runner{Store: st, Lock: s.actionLock(), Now: s.Now, Logf: s.Logf}
	s.RegisterJobs()
	h := handler(t, s)
	ctx := context.Background()
	compta, ops := loginAs(t, st, h, "compta"), loginAs(t, st, h, "ops")
	before, _ := st.Entries(ctx, finance.EntryFilter{})

	res, _ := compta.post("/facturation/livre", "/facturation/import", url.Values{})
	page := res.Header.Get("Location")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(page, jobsPath+"/") {
		t.Fatalf("%d %s", res.StatusCode, page)
	}
	res, body := compta.get(page)
	if res.Header.Get("Refresh") == "" || !strings.Contains(body, "En attente") {
		t.Error("the page of a waiting job")
	}
	if res, _ := compta.post(page, "/facturation/import", url.Values{}); res.Header.Get("Location") != page {
		t.Error("a second import is queued")
	}
	// Another role does not even learn that it exists.
	for _, p := range []string{page, jobsPath + "/nope"} {
		if res, _ := ops.get(p); res.StatusCode != http.StatusNotFound {
			t.Errorf("ops %s: %d", p, res.StatusCode)
		}
	}
	if res, _ := ops.post("/compte", page+"/arreter", url.Values{}); res.StatusCode != http.StatusNotFound {
		t.Errorf("ops cancels: %d", res.StatusCode)
	}
	if _, body := ops.get(jobsPath); strings.Contains(body, "Import des paiements") {
		t.Error("ops sees the import in the list")
	}

	compta.post(page, page+"/arreter", url.Values{})
	if _, body := compta.get(page); !strings.Contains(body, "Arrêtée") || !strings.Contains(body, "Reprendre ce qui manque") {
		t.Error("not canceled")
	}
	compta.post(page, page+"/reprendre", url.Values{})

	loop, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() { defer close(ended); s.Jobs.Loop(loop) }()
	id := strings.TrimPrefix(page, jobsPath+"/")
	for range 200 {
		if j, _ := st.JobByID(ctx, id); !j.Open() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	<-ended
	j, _ := st.JobByID(ctx, id)
	if j.State != store.JobDone || len(j.Steps) < 2 {
		t.Fatalf("%+v", j)
	}
	res, body = compta.get(page)
	for _, want := range []string{"Terminée", "Paiements reçus", "1 ajoutée(s)", "Factures impayées"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if res.Header.Get("Refresh") != "" || strings.Contains(body, "Reprendre ce qui manque") {
		t.Error("an ended job still moves")
	}
	if after, _ := st.Entries(ctx, finance.EntryFilter{}); len(after) != len(before)+1 {
		t.Errorf("%d entries, then %d", len(before), len(after))
	}
	if log := auditText(t, st); !strings.Contains(log, "job.cancel") || !strings.Contains(log, "job.resume") || !strings.Contains(log, "finance.sync") {
		t.Error("missing from the audit log")
	}
	if _, body := compta.get("/facturation/livre"); !strings.Contains(body, `href="/operations"`) {
		t.Error("no link to the operations")
	}
}

func TestCopiesAtOnce(t *testing.T) {
	s, st, _ := settingsBrowser(t)
	s.Jobs = &jobs.Runner{Store: st, Lock: s.actionLock(), Now: s.Now, Logf: s.Logf}
	s.RegisterJobs()
	h := handler(t, s)
	b, ops := loginAs(t, st, h, "keny"), loginAs(t, st, h, "ops")
	if n := s.JobLimits()[poolCopy]; n != 2 {
		t.Errorf("%d by default", n)
	}
	if _, body := b.get(jobsPath); !strings.Contains(body, `name="copies"`) {
		t.Error("no form")
	}
	if _, body := ops.get(jobsPath); strings.Contains(body, `name="copies"`) {
		t.Error("the form is offered without the right")
	}
	if res, _ := ops.post("/", jobLimitsPath, url.Values{"copies": {"3"}, "version": {"0"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("ops: %d", res.StatusCode)
	}
	for _, bad := range []string{"0", "6", "x", ""} {
		b.post(jobsPath, jobLimitsPath, url.Values{"copies": {bad}, "version": {"0"}})
	}
	if n := s.JobLimits()[poolCopy]; n != 2 {
		t.Errorf("%d after refused values", n)
	}
	b.post(jobsPath, jobLimitsPath, url.Values{"copies": {"3"}, "version": {"0"}})
	if n := s.JobLimits()[poolCopy]; n != 3 || !strings.Contains(auditText(t, st), "settings.jobs") {
		t.Errorf("%d, or not in the audit log", n)
	}
}
