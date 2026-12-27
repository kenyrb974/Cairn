package tenant

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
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
	More      []SubPage                `bson:"more,omitempty"` // drawn with it
	Home      *SubPage                 `bson:"home,omitempty"` // block of the home page
}

// SubPage is another page of the same extension.
type SubPage struct {
	Path   string                   `bson:"path"`
	Under  string                   `bson:"under,omitempty"` // "/" or a path: a tab of that page
	Label  string                   `bson:"label"`
	Labels map[string]string        `bson:"labels,omitempty"`
	Views  map[string]protocol.View `bson:"views"`
}

// Open is the page at path, "" being the main one.
func (p Page) Open(path string) (Page, bool) {
	if path == "" {
		return p, true
	}
	i := slices.IndexFunc(p.More, func(s SubPage) bool { return s.Path == path })
	if i < 0 {
		return Page{}, false
	}
	s := p.More[i]
	p.Label, p.Labels, p.Views = s.Label, s.Labels, s.Views
	return p, true
}

// LabelIn is the label in a language.
func (s SubPage) LabelIn(lang string) string { return cmp.Or(s.Labels[lang], s.Label) }

// LabelIn is the label in a language. Pages kept from before have only one.
func (p Page) LabelIn(lang string) string { return cmp.Or(p.Labels[lang], p.Label) }

// The backups an extension receives with a page: a message holds 1 MiB.
const (
	pageBackups    = 50 // of each service
	pageBackupsAll = 1000
)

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
		for _, b := range s.Backups.List[:min(len(s.Backups.List), pageBackups, pageBackupsAll/len(v.Services))] {
			p.Backups = append(p.Backups, protocol.PortalBackup{ID: b.ID, Name: b.Name, Time: b.At, Bytes: b.Size,
				Running: b.Status == core.BackupRunning, Failed: b.Failed(), Verified: b.Verified, Protected: b.Protected})
		}
		out.Services = append(out.Services, p)
	}
	return out
}

// Tabs are the pages shown with the one at path, the entry of the menu
// first. None without two.
func (p Page) Tabs(path string) (entry string, tabs []SubPage) {
	entry = path
	tabs = []SubPage{{Label: p.Label, Labels: p.Labels}}
	for _, m := range p.More {
		if m.Path == path && m.Under != "" {
			entry = strings.TrimPrefix(m.Under, "/")
		}
	}
	for _, m := range p.More {
		switch {
		case m.Path == entry:
			tabs[0] = m
		case m.Under != "" && strings.TrimPrefix(m.Under, "/") == entry:
			tabs = append(tabs, m)
		}
	}
	if len(tabs) < 2 {
		tabs = nil
	}
	return entry, tabs
}
