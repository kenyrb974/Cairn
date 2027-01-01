package web

import (
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
)

// FindingLine says an anomaly in an alert, as the console does: what is
// wrong, then the names of what it is about. Whoever reads it at night needs
// neither a code nor a reference to know where to look.
func FindingLine(inv *core.Inventory, f drift.Finding) string {
	line := RuleText(f.Code)
	if line == "" {
		return f.Code + " " + f.Message
	}
	sep := " : "
	say := func(what, name string) {
		if name != "" {
			line += sep + what + name
			sep = ", "
		}
	}
	quoted := func(name string) string {
		if name == "" {
			return ""
		}
		return "« " + name + " »"
	}
	if f.Service != nil {
		name := f.Service.ID
		for _, s := range inv.Services {
			if s.Ref == *f.Service { // many services have the same name
				name = quoted(firstNonEmpty(s.Name, s.Product)) + " n° " + s.Ref.ID
			}
		}
		say("service ", name)
	}
	if f.Server != nil {
		what, name := "serveur ", f.Server.ID
		for _, s := range inv.Servers {
			if s.Ref == *f.Server {
				name = quoted(firstNonEmpty(s.Name, s.Ref.ID))
			}
		}
		for _, v := range inv.VMs {
			if v.Ref == *f.Server {
				what, name = "VM ", quoted(firstNonEmpty(v.Name, v.Ref.ID))
				if v.Kind == "lxc" {
					what = "conteneur "
				}
			}
		}
		say(what, name)
	}
	if f.Node != nil {
		name := f.Node.ID
		for _, n := range inv.Nodes {
			if n.Ref == *f.Node {
				name = firstNonEmpty(n.Name, n.FQDN, n.Ref.ID)
			}
		}
		say("machine ", quoted(name))
	}
	say("disque ", f.Disk)
	say("adresse ", f.Address)
	return line + " (" + f.Code + ")"
}
