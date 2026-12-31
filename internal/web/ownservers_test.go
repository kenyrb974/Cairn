package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestOwnServers(t *testing.T) {
	s, st := demoServer(t)
	withConsoleSettings(t, s, st)
	h := handler(t, s)
	ops := loginAs(t, st, h, "ops2", store.RoleTech)
	const server = "pterodactyl:eu:14"
	page := "/infra/serveurs/" + url.PathEscape(server)
	if _, body := ops.get(page); !strings.Contains(body, "Ce serveur n'est pas vendu ?") || !strings.Contains(body, "peut-être orphelin") {
		t.Fatal("the form is not there")
	}
	orphans := func() int {
		inv, _, err := s.loadInventory(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, f := range newIndex(inv).findings[server] {
			if f.Code == "D03" {
				n++
			}
		}
		return n
	}
	if orphans() != 1 {
		t.Fatal("not an orphan to begin with")
	}
	send := func(f url.Values) string {
		ops.post(page, page+"/usage", f)
		_, body := ops.get(page)
		return body
	}
	for _, f := range []url.Values{{"use": {"other"}}, {"use": {"test"}, "until": {"soon"}}, {"use": {"test"}, "from": {"pterodactyl:eu:999"}}} {
		if send(f); len(s.Settings.State().Own) != 0 {
			t.Errorf("%v was kept", f)
		}
	}
	future := s.Now().AddDate(0, 1, 0).Format(time.DateOnly)
	body := send(url.Values{"use": {"test"}, "from": {"pterodactyl:eu:11"}, "until": {future}, "note": {"<b>essai</b>"}})
	if !strings.Contains(body, "Environnement de test") || !strings.Contains(body, "survie-alice") || strings.Contains(body, "<b>essai") || orphans() != 0 {
		t.Error("not kept as a test environment")
	}
	if _, body := ops.get("/infra/serveurs?state=own"); !strings.Contains(body, "test-staff") || strings.Contains(body, "chloe-smp") {
		t.Error("the filter is wrong")
	}
	// Its last day has passed.
	past := s.Now().AddDate(0, 0, -20).Format(time.DateOnly)
	if body := send(url.Values{"use": {"test"}, "until": {past}}); !strings.Contains(body, "Date passée") || orphans() != 1 {
		t.Error("a past date says nothing")
	}
	send(url.Values{"use": {""}})
	if _, ok := s.Settings.State().Own[server]; ok || orphans() != 1 {
		t.Error("still kept")
	}
	// Who may only read changes nothing.
	view := loginAs(t, st, h, "compta2", store.RoleAccountant)
	view.post("/", page+"/usage", url.Values{"use": {core.UseInternal}})
	if len(s.Settings.State().Own) != 0 {
		t.Error("changed without the right")
	}
}
