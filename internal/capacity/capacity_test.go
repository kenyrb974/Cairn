package capacity

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

var now = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

func mark(ago int, node string, mem int64) Mark {
	return Mark{Week: WeekOf(now.AddDate(0, 0, -7*ago), time.UTC), Node: node, Room: Room{Memory: mem, MemoryLimit: 1000, Disk: 100, DiskLimit: 1000}}
}

func TestWeekOf(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	for in, want := range map[string]string{"2026-12-21T00:00:00Z": "2026-12-21", "2026-12-27T22:59:00Z": "2026-12-21", "2026-12-27T23:30:00Z": "2026-12-28", "2027-01-01T12:00:00Z": "2026-12-28"} {
		at, _ := time.Parse(time.RFC3339, in)
		if got := WeekOf(at, paris); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestPlan(t *testing.T) {
	var marks []Mark
	for ago := 10; ago > 0; ago-- {
		if ago != 4 { // its panel was down
			marks = append(marks, mark(ago, "a", int64(700-20*ago)))
		}
		marks = append(marks, mark(ago, "b", 300))
	}
	marks = append(marks, mark(3, "c", 200), mark(2, "c", 200), mark(1, "c", 200)) // came three weeks ago
	cur := []Mark{mark(0, "a", 700), mark(0, "b", 300), mark(0, "c", 200)}
	all, nodes := Plan(marks, cur, map[string]bool{"b": true}, 0, now)

	a := nodes["a"].Memory
	if !a.Known || math.Abs(a.Pace-20) > 1e-6 || a.FullAt.Sub(now).Round(time.Hour) != 15*7*24*time.Hour {
		t.Errorf("a: %+v", a)
	}
	if b := nodes["b"]; !b.Memory.Known || b.Memory.Pace != 0 || !b.FullAt().IsZero() {
		t.Errorf("b does not move: %+v", b)
	}
	if c := nodes["c"].Memory; !c.Known || c.Pace != 0 {
		t.Errorf("c: %+v", c)
	}
	// b takes nothing new: a and c have 300 + 800 left. The hole is skipped.
	if all.Memory.Free() != 1100 || all.Weeks != 10 || all.Memory.Pace < 20 || all.Memory.Pace > 60 {
		t.Errorf("all: %+v", all)
	}
	if !all.FullAt().Equal(all.Memory.FullAt) {
		t.Error("the memory runs out first")
	}

	// A quarter kept free: 750 is the limit, 50 left.
	_, nodes = Plan(marks, cur, nil, 25, now)
	if got := nodes["a"].Memory.FullAt.Sub(now).Round(time.Hour); got != 60*time.Hour*7 {
		t.Errorf("with a reserve: %v", got)
	}
	if got := a.Missing(20, 0); got != 100 {
		t.Errorf("missing = %d", got)
	}
	if got := a.Missing(5, 50); got != 600 { // 800 sold needs 1600
		t.Errorf("missing with a reserve = %d", got)
	}
	// Two weeks tell nothing.
	if _, nodes = Plan(marks[len(marks)-2:], cur, nil, 0, now); nodes["c"].Memory.Known || !nodes["c"].FullAt().IsZero() || nodes["c"].Memory.Missing(10, 0) != 0 {
		t.Error("a pace out of nothing")
	}
}

type past []*core.Inventory

func (p past) InventoryAt(_ context.Context, t time.Time) (*core.Inventory, error) {
	if len(p) == 0 {
		return nil, store.ErrNotFound
	}
	best := p[0]
	for _, inv := range p {
		if !inv.CollectedAt.After(t) {
			best = inv
		}
	}
	return best, nil
}

func TestCatchUp(t *testing.T) {
	var p past
	for _, ago := range []int{5, 3, 2, 0} {
		p = append(p, &core.Inventory{CollectedAt: now.AddDate(0, 0, -7*ago), Nodes: []core.Node{
			{Ref: core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "1"}, Resources: &core.Resources{MemorySold: int64(100 - ago), MemoryLimit: 200}},
			{Ref: core.SourceRef{System: "proxmox", Instance: "eu", ID: "1"}},
		}})
	}
	st := &MemoryMarks{}
	if err := CatchUp(t.Context(), st, p, now, time.UTC); err != nil {
		t.Fatal(err)
	}
	got, _ := st.RoomMarks(t.Context(), "")
	if s := fmt.Sprintf("%d %s %d %s", len(got), got[0].Week, got[0].Memory, got[len(got)-1].Week); s != "3 2026-11-16 95 2026-12-07" {
		t.Errorf("marks: %s", s)
	}
}
