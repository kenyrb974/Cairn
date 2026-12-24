package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestRoom(t *testing.T) {
	inv := demoInventory()
	fits := func(q url.Values) map[string]int {
		out := map[string]int{}
		for _, r := range newIndex(inv).room(q).Rows {
			out[r.Node.Name] = r.Fits
		}
		return out
	}
	// eu1: 6 GB and 290 GB left but only 3 allocations; eu2: 52 GB, 39 allocations.
	if got := fits(url.Values{"ram": {"1"}, "disk": {"10"}}); got["eu1"] != 3 || got["eu2"] != 39 {
		t.Errorf("1 GB: %v (allocations must cap)", got)
	}
	if got := fits(url.Values{"ram": {"4"}, "disk": {"20"}}); got["eu1"] != 1 || got["eu2"] != 13 {
		t.Errorf("4 GB: %v", got)
	}
	if got := fits(url.Values{"ram": {"0,5"}, "disk": {"500"}}); got["eu1"] != 0 || got["eu2"] != 2 {
		t.Errorf("500 GB of disk: %v", got)
	}
	d := newIndex(inv).room(url.Values{})
	if d.Rows[0].Node.Name != "eu2" || !d.Rows[0].Best || d.Rows[1].Best {
		t.Errorf("best node: %+v", d.Rows[0].Node.Name)
	}

	// A node in maintenance takes nothing, an unknown node is not "full".
	inv.Nodes[1].Maintenance = true
	inv.Nodes[0].Resources = nil
	d = newIndex(inv).room(url.Values{})
	if !d.NoRoom || !d.Unknown || d.Rows[0].Best {
		t.Errorf("maintenance and unknown: %+v", d)
	}
}

func TestRoomOversold(t *testing.T) {
	inv := demoInventory()
	inv.Nodes[0].Resources = &core.Resources{MemoryTotal: 1024, MemoryLimit: 1024, MemorySold: 1536, DiskTotal: 1024, DiskLimit: 1024}
	for _, r := range newIndex(inv).room(url.Values{}).Rows {
		if r.Node.Name == "eu1" && (r.Fits != 0 || r.Memory.Pct != 150 || r.Memory.Bar.Pct != 100 || r.Memory.Bar.Tone != "bad") {
			t.Errorf("oversold node: %+v", r)
		}
	}
}

func TestRoomRejectsBadSizes(t *testing.T) {
	ix := newIndex(demoInventory())
	for _, v := range []string{"0", "-1", "abc", "NaN", "Inf", "1e99"} {
		if d := ix.room(url.Values{"ram": {v}}); d.Error == "" || d.NoRoom {
			t.Errorf("ram=%s accepted", v)
		}
	}
	if d := ix.room(url.Values{"ram": {"0.0001"}, "disk": {"0.0001"}}); d.Error != "" {
		t.Error("a tiny size must not divide by zero")
	}
}

// The page in French and in English, and on an empty store.
func TestRoomPageRenders(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	for path, want := range map[string][]string{
		"/infra/capacite": {"eu1", "eu2", "58 / 64 Go", "Conseillé"},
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
		"/infra/capacite":         "without a memory or disk limit",
		"/infra/capacite?ram=900": "No node has room",
		"/infra/capacite?ram=x":   "Enter sizes",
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

	if res, _ := get(t, handler(t, &Server{Store: memory.New(), Version: "test"}), "/infra/capacite"); res.StatusCode != http.StatusOK {
		t.Errorf("empty store: %d", res.StatusCode)
	}
}
