package capacity

import (
	"cmp"
	"math"
	"slices"

	"github.com/kenyrb974/cairn/internal/core"
)

// Why a server has no place in a plan.
const (
	LeftUnknown   = "unknown"   // its panel did not say its size
	LeftUnlimited = "unlimited" // it could fill any machine
	LeftNoRoom    = "no_room"
)

// Move is a server that would go to another node, Left one that would not.
type Move struct {
	Server core.Server
	To     core.Node
}

type Left struct {
	Server core.Server
	Why    string
}

// Target is a node before and after the plan.
type Target struct {
	Node          core.Node
	Before, After Room
	Servers       int // it would receive
}

// EmptyPlan says where the servers of a node would go.
type EmptyPlan struct {
	Moves   []Move
	Left    []Left
	Targets []Target // those that receive something
}

// All is true when nothing stays.
func (p EmptyPlan) All() bool { return len(p.Left) == 0 }

type hole struct {
	node         core.Node
	memory, disk int64 // still free, the reserve kept
	ports, taken int
	addM, addD   int64
}

// Empty looks for a place for each server of a node on the other nodes of
// the same panel, keeping a share of each free. The largest go first, each
// where the most room stays; when some do not fit that way, each goes where
// the least room stays. It is a plan, not the best one there could be.
func Empty(inv *core.Inventory, from core.Node, reserve float64) EmptyPlan {
	var p EmptyPlan
	var list []core.Server
	for _, s := range inv.Servers {
		if s.Ref.System != from.Ref.System || s.Ref.Instance != from.Ref.Instance || s.NodeID != from.Ref.ID {
			continue
		}
		switch {
		case s.Size == nil:
			p.Left = append(p.Left, Left{s, LeftUnknown})
		case s.Size.Memory == 0 || s.Size.Disk == 0:
			p.Left = append(p.Left, Left{s, LeftUnlimited})
		default:
			list = append(list, s)
		}
	}
	var holes []hole
	var memory, disk int64
	for _, n := range inv.Nodes {
		if n.Ref == from.Ref || n.Ref.System != from.Ref.System || n.Ref.Instance != from.Ref.Instance || n.Maintenance || n.Resources == nil {
			continue
		}
		r, keep := n.Resources, 1-reserve/100
		h := hole{node: n, ports: max(0, n.AllocationsTotal-n.AllocationsUsed),
			memory: int64(math.Floor(float64(r.MemoryLimit)*keep)) - r.MemorySold, disk: int64(math.Floor(float64(r.DiskLimit)*keep)) - r.DiskSold}
		holes, memory, disk = append(holes, h), max(memory, h.memory), max(disk, h.disk)
	}
	// The size that counts is that of the resource it asks the most of.
	weight := func(s core.Server) float64 {
		return max(float64(s.Size.Memory)/float64(max(memory, 1)), float64(s.Size.Disk)/float64(max(disk, 1)))
	}
	slices.SortStableFunc(list, func(a, b core.Server) int {
		return cmp.Or(cmp.Compare(weight(b), weight(a)), cmp.Compare(a.Name, b.Name))
	})
	moves, left, used := place(list, holes, false)
	if len(left) > 0 {
		if m, l, u := place(list, holes, true); len(l) < len(left) {
			moves, left, used = m, l, u
		}
	}
	p.Moves = moves
	for _, s := range left {
		p.Left = append(p.Left, Left{s, LeftNoRoom})
	}
	for _, h := range used {
		if h.taken == 0 {
			continue
		}
		r := h.node.Resources
		before := Room{r.MemorySold, r.MemoryLimit, r.DiskSold, r.DiskLimit}
		after := before
		after.Memory, after.Disk = after.Memory+h.addM, after.Disk+h.addD
		p.Targets = append(p.Targets, Target{h.node, before, after, h.taken})
	}
	return p
}

func place(list []core.Server, holes []hole, tight bool) (moves []Move, left []core.Server, used []hole) {
	used = slices.Clone(holes)
	for _, s := range list {
		best, score, ports := -1, 0.0, max(s.Size.Ports, 1)
		for i, h := range used {
			if s.Size.Memory > h.memory || s.Size.Disk > h.disk || ports > h.ports {
				continue
			}
			r := h.node.Resources
			free := min(float64(h.memory-s.Size.Memory)/float64(max(r.MemoryLimit, 1)), float64(h.disk-s.Size.Disk)/float64(max(r.DiskLimit, 1)))
			if tight {
				free = -free
			}
			if best < 0 || free > score {
				best, score = i, free
			}
		}
		if best < 0 {
			left = append(left, s)
			continue
		}
		h := &used[best]
		h.memory, h.disk, h.ports, h.taken = h.memory-s.Size.Memory, h.disk-s.Size.Disk, h.ports-ports, h.taken+1
		h.addM, h.addD = h.addM+s.Size.Memory, h.addD+s.Size.Disk
		moves = append(moves, Move{s, h.node})
	}
	return moves, left, used
}
