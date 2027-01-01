package automate

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
)

// Sample is the last reading of one value of a machine.
type Sample struct {
	Ref    string // stable
	Name   string
	Metric string // memory_percent, cpu_percent, disk_percent, temperature_c, disk_temperature_c, power_w
	Value  float64
	At     time.Time
	// Storage: a place to keep files, which never goes silent like a machine.
	Storage bool
	Server  bool // of a customer: idle or stopped, it is not a silent machine
}

const (
	// maxAge: an older reading of a machine says nothing of now.
	// One missed measure changes nothing.
	maxAge = 3 * metrics.Every
	// silentAfter: a machine that missed several measures.
	silentAfter = 3 * metrics.Every
)

// fact is what a state trigger sees of one object, at one time.
type fact struct {
	ref, name string
	on        bool
	value     string // "mémoire 93 % (seuil 90 %)", or "arrêtée"
	at        time.Time
	old       bool // too old: changes nothing
	measured  bool // read regularly: a long gap breaks the duration
}

// facts reads the objects a rule watches. lost tells that a source did not
// answer: its objects are absent, not gone.
func facts(r *Rule, t Trigger, inv *core.Inventory, samples []Sample, now time.Time) (list []fact, lost func(ref string) bool) {
	lost = func(string) bool { return false }
	add := func(f fact) {
		if r.Target == "" || r.Target == f.ref {
			list = append(list, f)
		}
	}
	compare := func(f fact, v float64) {
		f.on = v >= r.Threshold
		f.value = fmt.Sprintf("%s %s %s (seuil %s %s)", t.What, number(v), t.Unit, number(r.Threshold), t.Unit)
		if t.Counts() {
			f.value = fmt.Sprintf("%s %s %s (seuil %s)", t.What, number(v), t.Unit, number(r.Threshold))
		}
		add(f)
	}
	if t.Metric == anyMetric {
		last := map[string]Sample{}
		for _, s := range samples {
			if s.Storage || s.Server || stopped(s.Metric) || removed(inv, s) {
				continue
			}
			if was, ok := last[s.Ref]; !ok || s.At.After(was.At) {
				last[s.Ref] = s
			}
		}
		for _, s := range last {
			silent := now.Sub(s.At) >= silentAfter
			f := fact{ref: s.Ref, name: s.Name, on: silent, value: "mesures reçues", at: now}
			if silent {
				f.value = "aucune mesure depuis " + since(now.Sub(s.At))
			}
			add(f)
		}
		sortFacts(list)
		return list, lost
	}
	if t.Metric != "" {
		for _, s := range samples {
			if s.Metric == t.Metric {
				compare(fact{ref: s.Ref, name: s.Name, at: s.At, old: now.Sub(s.At) > maxAge, measured: true}, s.Value)
			}
		}
		sortFacts(list)
		return list, lost
	}
	if inv == nil {
		return nil, lost
	}
	down := map[string]bool{}
	for _, s := range inv.Sources {
		down[s.Name] = !s.OK
	}
	lost = func(ref string) bool {
		p := strings.SplitN(ref, ":", 3)
		return len(p) == 3 && down[p[1]]
	}
	at := inv.CollectedAt
	share := func(n core.Node, sold, limit int64) {
		if limit > 0 {
			compare(fact{ref: n.Ref.String(), name: n.Name, at: at}, float64(sold)*100/float64(limit))
		}
	}
	state := func(ref, name string, bad bool, no, yes string) {
		f := fact{ref: ref, name: name, on: bad, value: yes, at: at}
		if bad {
			f.value = no
		}
		add(f)
	}
	switch t.ID {
	case "source_down":
		for _, s := range inv.Sources {
			state(s.Name, s.Name, !s.OK, "ne répond plus", "répond")
		}
	case "node_down":
		for _, n := range inv.Nodes {
			if n.Status != "" {
				state(n.Ref.String(), n.Name, n.Status == "offline", "arrêtée", "en marche")
			}
		}
	case "vm_stopped":
		for _, v := range inv.VMs {
			if !v.Template && v.Status != "" {
				state(v.Ref.String(), v.Name, v.Status == "stopped", "arrêtée", "en marche")
			}
		}
	case "tunnel_down":
		for _, x := range inv.Tunnels {
			state(x.Ref.String(), x.Name, x.Status == "down", "coupé", "ouvert")
		}
	case "sold_memory", "sold_disk", "ports_used":
		for _, n := range inv.Nodes {
			switch {
			case t.ID == "ports_used":
				share(n, int64(n.AllocationsUsed), int64(n.AllocationsTotal))
			case n.Resources == nil:
			case t.ID == "sold_memory":
				share(n, n.Resources.MemorySold, n.Resources.MemoryLimit)
			default:
				share(n, n.Resources.DiskSold, n.Resources.DiskLimit)
			}
		}
	}
	sortFacts(list)
	return list, lost
}

// removed tells that a machine is gone: its source answered since the
// reading, without it.
func removed(inv *core.Inventory, s Sample) bool {
	p := strings.SplitN(s.Ref, ":", 3)
	if inv == nil || len(p) != 3 || !inv.CollectedAt.After(s.At) {
		return false
	}
	if !slices.ContainsFunc(inv.Sources, func(x core.SourceInfo) bool { return x.Name == p[1] && x.OK }) {
		return false
	}
	return !slices.ContainsFunc(inv.Nodes, func(x core.Node) bool { return x.Ref.String() == s.Ref }) &&
		!slices.ContainsFunc(inv.VMs, func(x core.VM) bool { return x.Ref.String() == s.Ref })
}

func sortFacts(list []fact) {
	slices.SortFunc(list, func(a, b fact) int { return strings.Compare(a.name+"\x00"+a.ref, b.name+"\x00"+b.ref) })
}

// Names maps the references of an inventory to their names.
func Names(inv *core.Inventory) func(string) string {
	m := map[string]string{}
	if inv != nil {
		for _, x := range inv.Servers {
			m[x.Ref.String()] = x.Name
		}
		for _, x := range inv.Services {
			m[x.Ref.String()] = x.Name
		}
		for _, x := range inv.Nodes {
			m[x.Ref.String()] = x.Name
		}
		for _, x := range inv.VMs {
			m[x.Ref.String()] = x.Name
		}
		for _, x := range inv.Backups {
			m[x.Ref.String()] = x.Name
		}
	}
	return func(ref string) string {
		if n := m[ref]; n != "" {
			return n
		}
		return ref
	}
}

func since(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "moins d'une minute"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d jours", int(d.Hours()/24))
}
