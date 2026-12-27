package status

import (
	"cmp"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kenyrb974/cairn/internal/core"
)

// Targets: what the state of a component is read from.
//
//	manual                      only what operators declare
//	source:NAME                 does the API of a source of cairn.json answer
//	node:SYSTEM:INSTANCE:ID     hypervisor host, or panel node through its VM
//	vm:SYSTEM:INSTANCE:ID       a Proxmox VM or container
//	tunnel:SYSTEM:INSTANCE:ID   a Cloudflare tunnel
//	check:ID                    an address looked at every minute (package probe)
const TargetManual = "manual"

func validTarget(t string) bool {
	if t == TargetManual {
		return true
	}
	kind, rest, ok := strings.Cut(t, ":")
	if !ok || rest == "" || len(t) > 300 {
		return false
	}
	switch kind {
	case "source", "check":
		return true
	case "node", "vm", "tunnel":
		return strings.Count(rest, ":") >= 2
	}
	return false
}

// Measure reads the state of a target from an inventory. When in doubt it
// answers Unknown: a visitor must not read "down" because Cairn could not
// look, nor "operational" from old data.
func Measure(target string, inv *core.Inventory, now time.Time, maxAge time.Duration) State {
	if target == TargetManual {
		return Operational
	}
	if inv == nil || inv.CollectedAt.IsZero() || now.Sub(inv.CollectedAt) > maxAge {
		return Unknown
	}
	kind, ref, _ := strings.Cut(target, ":")
	switch kind {
	case "source":
		for _, s := range inv.Sources {
			if s.Name == ref {
				switch {
				case s.OK:
					return Operational
				case s.Unreachable:
					return Down
				}
				return Unknown // it answered: a refused token is Cairn's problem, not an outage
			}
		}
	case "node":
		for _, n := range inv.Nodes {
			if n.Ref.String() != ref {
				continue
			}
			switch n.Status {
			case "online":
				return Operational
			case "offline":
				return Down
			}
			if vm, ok := core.NodeVM(n, inv.VMs); ok {
				return vmState(vm)
			}
		}
	case "vm":
		for _, v := range inv.VMs {
			if v.Ref.String() == ref {
				return vmState(v)
			}
		}
	case "tunnel":
		for _, t := range inv.Tunnels {
			if t.Ref.String() == ref {
				switch t.Status {
				case "healthy":
					return Operational
				case "degraded":
					return Degraded
				case "down":
					return Down
				}
			}
		}
	}
	return Unknown
}

func vmState(v core.VM) State {
	switch v.Status {
	case "running":
		return Operational
	case "stopped", "paused", "suspended":
		return Down
	}
	return Unknown
}

// Evaluate gives the state of each component: what is measured, made worse
// by the incidents declared on it. A maintenance in progress wins, so that
// planned work does not count as downtime. checks are the states of the
// addresses, by target.
func Evaluate(components []Component, notices []Notice, inv *core.Inventory, checks map[string]State, now time.Time, maxAge time.Duration) map[string]State {
	out := make(map[string]State, len(components))
	for _, c := range components {
		st := Measure(c.Target, inv, now, maxAge)
		if strings.HasPrefix(c.Target, "check:") {
			st = cmp.Or(checks[c.Target], Unknown)
		}
		maintenance := false
		for _, n := range notices {
			if n.Phase(now) != Active || !slices.Contains(n.Components, c.ID) {
				continue
			}
			switch n.Kind {
			case KindMaintenance:
				maintenance = true
			case KindIncident:
				if rank(n.Impact) > rank(st) {
					st = n.Impact
				}
			}
		}
		if maintenance {
			st = Maintenance
		}
		out[c.ID] = st
	}
	return out
}

func rank(s State) int {
	return slices.Index([]State{Operational, Unknown, Maintenance, Degraded, Down}, s)
}

// Overall sums up a page. No component at all is Unknown.
func Overall(states []State) State {
	if len(states) == 0 {
		return Unknown
	}
	return slices.MaxFunc(states, func(a, b State) int { return rank(a) - rank(b) })
}

// Leak looks for data that has no place on a public page: an IP address, a
// customer's e-mail or the host name of a node. It returns what it found.
func Leak(s string, inv *core.Inventory) string {
	private := map[string]bool{}
	if inv != nil {
		for _, c := range inv.Customers {
			private[strings.ToLower(c.Email)] = true
		}
		for _, n := range inv.Nodes {
			if strings.Contains(n.FQDN, ".") {
				private[strings.ToLower(n.FQDN)] = true
			}
		}
	}
	for _, w := range strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(".:@-_+%", r)
	}) {
		w = strings.TrimRight(w, ".")
		if strings.Count(w, ":") == 1 { // host:port, or a word followed by a colon
			w, _, _ = strings.Cut(w, ":")
			w = strings.TrimRight(w, ".")
		}
		if _, err := netip.ParseAddr(w); err == nil && w != "::" {
			return w
		}
		if w != "" && private[strings.ToLower(w)] {
			return w
		}
	}
	return ""
}
