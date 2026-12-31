package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// fall writes a stop that ended with a restart at a time.
func fall(t testing.TB, st *memory.Store, id, name string, at time.Time, cause core.StopCause, memory float64) {
	t.Helper()
	s := metrics.Stop{Ref: ref("pterodactyl", "eu", id), Kind: core.UsageServer, Name: name, Host: "eu-1", From: at.Add(-2 * time.Minute), Seen: at.Add(time.Minute), Started: at, Cause: cause, Tries: 3}
	if memory > 0 {
		s.Memory = &memory
	}
	if err := st.SaveStops(context.Background(), []metrics.Stop{s}); err != nil {
		t.Fatal(err)
	}
}

func TestStopsPage(t *testing.T) {
	s, st, _, _ := liveServer(t)
	b := &browser{t: t, h: handler(t, s)}
	b.login("keny", testPassword)
	if res, body := b.get(stopsPath); res.StatusCode != http.StatusOK || !strings.Contains(body, "Aucun arrêt connu") {
		t.Fatalf("empty: %d", res.StatusCode)
	}
	for i := range 4 {
		fall(t, st, "11", "survie-alice", demoNow.Add(-time.Duration(i+1)*5*time.Hour), core.StopUnexpected, 97)
	}
	fall(t, st, "12", "bob-modded", demoNow.Add(-3*time.Hour), core.StopAsked, 0)
	fall(t, st, "12", "bob-modded", demoNow.Add(-20*24*time.Hour), "", 0)
	_, body := b.get(stopsPath)
	hasTexts(t, "page", body, "survie-alice", "Mémoire presque pleine juste avant", "4 sur 4", "bob-modded", "Demandé", "Sans demande", "/infra/serveurs/")
	if strings.Contains(body, "Inconnue") || strings.Contains(body, "En même temps que") {
		t.Error("shows what is older, or what did not happen")
	}
	if _, body = b.get(stopsPath + "?periode=30j"); !strings.Contains(body, "Inconnue") {
		t.Error("30 days")
	}
	_, body = b.get(stopsURL(ref("pterodactyl", "eu", "12")))
	if strings.Contains(body, "survie-alice") || !strings.Contains(body, "Voir toutes les machines") {
		t.Error("one machine shows the others")
	}
}

func TestStopsAPI(t *testing.T) {
	s, st := demoServer(t)
	fall(t, st, "11", "survie-alice", demoNow.Add(-time.Hour), core.StopUnexpected, 97)
	fall(t, st, "12", "bob-modded", demoNow.Add(-2*time.Hour), "", 0)
	h, tok := handler(t, s), newToken(t, st, store.ScopeInfra)
	code, body := apiGet(t, h, tok, "/api/v1/stops")
	if code != http.StatusOK || len(data(body)) != 2 {
		t.Fatalf("%d %v", code, body)
	}
	if x := data(body)[0].(map[string]any); x["cause"] != "unexpected" || x["memory_pct"] != 97.0 || x["started_at"] == nil {
		t.Errorf("%v", x)
	}
	for q, want := range map[string]int{"cause=unknown": 1, "cause=asked": 0, "machine=" + url.QueryEscape("pterodactyl:eu:11"): 1, "period=24h": 2} {
		if _, body := apiGet(t, h, tok, "/api/v1/stops?"+q); len(data(body)) != want {
			t.Errorf("%s: %v", q, body)
		}
	}
	if code, _ := apiGet(t, h, tok, "/api/v1/stops?period=2h"); code != http.StatusBadRequest {
		t.Errorf("bad period: %d", code)
	}
	if code, _ := apiGet(t, h, newToken(t, st, store.PermCustomers), "/api/v1/stops"); code != http.StatusForbidden {
		t.Errorf("without the right: %d", code)
	}
}

type stopsChannel struct{ usageChannel }

func (*stopsChannel) Wants(k alert.Kind) bool { return k == alert.KindStops }

func TestAlertStops(t *testing.T) {
	s, st := demoServer(t)
	now := demoNow
	s.Now = func() time.Time { return now }
	c := &stopsChannel{}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{c}, Now: s.Now}
	for i, step := range []struct {
		after time.Duration
		cause core.StopCause
		sent  int
		over  bool
	}{
		{time.Hour, core.StopUnexpected, 0, false}, {time.Hour, core.StopUnexpected, 0, false}, {time.Hour, core.StopAsked, 0, false},
		{time.Hour, core.StopUnexpected, 1, false}, {time.Hour, core.StopUnexpected, 0, false},
		{23 * time.Hour, "", 0, false}, {2 * time.Hour, "", 1, true},
	} {
		now = now.Add(step.after)
		if step.cause != "" {
			fall(t, st, "11", "survie-alice", now.Add(-time.Minute), step.cause, 0)
		}
		c.got = nil
		s.AlertUsage(t.Context())
		if len(c.got) != step.sent || step.sent == 1 && (c.got[0].Resolved != step.over || !strings.Contains(c.got[0].Lines[0], "survie-alice (eu-1) : ")) {
			t.Errorf("step %d: %+v", i, c.got)
		}
	}
}

// The ticket and the assistant tell the same.
func TestStopsInTicket(t *testing.T) {
	s, _, _, b := ticketServer(t)
	st := s.Store.(*memory.Store)
	for i := range 2 {
		fall(t, st, "11", "survie-alice", s.Now().Add(-time.Duration(i+1)*time.Hour), core.StopUnexpected, 98)
	}
	_, body := b.get(ticketURL("clientxcms:main:41"))
	hasTexts(t, "ticket", body, "Arrêts sans demande depuis 7 jours", "survie-alice · 2")
	inv, _, err := s.loadInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ix := newIndex(inv)
	tell := func(role string) string {
		ix.who = &viewer{User: store.User{Roles: []string{role}}}
		_, facts, _ := s.facts(t.Context(), ix, "pterodactyl:eu:11")
		return strings.Join(facts, "\n")
	}
	if !strings.Contains(tell(store.RoleAdmin), "au moins 2 fois sans demande connue") {
		t.Errorf("assistant: %s", tell(store.RoleAdmin))
	}
	if strings.Contains(tell(store.RoleNetwork), "sans demande") {
		t.Error("told without the right")
	}
}

type reasonMeter struct{ core.Meter }

func (reasonMeter) StopCause(context.Context, core.SourceRef, time.Time, time.Time) (core.StopCause, error) {
	return core.StopAsked, nil
}

// The recorder gets its meters wrapped: the cause must come through.
func TestStopCauseThroughPlace(t *testing.T) {
	s, _ := demoServer(t)
	all := s.PlaceMeters(map[string]core.Meter{"panel": reasonMeter{}, "other": struct{ core.Meter }{}})
	for name, want := range map[string]core.StopCause{"panel": core.StopAsked, "other": ""} {
		sr, ok := all[name].(core.StopReader)
		if !ok {
			t.Fatalf("%s: the wrapper hides it", name)
		}
		if got, err := sr.StopCause(t.Context(), core.SourceRef{}, demoNow, demoNow); got != want || (err != nil) != (want == "") {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}
