package web

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/turn"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// movePanel keeps the files of its servers in memory.
type movePanel struct {
	data     *databasePanel
	room     int // databases it still accepts
	mu       sync.Mutex
	files    map[string]map[string]string // by server
	snaps    map[string]map[string]string
	power    map[string]string
	fail     error  // of the next Unpack
	damage   string // a file that arrives different, hurt times
	hurt     int
	n        int
	dbs      int
	full     bool // no room for another backup
	busy     bool
	often    bool            // two backups were just made
	locked   map[string]bool // backups
	setups   map[string]core.Setup
	removed  []string        // folders
	unpacked []string        // files received
	ignore   string          // a folder its archives leave out
	meet     *sync.WaitGroup // when set, Unpack waits for the other copies there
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
	left := 5
	if x.p.full {
		left = 0
	}
	return core.PlaceState{Power: x.p.power[x.id], Busy: x.p.busy, Snapshots: left, DiskTotal: 1 << 30, MaxPiece: 1 << 20, Databases: x.p.dbs, DatabaseRoom: x.p.room}, nil
}

func (x *movePlace) Snapshot(context.Context, string) (string, error) {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	if x.p.often {
		return "", &httpx.StatusError{Code: http.StatusTooManyRequests}
	}
	x.p.n++
	id := fmt.Sprintf("%s-%d", x.id, x.p.n)
	x.p.snaps[id] = maps.Clone(x.p.files[x.id])
	maps.DeleteFunc(x.p.snaps[id], func(f, _ string) bool { return x.p.ignore != "" && strings.HasPrefix(f, x.p.ignore) })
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
	for _, name := range slices.Sorted(maps.Keys(x.p.snaps[id])) { // the same bytes each time
		body := x.p.snaps[id][name]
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
	if m := x.p.meet; m != nil {
		m.Done()
		m.Wait()
	}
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
		x.p.unpacked = append(x.p.unpacked, h.Name)
		if x.p.files[x.id][h.Name] = string(body); h.Name == x.p.damage && x.p.hurt > 0 {
			x.p.hurt--
			x.p.files[x.id][h.Name] = "damaged"
		}
	}
	err, x.p.fail = x.p.fail, nil
	return err
}

// moveServer has two servers of the demo that can be copied. before runs
// before the background work starts.
func moveServer(t *testing.T, before ...func(*Server, *memory.Store)) (s *Server, st *memory.Store, p *movePanel, from, to core.Server, run func(page string)) {
	s, st, f, _ := liveServer(t)
	p = &movePanel{snaps: map[string]map[string]string{}, power: map[string]string{}, room: -1}
	s.Operator = moveOperator{fakeOperator{f}, p}
	inv, _, err := s.loadInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	from, to = inv.Servers[0], inv.Servers[1]
	p.files = map[string]map[string]string{from.Ref.ID: {"world/a": "new", "b": "same"}, to.Ref.ID: {"world/a": "old", "b": "same", "mine": "kept"}}
	p.power = map[string]string{from.Ref.ID: "running", to.Ref.ID: "offline"}
	s.Keys = &turn.Keys{}
	s.Jobs = &jobs.Runner{Store: st, Lock: s.actionLock(), Now: s.Now, Logf: s.Logf, Keys: s.Keys, Limits: s.JobLimits}
	for _, f := range before {
		f(s, st) // the loop reads the settings
	}
	s.RegisterJobs()
	loop, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); s.Jobs.Loop(loop) }()
	t.Cleanup(func() { stop(); <-ended })
	return s, st, p, from, to, func(page string) {
		t.Helper()
		id := strings.TrimPrefix(page, transfersPath+"/")
		// Long enough for a machine whose disk is slow for a while. What takes
		// that long is told, should the test fail after all.
		for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
			var open []store.Job
			list, _ := st.Jobs(t.Context(), 100)
			for _, j := range list {
				if j.Subject == id && j.Kind != jobExpire && j.Open() {
					open = append(open, j)
				}
			}
			if len(open) == 0 {
				if d := time.Since(start); d > 3*time.Second {
					t.Logf("the operation took %v", d)
				}
				return
			}
			if time.Since(start) > 30*time.Second {
				t.Fatalf("the operation does not end: %+v", open)
			}
		}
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
	told := func(state, step string) protocol.Transfer {
		t.Helper()
		got, err := s.tellTransfers(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		x := got.Transfers[0]
		if x.State != state || x.Step != step || x.Server != to.Ref.String() || x.External {
			t.Errorf("told %+v, want %s %q", x, state, step)
		}
		if raw, _ := json.Marshal(got); strings.Contains(string(raw), "node down") || strings.Contains(string(raw), "ops") || strings.Contains(string(raw), from.Ref.String()) {
			t.Errorf("told too much: %s", raw)
		}
		return x
	}
	if x := told(protocol.TransferStopped, "copy"); x.StepAt != 4 || x.StepsOf != 5 {
		t.Errorf("%+v", x)
	}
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
	if x := told(protocol.TransferReady, ""); x.Report == nil || !x.Report.Checked || x.Report.Files != 2 {
		t.Errorf("%+v", x.Report)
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
	told(protocol.TransferReturned, "")
	if x, _ := st.Transfers(t.Context(), 1); x[0].State != store.TransferReturned {
		t.Errorf("%+v", x[0])
	}

	// Once more, and kept.
	res, _ = send(to.Ref.ID)
	page = res.Header.Get("Location")
	wait(page)
	ops.post(page, page+"/garder", url.Values{})
	told(protocol.TransferKept, "")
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

func (x *movePlace) RemovePaths(_ context.Context, paths []string) error {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	for _, at := range paths {
		maps.DeleteFunc(x.p.files[x.id], func(f, _ string) bool { return f == at || strings.HasPrefix(f, at+"/") })
	}
	return nil
}

func (x *movePlace) TopNames(context.Context) ([]string, error) {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	names := map[string]bool{}
	for f := range x.p.files[x.id] {
		top, _, _ := strings.Cut(f, "/")
		names[top] = true
	}
	return slices.Collect(maps.Keys(names)), nil
}

// The old world of the target only leaves when it is asked for, and comes back
// with the rest.
func TestTargetWithFiles(t *testing.T) {
	s, st, p, from, to, wait := moveServer(t)
	p.files[to.Ref.ID] = map[string]string{"world/a": "old", "world/z": "old", "world_old/x": "old", "logs/1": "mine", "b": "same"}
	before := maps.Clone(p.files[to.Ref.ID])
	ops := loginAs(t, st, handler(t, s), "ops")
	const form = transfersPath + "/nouveau"
	open := form + "?source=" + url.QueryEscape(from.Ref.String()) + "&target=" + url.QueryEscape(to.Ref.String())
	_, body := ops.get(open)
	for _, w := range []string{"est pas vide", "world_old", `name="clear" value="1">`, "taille pas encore mesurée"} {
		if !strings.Contains(body, w) {
			t.Errorf("the form does not say %q", w)
		}
	}
	start := func(more url.Values) (string, string, store.Transfer) {
		t.Helper()
		more.Set("source", from.Ref.String())
		more.Set("target", to.Ref.String())
		more.Set("confirm", to.Ref.ID)
		res, _ := ops.post(form, form, more)
		page := res.Header.Get("Location")
		wait(page)
		_, body := ops.get(page)
		x, _ := st.Transfers(t.Context(), 1)
		return page, body, x[0]
	}
	back := func(page string) {
		t.Helper()
		ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
		wait(page)
		if !maps.Equal(p.files[to.Ref.ID], before) {
			t.Fatalf("not as before: %v", p.files[to.Ref.ID])
		}
	}

	page, body, x := start(url.Values{})
	if x.State != store.TransferReady || p.files[to.Ref.ID]["world/z"] != "old" || x.Report.Kept != 3 || !strings.Contains(body, "mélangé au nouveau") {
		t.Errorf("without asking: %+v, %v", x.Report, p.files[to.Ref.ID])
	}
	back(page)

	page, body, x = start(url.Values{"clear": {"1"}, "skip": {"logs"}})
	if want := map[string]string{"world/a": "new", "b": "same", "logs/1": "mine"}; x.State != store.TransferReady || !maps.Equal(p.files[to.Ref.ID], want) {
		t.Errorf("cleared: %s, %v", x.State, p.files[to.Ref.ID])
	}
	if x.Report.Removed != 2 || x.Report.Kept != 1 || strings.Contains(body, "mélangé au nouveau") || !strings.Contains(body, "Retirés de l'arrivée") {
		t.Errorf("%+v", x.Report)
	}
	back(page)

	// Cut halfway, then resumed: still clean, and still able to go back.
	p.fail = errors.New("node down")
	page, _, _ = start(url.Values{"clear": {"1"}})
	list, _ := st.Jobs(t.Context(), 1)
	ops.post(page, jobURL(list[0].ID)+"/reprendre", url.Values{})
	wait(page)
	if x, _ := st.Transfers(t.Context(), 1); x[0].State != store.TransferReady || x[0].Report.Removed != 3 || len(p.files[to.Ref.ID]) != 2 {
		t.Errorf("resumed: %+v, %v", x[0].Report, p.files[to.Ref.ID])
	}
	back(page)

	// An empty target has nothing to warn about.
	p.files[to.Ref.ID] = map[string]string{}
	if _, body := ops.get(open); strings.Contains(body, "est pas vide") || strings.Contains(body, `name="clear"`) {
		t.Error("a warning about an empty server")
	}
}

// A big copy that was cut only sends what is missing.
func TestBigCopyGoesOn(t *testing.T) {
	defer func(n int64) { bigCopy = n }(bigCopy)
	bigCopy = 1
	s, st, p, from, to, wait := moveServer(t)
	for _, f := range []string{"c", "d", "e"} { // no two fit in one piece
		p.files[from.Ref.ID][f] = strings.Repeat(f, 700<<10)
	}
	p.fail = errors.New("node down") // told after the first piece is written
	ops := loginAs(t, st, handler(t, s), "ops")
	const form = transfersPath + "/nouveau"
	res, _ := ops.post(form, form, url.Values{"source": {from.Ref.String()}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}})
	page := res.Header.Get("Location")
	wait(page)
	there := len(p.files[to.Ref.ID])
	if there == 3 || there == 6 {
		t.Fatalf("not halfway: %d files", there)
	}
	p.mu.Lock()
	p.unpacked = nil
	p.mu.Unlock()
	list, _ := st.Jobs(t.Context(), 1)
	ops.post(page, jobURL(list[0].ID)+"/reprendre", url.Values{})
	wait(page)
	x, _ := st.Transfers(t.Context(), 1)
	if x[0].State != store.TransferReady || x[0].Report.Sent != 4 || slices.Contains(p.unpacked, "c") || !slices.Contains(p.unpacked, "e") {
		t.Errorf("%+v, %+v, sent again: %q", x[0], x[0].Report, p.unpacked)
	}
	if !maps.Equal(p.files[to.Ref.ID], map[string]string{"world/a": "new", "b": "same", "mine": "kept", "c": p.files[from.Ref.ID]["c"], "d": p.files[from.Ref.ID]["d"], "e": p.files[from.Ref.ID]["e"]}) {
		t.Error("the files are not the ones of the source")
	}
	if len(p.snaps) != 2 {
		t.Errorf("%d snapshots left", len(p.snaps))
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

// TestOneOperationPerServer: a copy waits for an action, an action is refused
// during a copy, and it can be tried again.
func TestOneOperationPerServer(t *testing.T) {
	s, st, p, from, to, wait := moveServer(t)
	h := handler(t, s)
	ops, write := loginAs(t, st, h, "ops"), newToken(t, st, store.ScopeBillingWrite)

	held, err := s.Keys.Take(t.Context(), to.Ref.String())
	if err != nil {
		t.Fatal(err)
	}
	const form = transfersPath + "/nouveau"
	res, _ := ops.post(form, form, url.Values{"source": {from.Ref.String()}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}})
	page := res.Header.Get("Location")
	if !strings.HasPrefix(page, transfersPath+"/") {
		t.Fatalf("%d %s", res.StatusCode, page)
	}
	time.Sleep(100 * time.Millisecond)
	if list, _ := st.Jobs(t.Context(), 1); len(list) != 1 || list[0].State != store.JobQueued || p.n != 0 {
		t.Fatalf("the copy did not wait: %+v", list)
	}
	held()
	s.Jobs.Wake()
	wait(page)

	s.Operator = s.Operator.(moveOperator).fakeOperator
	held, err = s.Keys.Take(t.Context(), "pterodactyl:eu:11")
	if err != nil {
		t.Fatal(err)
	}
	inv, _, _ := s.loadInventory(t.Context())
	calls := len(p.snaps)
	restart := "/infra/serveurs/" + url.PathEscape("pterodactyl:eu:11")
	ops.post(restart+"/redemarrer", restart+"/redemarrer", url.Values{"confirm": {"11"}})
	if _, body := ops.get(restart); !strings.Contains(body, "est en cours sur ce serveur") {
		t.Error("the restart does not say why it was refused")
	}
	suspend := "/api/v1/services/" + url.PathEscape("clientxcms:main:101") + "/suspend"
	if code, body := apiPost(t, h, write, suspend, actionIn{Confirm: "101"}); code != http.StatusConflict || body["error"].(map[string]any)["code"] != "busy" {
		t.Errorf("suspended during a copy: %d %v", code, body)
	}
	if again, _, _ := s.loadInventory(t.Context()); len(again.Services) != len(inv.Services) || len(p.snaps) != calls {
		t.Error("something was done")
	}
	if log := auditText(t, st); strings.Contains(log, `"action":"restart"`) || strings.Contains(log, "clientxcms:main:101") {
		t.Errorf("an action that did not start is in the audit log:\n%s", log)
	}
	held()
	if code, body := apiPost(t, h, write, suspend, actionIn{Confirm: "101"}); code != http.StatusOK {
		t.Errorf("still refused: %d %v", code, body)
	}
}

func TestTooManyOperations(t *testing.T) {
	s, st, _, from, to, _ := moveServer(t)
	h := handler(t, s)
	ops := loginAs(t, st, h, "ops")
	var names []string
	for i := range 50 {
		names = append(names, fmt.Sprint("pterodactyl:eu:9", i))
	}
	held, err := s.Keys.Take(t.Context(), names...) // so that they all wait
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	for _, n := range names {
		e := store.Export{ID: n, Server: n, By: "ops"}
		if err := st.AddExport(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Jobs.AddFor(t.Context(), jobExport, e.ID, "ops"); err != nil {
			t.Fatal(err)
		}
	}
	const form = transfersPath + "/nouveau"
	res, _ := ops.post(form, form, url.Values{"source": {from.Ref.String()}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}})
	if list, _ := st.Transfers(t.Context(), 10); res.Header.Get("Location") != jobsPath || len(list) != 0 {
		t.Errorf("%d %s, %d transfers", res.StatusCode, res.Header.Get("Location"), len(list))
	}
}

// TestTwoCopiesAtOnce: each waits for the other in the middle, so one after
// the other would never end.
func TestTwoCopiesAtOnce(t *testing.T) {
	s, st, p, _, _, wait := moveServer(t)
	h := handler(t, s)
	ops := loginAs(t, st, h, "ops")
	inv, _, _ := s.loadInventory(t.Context())
	var refs []core.SourceRef
	for _, srv := range inv.Servers {
		if !srv.Suspended {
			refs = append(refs, srv.Ref)
		}
	}
	if len(refs) < 4 {
		t.Fatalf("%d servers", len(refs))
	}
	p.meet = &sync.WaitGroup{}
	p.meet.Add(2)
	const form = transfersPath + "/nouveau"
	var pages []string
	for i := range 2 {
		from, to := refs[2*i], refs[2*i+1]
		p.mu.Lock()
		p.files[from.ID], p.files[to.ID] = map[string]string{"a": from.ID}, map[string]string{"a": "old"}
		p.power[from.ID], p.power[to.ID] = "offline", "offline"
		p.mu.Unlock()
		res, _ := ops.post(form, form, url.Values{"source": {from.String()}, "target": {to.String()}, "confirm": {to.ID}})
		pages = append(pages, res.Header.Get("Location"))
	}
	for i, page := range pages {
		wait(page)
		if got := p.files[refs[2*i+1].ID]["a"]; got != refs[2*i].ID {
			t.Errorf("copy %d received the files of %q", i, got)
		}
	}
}
