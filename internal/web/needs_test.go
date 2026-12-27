package web

import (
	"html"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/capacity"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// demoRooms sells a little more of eu1 and eu2 each week.
func demoRooms(t testing.TB, st *memory.Store, now time.Time) {
	t.Helper()
	for ago := 20; ago > 0; ago-- {
		at := now.AddDate(0, 0, -7*ago)
		inv := &core.Inventory{CollectedAt: at}
		for _, n := range demoInventory().Nodes {
			if n.Resources == nil {
				continue
			}
			r := *n.Resources
			pace := int64(1 << 10)
			if n.Name == "eu2" {
				pace = 3 << 10
			}
			r.MemorySold -= pace * int64(ago)
			r.DiskSold -= 8 * pace * int64(ago)
			n.Resources = &r
			inv.Nodes = append(inv.Nodes, n)
		}
		if err := capacity.Record(t.Context(), st, inv, time.UTC); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMachineProfit(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	_, body := get(t, h, machineProfitPath)
	for _, w := range []string{"Machine par machine", "eu1", "web1", "Machines qui perdent de l&#39;argent"} {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q", w)
		}
	}
	_, body = get(t, h, machineProfitPath+"?machine=eu1")
	for _, w := range []string{"Services sur cette machine", "survie-alice", "Si toute sa mémoire était vendue"} {
		if !strings.Contains(body, w) {
			t.Errorf("eu1: missing %q", w)
		}
	}
	if res, _ := get(t, h, machineProfitPath+"?machine=nope"); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown machine: %d", res.StatusCode)
	}
}

func TestNeeds(t *testing.T) {
	s, st := demoServer(t)
	h := handler(t, s)
	if _, body := get(t, h, needsPath); !strings.Contains(body, "Il lui en faut quatre") || strings.Contains(body, "Mémoire à ajouter") {
		t.Error("a forecast without weeks")
	}
	demoRooms(t, st, demoNow)
	_, body := get(t, h, needsPath+"?months=12")
	// 4 GB a week, 58 left: 52 weeks need more, and eu2 is the largest.
	for _, w := range []string{"Machines à commander", "+4 Go", "+1 Go", "comme eu2", "128 Go / 1 800 Go", "Coût en plus"} {
		if !strings.Contains(strings.ReplaceAll(html.UnescapeString(body), "\u00a0", " "), w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(body, "Ce que disent les mesures") {
		t.Error("measures out of nowhere")
	}
	demoUsage(t, st, demoNow)
	s.watcher = nil
	s.watchOnce = sync.Once{} // looks again
	if _, body := get(t, h, needsPath); !strings.Contains(body, "Ce que disent les mesures") || !strings.Contains(body, "pve1") {
		t.Error("the forecasts of the measures are missing")
	}
	for _, q := range []string{"reserve=90", "reserve=x", "delai=-1"} {
		if res, body := get(t, h, needsPath+"?"+q); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "nombres entiers") {
			t.Errorf("%s: %d", q, res.StatusCode)
		}
	}
}

// A technician sees what to order, not what it costs.
func TestNeedsHideAmounts(t *testing.T) {
	s, st, _, h := liveServer(t)
	demoRooms(t, st, s.Now())
	b := loginAs(t, st, h, "tom", store.RoleTech)
	res, body := b.get(needsPath + "?months=12")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Machines à commander") {
		t.Fatalf("status %d", res.StatusCode)
	}
	if strings.Contains(body, "€") || strings.Contains(body, "Coût en plus") {
		t.Error("amounts shown without the finance permission")
	}
}
