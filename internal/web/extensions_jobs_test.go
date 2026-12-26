package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/turn"
)

// TestExtensionJob: a form of an extension starts a long work, seen and
// stopped like the operations of Cairn, by who may see its pages only.
func TestExtensionJob(t *testing.T) {
	needSandbox(t)
	s, st, _, _ := liveServer(t)
	withExtensionManager(t, s, st)
	s.Jobs = &jobs.Runner{Store: st, Keys: &turn.Keys{}, Limits: s.JobLimits, Now: s.Now, Logf: t.Logf}
	s.RegisterJobs()
	h := handler(t, s)
	loop, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); s.Jobs.Loop(loop) }()
	t.Cleanup(func() { stop(); <-ended })
	b := &browser{t: t, h: h}
	b.login("keny", testPassword)
	raw, _ := exampleArchive(t, nil)
	b.install(raw)
	b.approve(exampleID)
	waitVersion(t, st, exampleID, "1.0.0")

	const page = "/extensions/" + exampleID
	if res, body := b.post(page, page, url.Values{"formulaire": {"report"}, "champ.which": {"all"}}); res.StatusCode != 303 {
		t.Fatalf("%d %s", res.StatusCode, tagRe.ReplaceAllString(body, ""))
	}
	var j store.Job
	for range 500 {
		if list, _ := st.Jobs(t.Context(), 5); len(list) == 1 {
			if j = list[0]; !j.Open() {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if j.State != store.JobDone || j.Kind != extension.JobKindResume {
		t.Fatalf("%+v", j)
	}
	if _, body := b.get(page); !strings.Contains(body, j.Steps[0].Note) {
		t.Errorf("the page does not show %q", j.Steps[0].Note)
	}

	wait := j // another one, waiting for ever
	wait.ID, wait.Subject, wait.State, wait.QueuedAt, wait.EndedAt, wait.Steps = "waiting", exampleID+"/report/x", store.JobQueued, time.Now(), nil, nil
	stop()
	<-ended
	if err := st.AddJob(t.Context(), wait); err != nil {
		t.Fatal(err)
	}
	addUser(t, st, "books", store.RoleAccountant)
	addUser(t, st, "reader", store.RoleCEO)
	for name, want := range map[string]struct{ see, stop int }{"books": {404, 404}, "reader": {200, 403}, "keny": {200, 303}} {
		o := &browser{t: t, h: h}
		o.login(name, testPassword)
		res, body := o.get(jobsPath + "/waiting")
		if res.StatusCode != want.see || strings.Contains(body, "Rapport sur les serveurs") != (want.see == 200) || strings.Contains(body, "Arrêter</button>") != (want.stop == 303) {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
		if _, body := o.get(jobsPath); strings.Contains(body, "Rapport sur les serveurs") != (want.see == 200) {
			t.Errorf("%s: the list", name)
		}
		if name == "keny" {
			continue // last
		}
		if res, _ := o.post("/", jobsPath+"/waiting/arreter", url.Values{}); res.StatusCode != want.stop {
			t.Errorf("%s stops it: %d", name, res.StatusCode)
		}
	}
	if res, _ := b.post(jobsPath+"/waiting", jobsPath+"/waiting/arreter", url.Values{}); res.StatusCode != 303 {
		t.Errorf("stop: %d", res.StatusCode)
	}
	if x, _ := st.JobByID(t.Context(), "waiting"); x.State != store.JobCanceled {
		t.Errorf("%+v", x)
	}
}
