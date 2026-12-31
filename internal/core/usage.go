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
	UsageDevice    = "device" // a power strip, a UPS, a switch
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

	// Power is what it draws, in watts. For a power strip or a UPS, what it
	// feeds: the same watts are also those of the machines behind it.
	Power *float64

	// Faults are what its hardware says is wrong. Checked tells that it was
	// asked: without it, no fault means nothing.
	Faults  []Fault
	Checked bool

	// Players connected to a game server, and its places (0: not said).
	Players    *float64
	PlayersMax int

	// Uptime is how long ago it started; 0: off, or not said. Down tells that
	// its system says it is off. A machine that is off may come with nothing
	// else: it is not a measure then.
	Uptime time.Duration
	Down   bool

	// Aliases are the names and addresses the machine goes by, when its
	// system does not know the inventory: Cairn finds the machine with them.
	Aliases []string

	// Extra completes what another source says of the same machine: only
	// what that one lacks is taken.
	Extra bool
}

// Fault is one thing wrong with the hardware of a machine.
type Fault struct {
	Kind string `json:"kind" bson:"kind"`
	Part string `json:"part,omitempty" bson:"part,omitempty"` // as the machine names it
}

// Kinds of Fault.
const (
	FaultPower       = "power" // a power supply
	FaultFan         = "fan"
	FaultTemperature = "temperature"
	FaultDisk        = "disk"
	FaultMemory      = "memory"
	FaultCPU         = "cpu"
	FaultBattery     = "battery"    // of a UPS: worn out or nearly empty
	FaultOutage      = "on_battery" // a UPS without mains
	FaultHardware    = "hardware"   // the machine does not say what
)

// Meter is implemented by the adapters that measure machines. It only
// reads, and is called every few minutes: it must stay cheap, and end within two minutes.
type Meter interface {
	Usage(ctx context.Context) ([]Usage, error)
}
