// Package capacity follows what is sold on each panel node week after week,
// and says when there will be no room left. It counts the limits given to
// the servers; what they really use is in internal/metrics.
package capacity

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// Room is what a node can sell and what is sold, in MiB.
type Room struct {
	Memory      int64 `json:"memory_mib" bson:"memory"`
	MemoryLimit int64 `json:"memory_limit_mib" bson:"memory_limit"`
	Disk        int64 `json:"disk_mib" bson:"disk"`
	DiskLimit   int64 `json:"disk_limit_mib" bson:"disk_limit"`
}

// Mark is the last state of a node during a week.
type Mark struct {
	Week    string    `json:"week" bson:"week"` // its Monday, "2026-12-21"
	Node    string    `json:"node" bson:"node"` // core.SourceRef
	TakenAt time.Time `json:"taken_at" bson:"taken_at"`
	Room    `bson:",inline"`
}

// Store keeps the marks.
type Store interface {
	RoomMarks(ctx context.Context, since string) ([]Mark, error) // oldest week first
	// SaveRoomMark replaces the mark of the same week and node.
	SaveRoomMark(ctx context.Context, m Mark) error
}

const (
	weekLayout = "2006-01-02"
	// Weeks is how far the pace looks back, and MinWeeks the least it needs.
	Weeks, MinWeeks = 26, 4
	// Far is the longest forecast, in weeks.
	Far = 104
)

// WeekOf gives the Monday of t in the business time zone.
func WeekOf(t time.Time, loc *time.Location) string {
	y, m, d := t.In(loc).Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return day.AddDate(0, 0, -(int(day.Weekday())+6)%7).Format(weekLayout)
}

// Marks reads an inventory. A node whose panel tells nothing has no mark.
func Marks(inv *core.Inventory, loc *time.Location) []Mark {
	if inv == nil || inv.CollectedAt.IsZero() {
		return nil
	}
	var out []Mark
	for _, n := range inv.Nodes {
		if r := n.Resources; r != nil {
			out = append(out, Mark{Week: WeekOf(inv.CollectedAt, loc), Node: n.Ref.String(), TakenAt: inv.CollectedAt,
				Room: Room{r.MemorySold, r.MemoryLimit, r.DiskSold, r.DiskLimit}})
		}
	}
	return out
}

// Record saves the marks of an inventory.
func Record(ctx context.Context, st Store, inv *core.Inventory, loc *time.Location) error {
	for _, m := range Marks(inv, loc) {
		if err := st.SaveRoomMark(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// CatchUp fills the past weeks that have no mark from the inventories still
// kept. A week without an inventory stays empty.
func CatchUp(ctx context.Context, st Store, h store.InventoryHistory, now time.Time, loc *time.Location) error {
	monday, _ := time.Parse(weekLayout, WeekOf(now, loc))
	marks, err := st.RoomMarks(ctx, monday.AddDate(0, 0, -7*Weeks).Format(weekLayout))
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, m := range marks {
		have[m.Week] = true
	}
	for i := range Weeks {
		start := monday.AddDate(0, 0, -7*(i+1))
		key := start.Format(weekLayout)
		if have[key] {
			continue
		}
		next := start.AddDate(0, 0, 7)
		end := time.Date(next.Year(), next.Month(), next.Day(), 0, 0, 0, 0, loc).Add(-time.Millisecond)
		inv, err := h.InventoryAt(ctx, end)
		if errors.Is(err, store.ErrNotFound) || err == nil && inv.CollectedAt.After(end) {
			return nil // nothing older
		}
		if err != nil {
			return err
		}
		if WeekOf(inv.CollectedAt, loc) != key {
			continue
		}
		if err := Record(ctx, st, inv, loc); err != nil {
			return err
		}
	}
	return nil
}

// Need is how fast one resource is sold and when none is left.
type Need struct {
	Sold, Limit int64   // MiB, now
	Pace        float64 // MiB per week; may be negative
	Known       bool    // enough weeks to tell a pace
	FullAt      time.Time
}

func (n Need) Free() int64 { return max(0, n.Limit-n.Sold) }

// Missing is what must be added to sell at this pace until the end of the
// given number of weeks, with a share of the total kept free.
func (n Need) Missing(weeks float64, reserve float64) int64 {
	if !n.Known {
		return 0
	}
	sold := float64(n.Sold) + max(0, n.Pace)*weeks
	return max(0, int64(math.Ceil(sold/(1-reserve/100)))-n.Limit)
}

// point is what was sold at the start of a week.
type point struct{ week, sold float64 }

// need compares the weeks with the state of today.
func need(points []point, sold, limit int64, reserve float64, now time.Time) Need {
	n := Need{Sold: sold, Limit: limit}
	if len(points) < MinWeeks {
		return n
	}
	// The median of the slopes between every two weeks: one large customer
	// or one clean-up does not make a trend.
	var slopes []float64
	for i, a := range points {
		for _, b := range points[i+1:] {
			slopes = append(slopes, (b.sold-a.sold)/(b.week-a.week))
		}
	}
	slices.Sort(slopes)
	k := len(slopes)
	n.Pace, n.Known = (slopes[(k-1)/2]+slopes[k/2])/2, true
	left := float64(limit)*(1-reserve/100) - float64(sold)
	switch {
	case left <= 0:
		n.FullAt = now
	case n.Pace > 0 && left/n.Pace <= Far:
		n.FullAt = now.Add(time.Duration(left / n.Pace * 7 * 24 * float64(time.Hour)))
	}
	return n
}

// Forecast is the needs of a node, or of all of them together.
type Forecast struct {
	Memory, Disk Need
	Weeks        int // marks behind the pace
	History      []Week
}

// Week is what was sold on all the nodes together.
type Week struct {
	Monday time.Time
	Room
}

// FullAt is the first of the two limits reached; zero when neither is.
func (f Forecast) FullAt() time.Time {
	a, b := f.Memory.FullAt, f.Disk.FullAt
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// Plan reads the marks. now holds the nodes as they are; a node that takes no
// new server (closed) counts in what is sold, not in what is left.
func Plan(marks []Mark, now []Mark, closed map[string]bool, reserve float64, at time.Time) (all Forecast, nodes map[string]Forecast) {
	weeks := map[string]map[string]Room{} // week, node
	first, last := map[string]string{}, map[string]string{}
	add := func(m Mark) {
		if weeks[m.Week] == nil {
			weeks[m.Week] = map[string]Room{}
		}
		weeks[m.Week][m.Node] = m.Room
		if first[m.Node] == "" || m.Week < first[m.Node] {
			first[m.Node] = m.Week
		}
		last[m.Node] = max(last[m.Node], m.Week)
	}
	for _, m := range marks {
		add(m)
	}
	for _, m := range now {
		add(m)
	}
	keys := make([]string, 0, len(weeks))
	for w := range weeks {
		keys = append(keys, w)
	}
	slices.Sort(keys)
	if len(keys) > Weeks+1 {
		keys = keys[len(keys)-Weeks-1:]
	}
	index := func(week string) float64 {
		t, _ := time.Parse(weekLayout, week)
		return float64(t.Unix()) / (7 * 86400)
	}

	nodes = map[string]Forecast{}
	var sum Room
	for _, m := range now {
		var mem, disk []point
		for _, w := range keys {
			if r, ok := weeks[w][m.Node]; ok {
				mem, disk = append(mem, point{index(w), float64(r.Memory)}), append(disk, point{index(w), float64(r.Disk)})
			}
		}
		nodes[m.Node] = Forecast{need(mem, m.Memory, m.MemoryLimit, reserve, at), need(disk, m.Disk, m.DiskLimit, reserve, at), len(mem), nil}
		sum.Memory, sum.Disk = sum.Memory+m.Memory, sum.Disk+m.Disk
		if closed[m.Node] {
			// Full as it is.
			sum.MemoryLimit, sum.DiskLimit = sum.MemoryLimit+m.Memory, sum.DiskLimit+m.Disk
		} else {
			sum.MemoryLimit, sum.DiskLimit = sum.MemoryLimit+max(m.MemoryLimit, m.Memory), sum.DiskLimit+max(m.DiskLimit, m.Disk)
		}
	}
	var history []Week
	var mem, disk []point
	for _, w := range keys {
		var r Room
		whole := true
		for n := range first {
			x, ok := weeks[w][n]
			// A panel that did not answer that week is a hole, not a loss.
			whole = whole && (ok || w < first[n] || w > last[n])
			r = Room{r.Memory + x.Memory, r.MemoryLimit + x.MemoryLimit, r.Disk + x.Disk, r.DiskLimit + x.DiskLimit}
		}
		if whole {
			monday, _ := time.Parse(weekLayout, w)
			history = append(history, Week{monday, r})
			mem, disk = append(mem, point{index(w), float64(r.Memory)}), append(disk, point{index(w), float64(r.Disk)})
		}
	}
	return Forecast{need(mem, sum.Memory, sum.MemoryLimit, reserve, at), need(disk, sum.Disk, sum.DiskLimit, reserve, at), len(mem), history}, nodes
}
