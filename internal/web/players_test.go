package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestPlayersSetting(t *testing.T) {
	s, st, b := settingsBrowser(t)
	if list, err := s.PlayerMeter().Usage(t.Context()); err != nil || list != nil || s.countsPlayers() != (settings.Players{}) {
		t.Fatalf("counted by default: %v, %v", list, err)
	}
	if _, body := b.get(performancePath); !strings.Contains(body, `name="count"`) {
		t.Error("the page does not offer it")
	}
	want := settings.Players{Count: true, Show: true}
	v := url.Values{"count": {"1"}, "show": {"1"}, "version": {"0"}}
	if res, _ := b.post(performancePath, playersPath, v); res.StatusCode != 303 || s.countsPlayers() != want {
		t.Fatalf("saved: %+v", s.countsPlayers())
	}
	if b.post(performancePath, playersPath, url.Values{"version": {"0"}}); s.countsPlayers() != want { // a page out of date
		t.Error("a change made in between was lost")
	}
	if !strings.Contains(auditText(t, st), "count=true show=true") {
		t.Error("not in the journal")
	}
	b2 := &browser{t: t, h: b.h}
	b2.login("ops", testPassword)
	if _, body := b2.get(performancePath); strings.Contains(body, `name="count"`) {
		t.Error("offered without the right")
	}
	if res, _ := b2.post("/compte", playersPath, url.Values{"version": {"1"}}); res.StatusCode != 403 || s.countsPlayers() != want {
		t.Error("changed without the right")
	}
}

// Customers see the players only when the hoster wants it, curves included.
func TestPublishPlayers(t *testing.T) {
	s, st, b := settingsBrowser(t)
	ctx, now := t.Context(), s.Now()
	const alice = "clientxcms:main:1"
	if err := st.CreateClientAccess(ctx, tenant.Access{ID: "a", Account: "a", Customer: alice, Rights: tenant.OwnerRights(), CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePortalSettings(ctx, tenant.Settings{Open: true}); err != nil {
		t.Fatal(err)
	}
	demoUsage(t, st, now)
	list, err := st.UsageNow(ctx, now.Add(-metrics.Every))
	if err != nil {
		t.Fatal(err)
	}
	n := 7.0
	for i := range list {
		list[i].Players, list[i].PlayersMax = &n, 20
	}
	if err := st.SaveUsage(ctx, list); err != nil {
		t.Fatal(err)
	}
	for i, p := range []settings.Players{{Count: true}, {Count: true, Show: true}, {Show: true}, {}} {
		if err := s.Settings.SavePlayers(ctx, p, i, "keny"); err != nil {
			t.Fatal(err)
		}
		if err := s.publishUsage(ctx); err != nil {
			t.Fatal(err)
		}
		got, err := st.ClientUsage(ctx, alice)
		if err != nil || len(got) != 1 {
			t.Fatalf("%v, %v", got, err)
		}
		if shown := got[0].CountsPlayers(); shown != (p.Count && p.Show) || shown && (*got[0].Players != 7 || got[0].PlayersMax != 20) {
			t.Errorf("%+v: %t", p, shown)
		}
	}
	_, body := b.get(performancePath)
	if !strings.Contains(body, "7 / 20") {
		t.Error("not on the page")
	}
	if _, body = b.get(performancePath + "/" + refURL(list[0].Ref)); !strings.Contains(body, "Joueurs") {
		t.Error("no curve")
	}
}

func TestCountStep(t *testing.T) {
	for hi, want := range map[int64]int64{0: 1, 5: 1, 6: 2, 20: 5, 37: 10, 51: 20, 1200: 500} {
		if got := countStep(hi); got != want {
			t.Errorf("%d: %d", hi, got)
		}
	}
}
