package web

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/probe"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

// fakeProber answers for the targets it knows, and refuses the others.
type fakeProber map[string]probe.Reading

func (f fakeProber) Probe(_ context.Context, c probe.Check) probe.Reading {
	if r, ok := f[c.Target]; ok {
		return r
	}
	return probe.Reading{Reason: probe.ReasonRefused}
}
func (fakeProber) Online(context.Context) bool               { return true }
func (fakeProber) Outside(context.Context, probe.Check) bool { return true }

func demoChecks(t testing.TB, s *Server) {
	s.Prober = fakeProber{
		"https://panel.example.net": {OK: true, Took: 84 * time.Millisecond},
		"play.example.net:25565":    {Reason: probe.ReasonRefused},
		"example.net":               {OK: true, Took: 9 * time.Millisecond},
		"https://shop.example.net":  {Reason: probe.ReasonStatus, Code: 503},
	}
	for _, c := range []probe.Check{
		{Name: "Panel", Kind: probe.KindHTTP, Target: "https://panel.example.net", SlowMS: 2000},
		{Name: "Boutique", Kind: probe.KindHTTP, Target: "https://shop.example.net"},
		{Name: "Serveur Minecraft de test", Kind: probe.KindTCP, Target: "play.example.net:25565"},
		{Name: "Domaine principal", Kind: probe.KindDNS, Target: "example.net", Record: "A"},
	} {
		if err := s.Settings.SaveCheck(t.Context(), c, 0, "demo"); err != nil {
			t.Fatal(err)
		}
	}
}

type heard struct {
	mu   sync.Mutex
	list []alert.Event
}

func (*heard) Name() string            { return "test" }
func (*heard) Wants(k alert.Kind) bool { return k == alert.KindCheck }
func (h *heard) Send(_ context.Context, e alert.Event) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.list = append(h.list, e)
	return nil
}
func (h *heard) take() []alert.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	l := h.list
	h.list = nil
	return l
}

func TestChecks(t *testing.T) {
	s, st, b := settingsBrowser(t)
	now := s.Now()
	s.Now = func() time.Time { return now }
	ears := &heard{}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{ears}, Now: s.Now}
	world := fakeProber{"game.example.net:25565": {OK: true, Took: 12 * time.Millisecond}}
	s.Prober = world
	look := func() { now = now.Add(time.Minute); s.lookAtChecks(t.Context()) }

	const add = checksPath + "/nouveau"
	if res, body := b.post(add+"?type=tcp", add, url.Values{"type": {"tcp"}, "name": {"Jeu"}, "target": {"no port"}}); res.StatusCode != 422 || !strings.Contains(body, "puis un port") || !strings.Contains(body, `value="no port"`) {
		t.Fatalf("wrong address: %d", res.StatusCode)
	}
	if res, _ := b.get(add + "?type=ping"); res.StatusCode != 404 {
		t.Error("unknown kind")
	}
	b.post(add+"?type=tcp", add, url.Values{"type": {"tcp"}, "name": {"Jeu <1>"}, "target": {"game.example.net:25565"}, "version": {"0"}})
	list := s.Settings.State().Checks
	if len(list) != 1 {
		t.Fatalf("%+v", list)
	}
	id := list[0].ID
	if _, body := b.get(checksPath); !strings.Contains(body, "Jeu &lt;1&gt;") || !strings.Contains(body, stateLabels[status.Unknown]) {
		t.Error("an address never looked at has no known state")
	}
	look()
	if _, body := b.get(checksPath); !strings.Contains(body, "12 ms") || !strings.Contains(body, stateLabels[status.Operational]) {
		t.Error("result not shown")
	}

	// It feeds the status page.
	const statusAdmin = "/infra/statut"
	if res, body := b.post(statusAdmin, "/infra/statut/composants", url.Values{"name": {"Serveur de jeu"}, "target": {checkTarget + id}, "public": {"1"}}); res.StatusCode != 303 {
		t.Fatalf("component: %d %s", res.StatusCode, body)
	}
	components, _ := st.StatusComponents(t.Context())
	var component status.Component
	for _, c := range components {
		if c.Target == checkTarget+id {
			component = c
		}
	}
	state := func() status.State {
		s.forgetBoard()
		board, err := s.board(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return board.States[component.ID]
	}
	if component.ID == "" || state() != status.Operational {
		t.Fatalf("%+v %s", component, state())
	}

	delete(world, "game.example.net:25565")
	look()
	if len(ears.take()) != 0 || state() != status.Operational {
		t.Error("an outage after one failure")
	}
	look()
	if got := ears.take(); len(got) != 1 || got[0].Resolved || !strings.Contains(got[0].Text(), "game.example.net:25565") || state() != status.Down {
		t.Errorf("%+v", got)
	}
	look()
	if len(ears.take()) != 0 {
		t.Error("told twice")
	}
	world["game.example.net:25565"] = probe.Reading{OK: true, Took: time.Millisecond}
	look()
	if got := ears.take(); len(got) != 1 || !got[0].Resolved {
		t.Errorf("%+v", got)
	}
	last, _ := st.LastPeriod(t.Context(), checkTarget+id)
	if last == nil || last.State != status.Operational {
		t.Errorf("history: %+v", last)
	}

	// Planned work is not an alert.
	end := now.Add(time.Hour)
	if err := st.InsertNotice(t.Context(), status.Notice{ID: "m", Kind: status.KindMaintenance, Title: "x", StartsAt: now, EndsAt: &end, Components: []string{component.ID}}); err != nil {
		t.Fatal(err)
	}
	delete(world, "game.example.net:25565")
	look()
	look()
	if got := ears.take(); len(got) != 0 {
		t.Errorf("alert during a maintenance: %+v", got)
	}
	now = end
	look()
	if len(ears.take()) != 1 {
		t.Error("still down after the maintenance, and nobody told")
	}

	// The status page uses it: it stays.
	b.post(checksPath, checksPath+"/"+id+"/retirer", url.Values{})
	if len(s.Settings.State().Checks) != 1 {
		t.Error("removed under the status page")
	}

	addUser(t, st, "tech", store.RoleTech)
	tech := &browser{t: t, h: b.h}
	tech.login("tech", testPassword)
	if _, body := tech.get(checksPath); !strings.Contains(body, "game.example.net") || strings.Contains(body, checksPath+"/nouveau") {
		t.Error("page of a technician")
	}
	if res, _ := tech.post("/compte", add, url.Values{"type": {"tcp"}, "name": {"x"}, "target": {"192.168.1.1:22"}}); res.StatusCode != 403 {
		t.Error("a technician can knock on any port")
	}
}
