package web

import (
	"cmp"
	"context"
	"errors"
	"io"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/dbcopy"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/transfer"
)

func (x *movePlace) Setup(context.Context) (core.Setup, error) {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	s := x.p.setups[x.id]
	return core.Setup{Variables: slices.Clone(s.Variables), Schedules: slices.Clone(s.Schedules)}, nil
}

func (x *movePlace) change(fn func(s *core.Setup)) error {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	s := x.p.setups[x.id]
	fn(&s)
	x.p.setups[x.id] = s
	return nil
}

func (x *movePlace) SetVariable(_ context.Context, key, value string) error {
	return x.change(func(s *core.Setup) {
		s.Variables = slices.Clone(s.Variables)
		s.Variables[slices.IndexFunc(s.Variables, func(v core.Variable) bool { return v.Key == key })].Value = value
	})
}

func (x *movePlace) AddSchedule(_ context.Context, a core.Schedule) (id string, err error) {
	x.p.n++
	a.ID, a.Active = strconv.Itoa(1000+x.p.n), false
	return a.ID, x.change(func(s *core.Setup) {
		s.Schedules = append(slices.Clone(s.Schedules), a)
	})
}

func (x *movePlace) StartSchedule(_ context.Context, a core.Schedule) error {
	return x.change(func(s *core.Setup) {
		s.Schedules = slices.Clone(s.Schedules)
		for i := range s.Schedules {
			s.Schedules[i].Active = s.Schedules[i].Active || s.Schedules[i].Name == a.Name
		}
	})
}

func (x *movePlace) DeleteSchedule(_ context.Context, id string) error {
	return x.change(func(s *core.Setup) {
		s.Schedules = slices.DeleteFunc(slices.Clone(s.Schedules), func(a core.Schedule) bool { return a.ID == id })
	})
}

func setupServer(t *testing.T, before ...func(*Server, *memory.Store)) (s *Server, ops *browser, p *movePanel, from, to core.Server, wait func(string), last func() store.Transfer) {
	s, st, p, from, to, wait := moveServer(t, before...)
	s.AccountBox = &secret.Box{Env: strings.Repeat("k", 40)}
	v := func(k, val string) core.Variable { return core.Variable{Key: k, Value: val, Editable: true} }
	p.setups = map[string]core.Setup{
		from.Ref.ID: {Variables: []core.Variable{v("VERSION", "secret-new"), v("QUERY_PORT", "1")}, Schedules: []core.Schedule{{ID: "1", Name: "Nightly", Active: true}}},
		to.Ref.ID:   {Variables: []core.Variable{v("VERSION", "secret-old"), v("QUERY_PORT", "2")}},
	}
	return s, loginAs(t, st, handler(t, s), "ops"), p, from, to, wait, func() store.Transfer {
		l, err := st.Transfers(t.Context(), 1)
		if err != nil || len(l) == 0 {
			t.Fatal("no transfer")
		}
		return l[0]
	}
}

func TestTransferCarriesTheSetup(t *testing.T) {
	_, ops, p, from, to, wait, last := setupServer(t)
	const form = transfersPath + "/nouveau"
	_, body := ops.get(form + "?source=" + url.QueryEscape(from.Ref.String()) + "&target=" + url.QueryEscape(to.Ref.String()))
	if !strings.Contains(body, `value="VERSION" checked`) || !strings.Contains(body, `value="QUERY_PORT">`) || !strings.Contains(body, "Nightly") || strings.Contains(body, "secret-") {
		t.Error("the choice of what to carry")
	}
	send := func(extra url.Values) string {
		f := url.Values{"source": {from.Ref.String()}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}}
		for k, v := range extra {
			f[k] = v
		}
		res, _ := ops.post(form, form, f)
		page := res.Header.Get("Location")
		wait(page)
		return page
	}
	target := func() core.Setup { p.mu.Lock(); defer p.mu.Unlock(); return p.setups[to.Ref.ID] }

	// Nothing ticked: only the files.
	page := send(nil)
	if x := last(); x.Setup() || target().Variables[0].Value != "secret-old" || len(target().Schedules) != 0 {
		t.Errorf("%+v, %+v", x, target())
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)

	// Carried, then put back.
	all := url.Values{"variable": {"VERSION", "NOT_OFFERED"}, "schedules": {"1"}}
	page = send(all)
	x := last()
	if x.State != store.TransferReady || !slices.Equal(x.Variables, []string{"VERSION"}) || target().Variables[0].Value != "secret-new" || target().Variables[1].Value != "2" {
		t.Errorf("%+v, %+v", x, target())
	}
	if x.Undo == "" || strings.Contains(x.Undo, "secret") {
		t.Error("the values before are not sealed")
	}
	if len(target().Schedules) != 1 || target().Schedules[0].Active {
		t.Errorf("%+v", target().Schedules)
	}
	if _, body := ops.get(page); !strings.Contains(body, "1 variable(s) et 1 tâche(s) planifiée(s) reprises") || strings.Contains(body, "secret-") {
		t.Error("the page of the copy")
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)
	if x = last(); x.State != store.TransferReturned || x.Undo != "" || target().Variables[0].Value != "secret-old" || len(target().Schedules) != 0 {
		t.Errorf("not as before: %+v, %+v", x, target())
	}

	// Carried, then kept: the schedules start.
	page = send(all)
	ops.post(page, page+"/garder", url.Values{})
	if x = last(); x.State != store.TransferAccepted || x.Undo != "" || !target().Schedules[0].Active {
		t.Errorf("%+v, %+v", x, target())
	}
}

// TestTransferLinksTheService: only for those who may change the settings,
// and once.
func TestTransferLinksTheService(t *testing.T) {
	s, st, _, _ := liveServer(t)
	inv, _, _ := s.loadInventory(t.Context())
	ix := newIndex(inv)
	if len(inv.Links) == 0 {
		t.Fatal("no link")
	}
	free := ix.freeServers("")
	l := inv.Links[0]
	x := store.Transfer{From: l.Server.String(), To: free[0].Ref.String(), State: store.TransferAccepted}
	withConsoleSettings(t, s, st)
	if s.linkAfter(ix, x, "") != nil {
		t.Error("offered to nobody in particular")
	}
	ix.who = &viewer{User: store.User{Name: "x", Roles: []string{store.RoleAdmin}}}
	got := s.linkAfter(ix, x, "")
	if got == nil || got.Ref != l.Service.String() {
		t.Fatalf("%+v", got)
	}
	x.State = store.TransferReady
	if s.linkAfter(ix, x, "") != nil {
		t.Error("offered before the decision")
	}
	x.State, x.To = store.TransferAccepted, l.Server.String()
	if s.linkAfter(ix, x, "") != nil {
		t.Error("offered although it is done")
	}
}

func TestRemaining(t *testing.T) {
	at := time.Now().Add(-2 * time.Minute)
	st := store.JobStep{State: store.JobRunning, Since: &at, First: 100, Done: 200, Total: 1400}
	if got := remainingLabel(st); got != "Encore environ 24 min" {
		t.Error(got)
	}
	st.Total = 6900
	if got := remainingLabel(st); got != "Encore environ 2 h 14 min" {
		t.Error(got)
	}
	st.Total = 210
	if got := remainingLabel(st); got != "Encore moins d'une minute" {
		t.Error(got)
	}
	for name, change := range map[string]func(*store.JobStep){
		"nothing done": func(s *store.JobStep) { s.Done = 100 },
		"no total":     func(s *store.JobStep) { s.Total = 0 },
		"just started": func(s *store.JobStep) { now := time.Now(); s.Since = &now },
		"ended":        func(s *store.JobStep) { s.State = store.JobDone },
	} {
		x := st
		change(&x)
		if got := remainingLabel(x); got != "" {
			t.Errorf("%s: %s", name, got)
		}
	}
}

var _ core.Tuner = (*movePlace)(nil)

// databasePanel gives the servers of a movePanel databases of their own.
type databasePanel struct {
	list map[string][]core.Database
	n    int
	// By the name of the database.
	closed map[string]error // cannot be entered
	broken map[string]error // cannot be copied
	filled map[string]string
	mu     sync.Mutex         // the form tries several at once
	last   core.Database      // tried
	taken  string             // was there without the panel knowing
	shut   error              // the target cannot be entered
	cut    context.CancelFunc // called once, in the middle of a copy
}

func (x *movePlace) Databases(context.Context) ([]core.Database, error) {
	if x.p.data == nil {
		return nil, nil
	}
	return slices.Clone(x.p.data.list[x.id]), nil
}

func (x *movePlace) AddDatabase(_ context.Context, name, remote string) (core.Database, error) {
	d := x.p.data
	d.n++
	made := core.Database{ID: "db" + strconv.Itoa(d.n), Name: "s2_" + name, Host: "db.test", Port: 3306, User: "u2", Password: "secret-db", Remote: remote}
	d.list[x.id] = append(d.list[x.id], made)
	return made, nil
}

func (x *movePlace) DeleteDatabase(_ context.Context, id string) error {
	x.p.data.list[x.id] = slices.DeleteFunc(x.p.data.list[x.id], func(a core.Database) bool { return a.ID == id })
	return nil
}

func (d *databasePanel) Try(_ context.Context, x core.Database) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.last = x
	return d.closed[x.Name]
}

func (d *databasePanel) Empty(_ context.Context, x core.Database) (bool, error) {
	return x.Name != d.taken, d.shut
}

func (d *databasePanel) Copy(ctx context.Context, src, dst core.Database, progress func(done, total int64)) (dbcopy.Result, error) {
	progress(1, 2)
	if d.cut != nil {
		d.cut()
		d.cut = nil
		<-ctx.Done()
		return dbcopy.Result{}, ctx.Err()
	}
	if err := d.broken[src.Name]; err != nil {
		return dbcopy.Result{}, err
	}
	d.filled[dst.ID] = src.Name
	return dbcopy.Result{Tables: 2, Rows: 1234, Left: []dbcopy.Left{{Name: "clean", Why: "refused event"}}}, nil
}

func (d *databasePanel) Dump(_ context.Context, x core.Database, w io.Writer, cut func() error, progress func(int64)) (dbcopy.Result, error) {
	if _, err := io.WriteString(w, "INSERT "+x.Name+";\n"); err != nil {
		return dbcopy.Result{}, err
	}
	progress(1)
	if err := cmp.Or(d.closed[x.Name], d.broken[x.Name], cut()); err != nil {
		return dbcopy.Result{}, err
	}
	return dbcopy.Result{Tables: 2, Rows: 1234}, nil
}

func (x *movePlace) RemoveFolder(_ context.Context, name string) error {
	x.p.mu.Lock()
	defer x.p.mu.Unlock()
	x.p.removed = append(x.p.removed, name)
	maps.DeleteFunc(x.p.files[x.id], func(f, _ string) bool { return strings.HasPrefix(f, name+"/") })
	return nil
}

func TestTransferCopiesDatabases(t *testing.T) {
	s, ops, p, from, to, wait, last := setupServer(t)
	db := func(id, name string) core.Database {
		return core.Database{ID: id, Name: name, Host: "db.test", Port: 3306, Password: "secret-db", Remote: "%"}
	}
	d := &databasePanel{closed: map[string]error{"s1_far": transfer.ErrNoPassword}, broken: map[string]error{}, filled: map[string]string{}, list: map[string][]core.Database{
		from.Ref.ID: {db("a", "s1_plugins"), db("b", "s1_stats"), db("c", "s1_far"), db("d", "s1_mine")}, to.Ref.ID: {db("z", "s2_mine")}}}
	p.data, p.dbs, s.Copier = d, 4, d
	const form = transfersPath + "/nouveau"
	open := form + "?source=" + url.QueryEscape(from.Ref.String()) + "&target=" + url.QueryEscape(to.Ref.String())
	_, body := ops.get(open)
	for _, w := range []string{`value="s1_plugins" checked`, `value="s1_far" disabled`, `value="s1_mine" disabled`, "ne donne pas le mot de passe"} {
		if !strings.Contains(body, w) {
			t.Errorf("the form lacks %s", w)
		}
	}
	send := func(names ...string) (int, string) {
		res, _ := ops.post(form, form, url.Values{"source": {from.Ref.String()}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}, "database": names})
		page := res.Header.Get("Location")
		if page != "" {
			wait(page)
		}
		return res.StatusCode, page
	}
	if code, _ := send("s1_far"); code != 422 {
		t.Errorf("one Cairn cannot enter: %d", code)
	}
	p.room = 1
	if code, _ := send("s1_plugins", "s1_stats"); code != 422 {
		t.Errorf("more than the limit: %d", code)
	}
	p.room = -1

	// One is copied; the other one is told, and leaves nothing behind.
	d.broken["s1_stats"] = errors.New("table x : odd")
	_, page := send("s1_plugins", "s1_stats")
	x := last()
	if x.State != store.TransferReady || len(x.Report.Copied) != 1 || x.Report.Copied[0].To != "s2_plugins" || x.Report.Copied[0].Rows != 1234 || x.Report.Alone() != 3 || len(x.Left) != 2 {
		t.Fatalf("%+v, %+v", x, x.Report)
	}
	if l := d.list[to.Ref.ID]; len(l) != 2 || l[0].ID != "z" || d.filled[l[1].ID] != "s1_plugins" {
		t.Errorf("%+v", l)
	}
	if _, body := ops.get(page); !strings.Contains(body, "s2_plugins") || !strings.Contains(body, "table x : odd") || strings.Contains(body, "secret-db") {
		t.Error("the page of the copy")
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)
	if x := last(); x.State != store.TransferReturned || len(d.list[to.Ref.ID]) != 1 || len(d.list[from.Ref.ID]) != 4 {
		t.Errorf("%+v, %+v", x, d.list)
	}
}

// Cut in the middle of the second one: the first is kept, the second is made
// again from nothing.
func TestCopyDatabasesResumes(t *testing.T) {
	p := &movePanel{data: &databasePanel{filled: map[string]string{}, list: map[string][]core.Database{"1": {{ID: "a", Name: "s1_a"}, {ID: "b", Name: "s1_b"}}}}}
	src, dst := &movePlace{p: p, id: "1"}, &movePlace{p: p, id: "2"}
	var u transfer.Undo
	run := func(ctx context.Context, want ...string) ([]transfer.Left, error) {
		return transfer.CopyDatabases(ctx, src, dst, p.data, want, &u, func() error { return nil }, func(int64, int64) {})
	}
	if _, err := run(t.Context(), "s1_a"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	p.data.cut = cancel
	if _, err := run(ctx, "s1_a", "s1_b"); !errors.Is(err, context.Canceled) || len(u.Databases) != 2 || u.Databases[1].Done {
		t.Fatalf("%v, %+v", err, u)
	}
	left, err := run(t.Context(), "s1_a", "s1_b", "s1_gone")
	if err != nil || len(left) != 3 || len(p.data.list["2"]) != 2 || p.data.n != 3 || p.data.filled["db1"] != "s1_a" || p.data.filled["db3"] != "s1_b" {
		t.Errorf("%v, %+v, %+v, %+v", err, left, p.data.list["2"], p.data.filled)
	}
}

// A panel may give a database that was there before: it is never deleted.
func TestCopyDatabasesSparesOthers(t *testing.T) {
	p := &movePanel{data: &databasePanel{taken: "s2_a", filled: map[string]string{}, list: map[string][]core.Database{"1": {{ID: "a", Name: "s1_a"}, {ID: "b", Name: "s1_b"}}}}}
	src, dst := &movePlace{p: p, id: "1"}, &movePlace{p: p, id: "2"}
	var u transfer.Undo
	saves, fail := 0, -1
	save := func() error {
		if saves++; saves == fail {
			return errors.New("cut")
		}
		return nil
	}
	run := func(want ...string) ([]transfer.Left, error) {
		return transfer.CopyDatabases(t.Context(), src, dst, p.data, want, &u, save, func(int64, int64) {})
	}
	left, err := run("s1_a", "s1_b")
	if err != nil || len(left) != 2 || len(u.Databases) != 1 || u.Databases[0].From != "s1_b" || len(p.data.list["2"]) != 2 {
		t.Fatalf("%v, %+v, %+v", err, left, u)
	}
	if _, err := transfer.DropDatabases(t.Context(), dst, &u, save); err != nil || len(p.data.list["2"]) != 1 || p.data.list["2"][0].Name != "s2_a" {
		t.Errorf("%v, %+v", err, p.data.list["2"])
	}

	// Cut before it is known to be empty: told, not deleted, and used again.
	p.data.list["2"], p.data.taken = nil, ""
	saves, fail = 0, 1
	if _, err := run("s1_a"); err == nil || len(p.data.list["2"]) != 1 {
		t.Fatalf("%v, %+v", err, p.data.list["2"])
	}
	v := transfer.Undo{Databases: slices.Clone(u.Databases)}
	if left, err := transfer.DropDatabases(t.Context(), dst, &v, save); err != nil || len(left) != 1 || len(p.data.list["2"]) != 1 {
		t.Errorf("%v, %+v", err, left)
	}
	if _, err := run("s1_a"); err != nil || len(p.data.list["2"]) != 1 || !u.Databases[0].Done {
		t.Errorf("%v, %+v, %+v", err, p.data.list["2"], u)
	}

	// One Cairn cannot enter may hold anything.
	p.data.shut = errors.New("closed")
	if left, err := run("s1_b"); err != nil || len(left) != 1 || len(p.data.list["2"]) != 2 {
		t.Errorf("%v, %+v, %+v", err, left, p.data.list["2"])
	}
}
