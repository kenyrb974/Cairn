package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestChurnPage(t *testing.T) {
	s, st := demoServer(t)
	demoGrowth(t, st, demoNow)
	_, body := get(t, handler(t, s), churnPath)
	for _, w := range []string{"Services arrêtés, par mois", "Comment ils se sont arrêtés", "Effacé de la facturation", "après 3 mois", "Revenu perdu"} {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q", w)
		}
	}
	s, st = demoServer(t)
	demoGrowth(t, st, demoNow)
	s.Lang = "en"
	if _, body := get(t, handler(t, s), churnPath); !strings.Contains(body, "after 3 months") || !strings.Contains(body, "How they ended") {
		t.Error("not translated")
	}
}

// Staff sees the services that stop, never what they paid.
func TestChurnHidesAmounts(t *testing.T) {
	s, st, _, h := liveServer(t)
	demoGrowth(t, st, s.Now())
	b := loginAs(t, st, h, "sam", store.RoleStaff)
	if res, body := b.get(churnPath); res.StatusCode != http.StatusOK || !strings.Contains(body, "Offre par offre") {
		t.Fatalf("staff cannot read the page: %d", res.StatusCode)
	} else if strings.Contains(body, "Revenu perdu") || strings.Contains(body, "€") {
		t.Error("amounts shown without the finance permission")
	}
}

func TestHowEnded(t *testing.T) {
	for st, want := range map[core.ServiceStatus]string{core.StatusCancelled: howCancelled, core.StatusExpired: howExpired, core.StatusActive: howBack, core.StatusPending: howOther} {
		if got := howEnded(&core.Service{Status: st}); got != want {
			t.Errorf("%s: %s", st, got)
		}
	}
	if howEnded(nil) != howGone {
		t.Error("a deleted service")
	}
}

func TestSimulationPage(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	if _, body := get(t, h, simulationPath); strings.Contains(body, "Écart sur 12 mois") {
		t.Error("a result without a question")
	}
	for _, q := range []string{"prix=abc", "prix=-3", "remise=120", "perte=NaN"} {
		if res, body := get(t, h, simulationPath+"?offre=Minecraft+4+Go&"+q); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Essai refusé") {
			t.Errorf("%s: %d", q, res.StatusCode)
		}
	}
	// The same price is not a change; an unknown offer falls back on the first.
	if _, body := get(t, h, simulationPath+"?offre=Rien&prix=8&actuels=1"); strings.Contains(body, "Écart sur 12 mois") || !strings.Contains(body, "Minecraft 4 Go") {
		t.Error("nothing changed, yet a result")
	}
}

func TestRecentArrivals(t *testing.T) {
	inv := &core.Inventory{}
	var subs []finance.Subscription
	add := func(id, day string, st core.ServiceStatus, offer string) {
		at, _ := time.Parse("2006-01-02", day)
		r := ref("clientxcms", "main", id)
		inv.Services = append(inv.Services, core.Service{Ref: r, CreatedAt: at, Status: st})
		subs = append(subs, finance.Subscription{Service: r.String(), Offer: offer})
	}
	add("1", "2026-09-01", core.StatusActive, "A")
	add("2", "2026-11-30", core.StatusCancelled, "A")
	add("3", "2026-12-02", core.StatusActive, "A") // this month is not over
	add("4", "2026-08-31", core.StatusActive, "A")
	add("5", "2026-10-10", core.StatusPending, "A")
	add("6", "2026-10-10", core.StatusActive, "B")
	if got := recentArrivals(inv, subs, "A", demoNow); got != 2.0/3 {
		t.Errorf("arrivals = %v", got)
	}
}
