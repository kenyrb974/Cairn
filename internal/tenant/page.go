package tenant

import (
	"cmp"
	"time"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Page is what an extension shows to one customer. The console has it
// drawn, by a process that knows this customer only, and saves it: the
// portal never talks to an extension. Only owners read it, because a
// collaborator may be limited to some services and the page is not.
type Page struct {
	Extension string                   `bson:"extension"`
	Customer  string                   `bson:"customer"`         // SourceRef string
	Label     string                   `bson:"label"`            // in the menu
	Labels    map[string]string        `bson:"labels,omitempty"` // by language
	Views     map[string]protocol.View `bson:"views"`            // by language
	At        time.Time                `bson:"at"`
}

// LabelIn is the label in a language. Pages kept from before have only one.
func (p Page) LabelIn(lang string) string { return cmp.Or(p.Labels[lang], p.Label) }

// Protocol is what an extension receives of the customer of a view.
func (v *View) Protocol(ref string) protocol.PortalCustomer {
	out := protocol.PortalCustomer{Ref: ref, Name: v.Name, Services: []protocol.PortalService{}}
	for _, s := range v.Services {
		p := protocol.PortalService{ID: s.ID, Name: s.Name, Product: s.Product, Status: string(s.Status), DueDate: s.Due}
		if s.Server != nil {
			p.Server, p.Addresses = s.Server.Name, s.Server.Addresses
		}
		for _, h := range s.Hosts {
			p.Hosts = append(p.Hosts, h.Name)
			n := protocol.PortalName{Name: h.Name, Web: h.Hidden, Direct: h.Direct}
			for _, x := range h.Ports {
				n.Ports = append(n.Ports, protocol.PortalPort{Service: x.Service, Port: x.Port})
			}
			p.Names = append(p.Names, n)
		}
		if s.Backups.LastOK != nil {
			p.LastBackup = *s.Backups.LastOK
		}
		out.Services = append(out.Services, p)
	}
	return out
}
