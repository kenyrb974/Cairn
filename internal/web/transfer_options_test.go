package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

func TestTransferOptions(t *testing.T) {
	s, st, p, from, to, wait := moveServer(t)
	h := handler(t, s)
	ops := loginAs(t, st, h, "ops")
	p.files[from.Ref.ID] = map[string]string{"world/a": "new", "b": "same", "logs/latest.log": "long", "debug.log": "x"}
	p.files[to.Ref.ID] = map[string]string{"b": "same", "logs/latest.log": "mine"}
	const form = transfersPath + "/nouveau"
	send := func(extra url.Values) (*http.Response, string) {
		f := url.Values{"source": {from.Ref.String()}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}}
		for k, v := range extra {
			f[k] = v
		}
		return ops.post(form, form, f)
	}
	for field, bad := range map[string][]string{"skip": {"*", "a["}, "rate": {"0", "-1", "x", "1.5"},
		"start_at": {"x", s.Now().Add(-time.Hour).In(s.Loc).Format(formTime), s.Now().Add(100 * 24 * time.Hour).In(s.Loc).Format(formTime)}} {
		for _, v := range bad {
			if res, body := send(url.Values{field: {v}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "<details open>") {
				t.Errorf("%s %q: %d", field, v, res.StatusCode)
			}
		}
	}
	if list, _ := st.Transfers(t.Context(), 10); len(list) != 0 {
		t.Fatal("refused, yet started")
	}

	res, _ := send(url.Values{"skip": {"logs\r\n*.log"}, "rate": {"100"}})
	page := res.Header.Get("Location")
	wait(page)
	x, _ := st.Transfers(t.Context(), 1)
	rep := x[0].Report
	if x[0].State != store.TransferReady || x[0].Rate != 100 || rep == nil || rep.CheckedAt == nil || rep.Files != 2 || rep.Sent != 1 || rep.Skipped != 2 || rep.Kept != 1 {
		t.Fatalf("%+v, %+v", x[0], rep)
	}
	got := p.files[to.Ref.ID]
	if got["world/a"] != "new" || got["logs/latest.log"] != "mine" || got["debug.log"] != "" {
		t.Errorf("files: %v", got)
	}
	_, body := ops.get(page)
	for _, w := range []string{"Bilan", "Laissés de côté", "100 Mo/s", "*.log"} {
		if !strings.Contains(body, w) {
			t.Errorf("no %q in the report", w)
		}
	}
	ops.post(page, page+"/garder", url.Values{})

	// Later: nothing is touched until then, and it can be called off.
	snaps := p.n
	res, _ = send(url.Values{"start_at": {s.Now().Add(48 * time.Hour).In(s.Loc).Format(formTime)}})
	page = res.Header.Get("Location")
	time.Sleep(100 * time.Millisecond)
	s.Jobs.Wake()
	time.Sleep(100 * time.Millisecond)
	jobs, _ := st.Jobs(t.Context(), 1)
	if jobs[0].State != store.JobQueued || jobs[0].NotBefore == nil || p.n != snaps {
		t.Fatalf("%+v", jobs[0])
	}
	for _, at := range []string{page, jobURL(jobs[0].ID), "/operations"} {
		if _, body := ops.get(at); !strings.Contains(body, "Départ prévu") {
			t.Errorf("%s does not say when it starts", at)
		}
	}
	ops.post(page, jobURL(jobs[0].ID)+"/arreter", url.Values{})
	if jobs, _ = st.Jobs(t.Context(), 1); jobs[0].Open() || p.n != snaps {
		t.Errorf("not called off: %+v", jobs[0])
	}
}
