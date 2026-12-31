package capacity

import (
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

func panelRef(id string) core.SourceRef {
	return core.SourceRef{System: "pterodactyl", Instance: "eu", ID: id}
}

func panelNode(id string, memSold, memLimit, disk, diskLimit int64, free int) core.Node {
	return core.Node{Ref: panelRef(id), Name: "n" + id, AllocationsTotal: free, Resources: &core.Resources{MemorySold: memSold, MemoryLimit: memLimit, DiskSold: disk, DiskLimit: diskLimit}}
}

func sized(id, node string, mem, disk int64, ports int) core.Server {
	return core.Server{Ref: panelRef(id), Name: "s" + id, NodeID: node, Size: &core.Size{Memory: mem, Disk: disk, Ports: ports}}
}

func TestEmpty(t *testing.T) {
	from := panelNode("1", 14, 100, 14, 100, 0)
	closed := panelNode("4", 0, 1000, 0, 1000, 50)
	closed.Maintenance = true
	other := panelNode("5", 0, 1000, 0, 1000, 50)
	other.Ref.Instance = "us"
	plan := func(reserve float64, targets []core.Node, servers ...core.Server) EmptyPlan {
		return Empty(&core.Inventory{Nodes: append([]core.Node{from, closed, other}, targets...), Servers: servers}, from, reserve)
	}

	// The one with the most room left takes it, never a closed node nor
	// another panel.
	p := plan(0, []core.Node{panelNode("2", 50, 100, 0, 100, 9), panelNode("3", 10, 100, 0, 100, 9)}, sized("a", "1", 10, 10, 1), sized("z", "2", 1, 1, 1))
	if !p.All() || len(p.Moves) != 1 || p.Moves[0].To.Name != "n3" || len(p.Targets) != 1 || p.Targets[0].After.Memory != 20 || p.Targets[0].Before.Memory != 10 {
		t.Fatalf("most room: %+v", p)
	}
	// 6 then 5 then 5: by most room, 5 and 5 share the holes of 8 and 11 and
	// all fit.
	two := []core.Node{panelNode("2", 0, 11, 0, 100, 9), panelNode("3", 0, 6, 0, 100, 9)}
	if p = plan(0, two, sized("a", "1", 6, 1, 1), sized("b", "1", 5, 1, 1), sized("c", "1", 6, 1, 1)); !p.All() {
		t.Errorf("room for all: %+v", p.Left)
	}
	// The reserve is kept free: 90 of 100, 85 sold.
	if p = plan(10, []core.Node{panelNode("2", 85, 100, 0, 100, 9)}, sized("a", "1", 5, 1, 1), sized("b", "1", 1, 1, 1)); len(p.Moves) != 1 || len(p.Left) != 1 || p.Left[0].Why != LeftNoRoom {
		t.Errorf("reserve: %+v", p)
	}
	// Ports count too.
	if p = plan(0, []core.Node{panelNode("2", 0, 100, 0, 100, 2)}, sized("a", "1", 5, 1, 3)); p.All() {
		t.Error("placed without enough ports")
	}
	// What has no known size or no limit is never placed.
	unknown := sized("a", "1", 0, 0, 1)
	unknown.Size = nil
	p = plan(0, []core.Node{panelNode("2", 0, 100, 0, 100, 9)}, unknown, sized("b", "1", 5, 0, 1))
	if len(p.Moves) != 0 || len(p.Left) != 2 || p.Left[0].Why != LeftUnknown || p.Left[1].Why != LeftUnlimited {
		t.Errorf("unknown and unlimited: %+v", p)
	}
}

// When the widest choice leaves one out, the tightest is tried.
func TestEmptyTight(t *testing.T) {
	from := panelNode("1", 0, 100, 0, 100, 0)
	inv := &core.Inventory{Nodes: []core.Node{from, panelNode("2", 0, 10, 0, 100, 9), panelNode("3", 0, 7, 0, 100, 9)},
		Servers: []core.Server{sized("a", "1", 6, 1, 1), sized("b", "1", 5, 1, 1), sized("c", "1", 5, 1, 1)}}
	if p := Empty(inv, from, 0); !p.All() {
		t.Errorf("left: %+v", p.Left)
	}
}
