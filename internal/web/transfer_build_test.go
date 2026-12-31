package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// buildPanel is a movePanel that can also make servers.
type buildPanel struct {
	*movePanel
	room  core.NodeRoom
	fail  error
	built []core.Mold
	srv   core.Server
}

type buildOperator struct {
	fakeOperator
	b *buildPanel
}

func (o buildOperator) Adapter(string) (any, bool) { return o.b, true }

func (b *buildPanel) Mold(context.Context, string) (core.Mold, error) {
	return core.Mold{Name: "Alpha", MemoryMB: 1024, DiskMB: 100, Snapshots: 0, Databases: 1, Ports: []int{25565}, Environment: map[string]string{"QUERY_PORT": "25565", "PORT_MAX": "9", "KEY": "secret-env", "SEED": "25565"}}, nil
}

func (b *buildPanel) NodeRoom(context.Context, string) (core.NodeRoom, error) { return b.room, nil }

func (b *buildPanel) Build(_ context.Context, m core.Mold, _ string) (core.Server, []int, error) {
	if b.fail != nil {
		return core.Server{}, nil, b.fail
	}
	b.built = append(b.built, m)
	b.srv = core.Server{Ref: b.srv.Ref, Name: m.Name}
	b.srv.Ref.ID = "new" + strconv.Itoa(len(b.built))
	b.mu.Lock()
	defer b.mu.Unlock()
	b.files[b.srv.Ref.ID], b.power[b.srv.Ref.ID] = map[string]string{}, "offline"
	return b.srv, []int{25600}, nil
}

func (b *buildPanel) Server(_ context.Context, id string) (core.Server, error) {
	if id != b.srv.Ref.ID {
		return core.Server{Ref: core.SourceRef{System: b.srv.Ref.System, Instance: b.srv.Ref.Instance, ID: id}}, nil
	}
	return b.srv, nil
}

func TestCopyIntoANewServer(t *testing.T) {
	s, ops, p, from, _, wait, last := setupServer(t, func(s *Server, st *memory.Store) { withConsoleSettings(t, s, st) })
	inv, _, _ := s.loadInventory(t.Context())
	node := ""
	for _, n := range inv.Nodes {
		if n.Ref.System == from.Ref.System && n.Ref.Instance == from.Ref.Instance {
			node = n.Ref.ID
		}
	}
	b := &buildPanel{movePanel: p, room: core.NodeRoom{Ports: 1, MemoryMB: 2048, DiskMB: -1}, srv: core.Server{Ref: from.Ref}}
	s.Operator = buildOperator{s.Operator.(moveOperator).fakeOperator, b}
	res, body := ops.get(buildPath + "?source=" + url.QueryEscape(from.Ref.String()))
	if res.StatusCode != 200 || !strings.Contains(body, `value="Alpha (copie)"`) || !strings.Contains(body, "Nightly") || strings.Contains(body, "secret-env") {
		t.Fatalf("the form: %d", res.StatusCode)
	}
	send := func(change ...string) (*http.Response, string) {
		f := url.Values{"source": {from.Ref.String()}, "node": {node}, "name": {"Beta"}, "memory": {"1024"}, "disk": {"100"}, "cpu": {"0"}, "schedules": {"1"}, "confirm": {from.Ref.ID}, "test": {"1"}, "until": {"2030-01-31"}}
		for i := 0; i < len(change); i += 2 {
			f.Set(change[i], change[i+1])
		}
		return ops.post(buildPath, buildPath, f)
	}
	for _, c := range [][3]string{{"confirm", "x", "identifiant"}, {"node", "x", "Choisis la machine"}, {"name", " ", "Donne un nom"}, {"memory", "4096", "2048 Mo de mémoire"}, {"disk", "-1", "nombres entiers"}, {"rate", "x", "vitesse"}, {"until", "soon", "date de fin"}} {
		if res, body := send(c[0], c[1]); res.StatusCode != 422 || !strings.Contains(body, c[2]) {
			t.Errorf("%s=%s: %d", c[0], c[1], res.StatusCode)
		}
	}
	b.fail = &httpx.StatusError{Code: 403}
	if _, body := send(); !strings.Contains(body, "rien n&#39;a été fait") {
		t.Error("a refusal is not told")
	}
	b.fail = errors.New("cut")
	if _, body := send(); !strings.Contains(body, "regarde sur le panel si le serveur a été créé") {
		t.Error("an unknown outcome is not told")
	}
	if len(b.built) != 0 {
		t.Fatal("something was made")
	}
	b.fail = nil

	res, _ = send()
	page := res.Header.Get("Location")
	wait(page)
	x := last()
	if len(b.built) != 1 || x.State != store.TransferReady || !x.Built || !strings.HasSuffix(x.To, ":new1") || len(x.Ports) != 1 || x.Ports[0].To != 25600 {
		t.Fatalf("%+v, %+v", b.built, x)
	}
	if o := s.Settings.State().Own[x.To]; o.Use != core.UseTest || o.From != from.Ref.String() || o.Until.Format(time.DateOnly) != "2030-01-31" {
		t.Errorf("not kept as a test environment: %+v", o)
	}
	if m := b.built[0]; m.Name != "Beta" || m.Snapshots != 2 || len(m.Follow) != 1 || m.Follow[0] != "QUERY_PORT" {
		t.Errorf("%+v", m)
	}
	if p.files["new1"]["world/a"] != "new" || len(p.setups["new1"].Schedules) != 1 {
		t.Errorf("%+v, %+v", p.files["new1"], p.setups["new1"])
	}
	if res, body := send(); res.StatusCode != 422 || !strings.Contains(body, "déjà dans un transfert") || len(b.built) != 1 {
		t.Error("a second one before the decision")
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {"new1"}})
	wait(page)
	if _, body := ops.get(page); last().State != store.TransferReturned || len(p.files["new1"]) != 0 || !strings.Contains(body, "existe toujours") {
		t.Errorf("%+v", last())
	}
}
