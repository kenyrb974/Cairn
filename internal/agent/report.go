// Package agent measures the machine it runs on and sends the figures to
// the console: temperatures, memory, disks and network of a machine that no
// connected system measures. It only reads, listens on no port and takes no
// order: the console answers nothing.
package agent

import (
	"math"
	"strings"
	"time"
	"unicode"
)

const (
	// Path is where the console takes the reports.
	Path = "/api/v1/agent/report"
	// Every is the time between two reports.
	Every = time.Minute
	// Fresh is how long a report speaks of the present.
	Fresh = 3 * Every
	// Silent is when an agent that sent nothing is said not to answer.
	Silent = 10 * Every
	// MaxBytes bounds a report on the wire.
	MaxBytes = 64 << 10

	maxDisks, maxSensors, maxText = 32, 64, 120
)

// Kinds of Sensor.
const (
	SensorCPU   = "cpu"
	SensorDisk  = "disk"
	SensorOther = "other"
)

// Report is what an agent says of its machine. What it cannot read stays
// nil, zero or empty.
type Report struct {
	Version string `json:"version" bson:"version"` // of the agent
	Host    string `json:"host" bson:"host"`       // name the machine gives itself
	OS      string `json:"os,omitempty" bson:"os,omitempty"`
	Uptime  int64  `json:"uptime_seconds,omitempty" bson:"uptime,omitempty"`

	CPU      *float64 `json:"cpu,omitempty" bson:"cpu,omitempty"` // share, 0 to 1, over the last minutes
	MemUsed  int64    `json:"mem_used,omitempty" bson:"mem_used,omitempty"`
	MemTotal int64    `json:"mem_total,omitempty" bson:"mem_total,omitempty"`
	// Bytes per second, over the last minutes.
	NetIn  *float64 `json:"net_in,omitempty" bson:"net_in,omitempty"`
	NetOut *float64 `json:"net_out,omitempty" bson:"net_out,omitempty"`

	Disks   []Disk   `json:"disks,omitempty" bson:"disks,omitempty"`
	Sensors []Sensor `json:"sensors,omitempty" bson:"sensors,omitempty"`
}

// Disk is a file system, "/" for the one of the system.
type Disk struct {
	Mount string `json:"mount" bson:"mount"`
	Used  int64  `json:"used" bson:"used"`
	Total int64  `json:"total" bson:"total"`
}

type Sensor struct {
	Kind    string  `json:"kind" bson:"kind"`
	Name    string  `json:"name" bson:"name"`
	Celsius float64 `json:"celsius" bson:"celsius"`
}

// Hottest gives the highest temperature of a kind of sensor.
func (r Report) Hottest(kind string) *float64 {
	var out *float64
	for _, s := range r.Sensors {
		if s.Kind == kind && (out == nil || s.Celsius > *out) {
			out = &s.Celsius
		}
	}
	return out
}

// Clean drops what makes no sense. The console calls it: a machine that was
// broken into can send anything.
func (r Report) Clean() Report {
	r.Version, r.Host, r.OS = text(r.Version), text(r.Host), text(r.OS)
	r.Uptime = max(r.Uptime, 0)
	if r.CPU != nil && !(*r.CPU >= 0 && *r.CPU <= 1) {
		r.CPU = nil
	}
	if !filled(r.MemUsed, r.MemTotal) {
		r.MemUsed, r.MemTotal = 0, 0
	}
	for _, v := range []**float64{&r.NetIn, &r.NetOut} {
		if *v != nil && !(**v >= 0 && **v < 1e13) {
			*v = nil
		}
	}
	var disks []Disk
	seen := map[string]bool{}
	for _, d := range r.Disks {
		d.Mount = text(d.Mount)
		if len(disks) < maxDisks && strings.HasPrefix(d.Mount, "/") && !seen[d.Mount] && filled(d.Used, d.Total) {
			seen[d.Mount] = true
			disks = append(disks, d)
		}
	}
	var sensors []Sensor
	for _, s := range r.Sensors {
		s.Name = text(s.Name)
		if s.Kind != SensorCPU && s.Kind != SensorDisk {
			s.Kind = SensorOther
		}
		if len(sensors) < maxSensors && s.Name != "" && plausible(s.Celsius) {
			sensors = append(sensors, s)
		}
	}
	r.Disks, r.Sensors = disks, sensors
	return r
}

// plausible leaves out the values of a sensor that is not wired.
func plausible(c float64) bool { return c > -50 && c < 150 && c != 0 && !math.IsNaN(c) }

func filled(used, total int64) bool { return used >= 0 && total > 0 && used <= total && total < 1<<60 }

func text(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, strings.ToValidUTF8(s, ""))
	if r := []rune(s); len(r) > maxText {
		s = string(r[:maxText])
	}
	return strings.TrimSpace(s)
}
