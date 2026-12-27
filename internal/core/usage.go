package core

import (
	"context"
	"time"
)

// Kinds of Usage.
const (
	UsageNode      = "node"
	UsageVM        = "vm"
	UsageContainer = "ct"
	UsageStorage   = "storage"
	UsageServer    = "server" // a server of a game panel
)

// Usage is what a machine consumes at one moment, as its system says.
// What the system does not say stays nil or zero: it is never guessed.
type Usage struct {
	Ref  SourceRef
	Kind string
	Name string
	Host string    // the node of a guest, of a storage or of a server
	At   time.Time // zero: when the answer came

	CPU       *float64 // share of its processors, 0 to 1
	MemUsed   int64    // bytes
	MemTotal  int64    // 0: memory unknown
	DiskUsed  int64
	DiskTotal int64 // 0: disk unknown

	// Network, in bytes per second, or as counters since the machine
	// started when the system only has those.
	NetIn, NetOut           *float64
	NetInTotal, NetOutTotal *int64

	// Temperature in °C: the hottest sensor of the processor, and the
	// hottest disk.
	CPUTemp, DiskTemp *float64

	// Players connected to a game server, and its places (0: not said).
	Players    *float64
	PlayersMax int

	// Aliases are the names and addresses the machine goes by, when its
	// system does not know the inventory: Cairn finds the machine with them.
	Aliases []string

	// Extra completes what another source says of the same machine: only
	// what that one lacks is taken.
	Extra bool
}

// Meter is implemented by the adapters that measure machines. It only
// reads, and is called every few minutes: it must stay cheap, and end within two minutes.
type Meter interface {
	Usage(ctx context.Context) ([]Usage, error)
}
