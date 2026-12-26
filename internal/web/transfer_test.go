package web

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// movePanel keeps the files of its servers in memory.
type movePanel struct {
	mu     sync.Mutex
	files  map[string]map[string]string // by server
	snaps  map[string]map[string]string
	power  map[string]string
	fail   error  // of the next Unpack
	damage string // a file that arrives different, hurt times
	hurt   int
	n      int
	dbs    int
}

type moveOperator struct {
	fakeOperator
	p *movePanel
}

func (o moveOperator) Adapter(string) (any, bool) { return o.p, true }

func (p *movePanel) Place(_ context.Context, srv core.Server) (core.Place, error) {
	return &movePlace{p, srv.Ref.ID}, nil
}

type movePlace struct {
	p  *movePanel
	id string
}

func (x *movePlace) State(context.Context) (core.PlaceState, error) {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	return core.PlaceState{Power: x.p.power[x.id], Snapshots: 5, DiskTotal: 1 << 30, MaxPiece: 1 << 20, Databases: x.p.dbs}, nil
}

func (x *movePlace) Snapshot(context.Context, string) (string, error) {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	x.p.n++
	id := fmt.Sprintf("%s-%d", x.id, x.p.n)
	x.p.snaps[id] = maps.Clone(x.p.files[x.id])
	return id, nil
}

func (x *movePlace) HasSnapshot(_ context.Context, id string) (bool, error) {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	_, ok := x.p.snaps[id]
	return ok, nil
}

func (x *movePlace) OpenSnapshot(_ context.Context, id string) (io.ReadCloser, error) {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range x.p.snaps[id] {
		_ = tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0o644, Typeflag: tar.TypeReg})
		_, _ = io.WriteString(tw, body)
	}
	return io.NopCloser(&buf), errors.Join(tw.Close(), gz.Close())
}

func (x *movePlace) DeleteSnapshot(_ context.Context, id string) error {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	delete(x.p.snaps, id)
	return nil
}

func (x *movePlace) RestoreSnapshot(_ context.Context, id string) error {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	x.p.files[x.id] = maps.Clone(x.p.snaps[id])
	return nil
}

func (x *movePlace) Unpack(_ context.Context, _ int64, r io.Reader) error {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(tr)
		if x.p.files[x.id][h.Name] = string(body); h.Name == x.p.damage && x.p.hurt > 0 {
			x.p.hurt--
			x.p.files[x.id][h.Name] = "damaged"
		}
	}
	err, x.p.fail = x.p.fail, nil
	return err
}

// moveServer has two servers of the demo that can be copied.
func moveServer(t *testing.T) (s *Server, st *memory.Store, p *movePanel, from, to core.Server, run func(page string)) {
	s, st, f, _ := liveServer(t)
	p = &movePanel{snaps: map[string]map[string]string{}, power: map[string]string{}}
	s.Operator = moveOperator{fakeOperator{f}, p}
	inv, _, err := s.loadInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	from, to = inv.Servers[0], inv.Servers[1]
	p.files = map[string]map[string]string{from.Ref.ID: {"world/a": "new", "b": "same"}, to.Ref.ID: {"world/a": "old", "b": "same", "mine": "kept"}}
	p.power = map[string]string{from.Ref.ID: "running", to.Ref.ID: "offline"}
	s.Jobs = &jobs.Runner{Store: st, Lock: s.actionLock(), Now: s.Now, Logf: s.Logf}
	s.RegisterJobs()
	loop, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); s.Jobs.Loop(loop) }()
	t.Cleanup(func() { stop(); <-ended })
	return s, st, p, from, to, func(page string) {
		t.Helper()
		id := strings.TrimPrefix(page, transfersPath+"/")
		for range 300 {
			open := false
			list, _ := st.Jobs(t.Context(), 100)
			for _, j := range list {
				open = open || j.Subject == id && j.Open()
			}
			if !open {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("the operation does not end")
	}
}

func TestTransfer(t *testing.T) {
	s, st, p, from, to, wait := moveServer(t)
	h := handler(t, s)
	ops, compta := loginAs(t, st, h, "ops"), loginAs(t, st, h, "compta")
	const form = transfersPath + "/nouveau"
	send := func(confirm string) (*http.Response, string) {
		return ops.post(form, form, url.Values{"source": {from.Ref.String()}, "target": {to.Ref.String()}, "confirm": {confirm}})
	}
	if res, _ := compta.get(form); res.StatusCode != http.StatusForbidden {
		t.Errorf("compta: %d", res.StatusCode)
	}
	if res, body := send("nope"); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `name="confirm"`) {
		t.Errorf("wrong identifier: %d", res.StatusCode)
	}
	p.power[to.Ref.ID] = "running"
	if res, body := send(to.Ref.ID); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "doit être arrêté") {
		t.Errorf("the target runs: %d", res.StatusCode)
	}
	if list, _ := st.Transfers(t.Context(), 10); len(list) != 0 || p.n != 0 {
		t.Fatalf("refused, yet something was done: %+v", list)
	}
	p.power[to.Ref.ID] = "offline"
	source := maps.Clone(p.files[from.Ref.ID])
	before := maps.Clone(p.files[to.Ref.ID])
	merged := map[string]string{"world/a": "new", "b": "same", "mine": "kept"}

	// The node stops in the middle: nothing is decided, and it resumes.
	p.fail = errors.New("node down")
	res, _ := send(to.Ref.ID)
	page := res.Header.Get("Location")
	if !strings.HasPrefix(page, transfersPath+"/") {
		t.Fatalf("%d %s", res.StatusCode, page)
	}
	wait(page)
	_, body := ops.get(page)
	if !strings.Contains(body, "node down") || strings.Contains(body, "/garder") || !strings.Contains(body, "/revenir") {
		t.Error("the page of a failed copy")
	}
	if res, body := send(to.Ref.ID); res.StatusCode != http.StatusConflict || !strings.Contains(body, "pas terminé") {
		t.Errorf("a second transfer of the same servers: %d", res.StatusCode)
	}
	list, _ := st.Jobs(t.Context(), 1)
	ops.post(page, jobURL(list[0].ID)+"/reprendre", url.Values{})
	wait(page)
	if _, body = ops.get(page); !strings.Contains(body, "À valider") || !strings.Contains(body, "2 fichier(s) identique(s), 1 autre(s)") {
		t.Error("not ready after resuming")
	}
	if !maps.Equal(p.files[to.Ref.ID], merged) || !maps.Equal(p.files[from.Ref.ID], source) {
		t.Errorf("files: %v", p.files)
	}

	// Going back wants the identifier too.
	ops.post(page, page+"/revenir", url.Values{"confirm": {"nope"}})
	if !maps.Equal(p.files[to.Ref.ID], merged) {
		t.Error("went back without the identifier")
	}
	if res, _ := compta.post("/", page+"/revenir", url.Values{"confirm": {to.Ref.ID}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("compta goes back: %d", res.StatusCode)
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)
	if !maps.Equal(p.files[to.Ref.ID], before) || len(p.snaps) != 1 {
		t.Errorf("not as before: %v, %d snapshots", p.files[to.Ref.ID], len(p.snaps))
	}
	if x, _ := st.Transfers(t.Context(), 1); x[0].State != store.TransferReturned {
		t.Errorf("%+v", x[0])
	}

	// Once more, and kept.
	res, _ = send(to.Ref.ID)
	page = res.Header.Get("Location")
	wait(page)
	ops.post(page, page+"/garder", url.Values{})
	if x, _ := st.Transfers(t.Context(), 1); x[0].State != store.TransferAccepted || x[0].DecidedBy != "ops" || x[0].Copy != "" {
		t.Errorf("%+v", x[0])
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	if !maps.Equal(p.files[to.Ref.ID], merged) || !maps.Equal(p.files[from.Ref.ID], source) {
		t.Error("the decision was undone, or the source touched")
	}
	log := auditText(t, st)
	for _, a := range []string{"transfer.start", "transfer.return", "transfer.accept"} {
		if !strings.Contains(log, a) {
			t.Errorf("%s is not in the audit log", a)
		}
	}
}

func TestTransferFindsADamagedFile(t *testing.T) {
	s, st, p, from, to, wait := moveServer(t)
	p.damage, p.hurt, p.dbs = "world/a", 3, 2
	ops := loginAs(t, st, handler(t, s), "ops")
	const form = transfersPath + "/nouveau"
	res, _ := ops.post(form, form, url.Values{"source": {from.Ref.String()}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}})
	page := res.Header.Get("Location")
	wait(page)
	if _, body := ops.get(page); !strings.Contains(body, "2 base(s) de données") || !strings.Contains(body, "world/a") || strings.Contains(body, "À valider") {
		t.Error("a file damaged twice goes unseen")
	}
	// Resuming sends it again: damaged once more, then right.
	list, _ := st.Jobs(t.Context(), 1)
	ops.post(page, jobURL(list[0].ID)+"/reprendre", url.Values{})
	wait(page)
	if x, _ := st.Transfers(t.Context(), 1); x[0].State == store.TransferReady && p.files[to.Ref.ID]["world/a"] != "new" {
		t.Errorf("ready with a damaged file: %+v", x[0])
	}
	ops.post(page, jobURL(list[0].ID)+"/reprendre", url.Values{})
	wait(page)
	if x, _ := st.Transfers(t.Context(), 1); x[0].State != store.TransferReady || p.files[to.Ref.ID]["world/a"] != "new" || len(p.snaps) != 2 {
		t.Errorf("%+v, %d snapshots", x[0], len(p.snaps))
	}
}
