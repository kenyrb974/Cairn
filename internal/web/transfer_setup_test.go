package web

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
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

func setupServer(t *testing.T) (s *Server, ops *browser, p *movePanel, from, to core.Server, wait func(string), last func() store.Transfer) {
	s, st, p, from, to, wait := moveServer(t)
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
