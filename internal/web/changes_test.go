package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func allChanges(t *testing.T, old, cur *core.Inventory) string {
	t.Helper()
	s, _ := demoServer(t)
	handler(t, s) // sets the defaults
	sources, _ := comparableSources(old, cur)
	var out []string
	for _, k := range changeKinds {
		for _, c := range s.compare(newIndex(old), newIndex(cur), k.kind, sources) {
			line := c.What + " " + c.Kind + " " + c.Name
			for _, f := range c.Details {
				line += " [" + f.Field + ": " + f.Old + ">" + f.New + "]"
			}
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func TestCompareInventories(t *testing.T) {
	want := strings.Join([]string{
		"added service bob-creative",
		"edited service chloe-smp [Statut: Actif>Suspendu]",
		"removed server ancien-cs2",
		"added server bob-creative",
		"edited server bob-modded [État: En service>Suspendu] [Node: eu2>eu1]",
		"edited dns play.example.net [Adresse: 203.0.113.11>203.0.113.10]",
	}, "\n")
	if got := allChanges(t, demoInventoryBefore(), demoInventory()); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := allChanges(t, demoInventory(), demoInventory()); got != "" {
		t.Errorf("same inventory:\n%s", got)
	}
	// The panel may list the same addresses in another order.
	a, b := demoInventory(), demoInventory()
	a.Servers[0].IPs, b.Servers[0].IPs = ips("203.0.113.1", "203.0.113.2"), ips("203.0.113.2", "203.0.113.1")
	if got := allChanges(t, a, b); got != "" {
		t.Errorf("reordered addresses:\n%s", got)
	}
}

// A source that failed, or that was just added, must not look like a mass
// deletion or creation.
func TestCompareSkipsFailedSources(t *testing.T) {
	cur := demoInventory()
	cur.Sources[1].OK = false
	cur.Servers = nil
	if got := allChanges(t, demoInventoryBefore(), cur); strings.Contains(got, "server") {
		t.Errorf("failed panel compared:\n%s", got)
	}
	old := demoInventoryBefore()
	old.Sources = old.Sources[1:] // billing added since
	old.Services, old.Customers = nil, nil
	if got := allChanges(t, old, demoInventory()); strings.Contains(got, "service ") || strings.Contains(got, "customer") {
		t.Errorf("new billing source compared:\n%s", got)
	}
	if _, skipped := comparableSources(old, cur); strings.Join(skipped, ",") != "main,eu" {
		t.Errorf("skipped = %v", skipped)
	}
}

func TestChangesNeedHistory(t *testing.T) {
	st := memory.New()
	if err := st.SaveInventory(t.Context(), demoInventory()); err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st, Version: "test"}
	if _, body := get(t, handler(t, s), "/changements"); !strings.Contains(body, "au moins deux inventaires") {
		t.Error("one inventory: nothing to compare, and the page should say so")
	}
}

func TestChangesFilters(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	_, body := get(t, h, "/changements?kind=server&what=removed")
	if !strings.Contains(body, "ancien-cs2") || strings.Contains(body, "bob-modded") || strings.Contains(body, "play.example.net") {
		t.Error("filters ignored")
	}
}

// The page in French and in English, and on an empty store.
func TestChangesPageRenders(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	for path, want := range map[string][]string{
		"/changements": {"bob-creative", "ancien-cs2", "Disparu", "eu2 → eu1", "Actif → Suspendu", "203.0.113.11 → 203.0.113.10"},
	} {
		res, body := get(t, h, path)
		if res.StatusCode != http.StatusOK || strings.Contains(body, "<script") {
			t.Errorf("%s: status %d", path, res.StatusCode)
		}
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %q", path, w)
			}
		}
	}

	s, _ = demoServer(t)
	s.Lang = "en"
	h = handler(t, s)
	for path, want := range map[string]string{
		"/changements":          "Active → Suspended",
		"/changements?since=7d": "does not go back that far",
	} {
		_, body := get(t, h, path)
		if !strings.Contains(body, want) {
			t.Errorf("%s: missing %q", path, want)
		}
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if isFrench(line) {
				t.Errorf("%s: French left: %q", path, strings.TrimSpace(line))
			}
		}
	}

	if res, _ := get(t, handler(t, &Server{Store: memory.New(), Version: "test"}), "/changements"); res.StatusCode != http.StatusOK {
		t.Errorf("empty store: %d", res.StatusCode)
	}
}
