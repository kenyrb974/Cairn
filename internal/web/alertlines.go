package web

import (
	"context"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
)

// AlertWords says a failed action as the pages do. An alert can be read by
// people without an account: a customer stays a number.
func (s *Server) AlertWords(ctx context.Context, who, action, target string) (by, what, on string) {
	by, what, on = who, auditLabel(action), target
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second) // the alert leaves, with or without names
	defer cancel()
	if strings.HasPrefix(who, "client:") {
		by = "un client"
	} else if names, err := s.actorNames(ctx, &viewer{Anonymous: true}, []string{who}); err != nil {
		s.Logf("alertes : auteur de %s : %v", action, err)
	} else if a := names[who]; a.ByKind != "" {
		by = strings.TrimSpace(a.ByKind + " " + a.ByName)
	}
	switch target {
	case "tasks", "inventory", "cairn": // the action says it all
		return by, what, ""
	}
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return by, what, on
	}
	for _, x := range inv.Services {
		if x.Ref.String() == target {
			return by, what, "« " + firstNonEmpty(x.Name, x.Product, "service") + " » n° " + x.Ref.ID
		}
	}
	for _, x := range inv.Servers {
		if x.Ref.String() == target {
			return by, what, "« " + firstNonEmpty(x.Name, x.Ref.ID) + " »"
		}
	}
	return by, what, on
}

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
