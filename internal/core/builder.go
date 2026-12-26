package core

import (
	"context"
	"encoding/json"
)

// Mold is what a server is made of, to make another one like it.
type Mold struct {
	Name     string
	MemoryMB int64 // 0: no limit, like the two others
	DiskMB   int64
	CPU      int64 // percent of a core
	// How many it may have.
	Snapshots int
	Databases int   // -1 without a limit
	Ports     []int // the main one first
	// Environment may hold passwords: it is never shown nor logged. Follow
	// names the ones that hold a port, which changes with the server.
	Environment map[string]string
	Follow      []string
	More        json.RawMessage // of the panel, given back as it is
}

// NodeRoom is what a node still offers, read now.
type NodeRoom struct {
	Closed   bool  // it takes no new server
	Ports    int   // free
	MemoryMB int64 // -1: unknown
	DiskMB   int64
}

// Builder is a Mover that can also make a server.
type Builder interface {
	Mover
	ServerReader
	Mold(ctx context.Context, id string) (Mold, error)
	NodeRoom(ctx context.Context, nodeID string) (NodeRoom, error)
	// Build makes one, stopped, for the same user as the server m was read
	// from. It returns before its installation ends, with the ports that
	// replace m.Ports, in the same order.
	Build(ctx context.Context, m Mold, nodeID string) (made Server, ports []int, err error)
}
