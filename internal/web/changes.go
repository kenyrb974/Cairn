package web

import (
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// The changes page compares the latest inventory with an older one: what
// appeared, what is gone, what is different. It works on what Cairn saved
// and asks nothing to the sources.

const (
	changeAdded   = "added"
	changeRemoved = "removed"
	changeEdited  = "edited"
)

// fieldChange is one difference. Old and New are labels to translate,
// unless Raw: then they come from the sources and are printed as they are.
type fieldChange struct {
	Field, Old, New string
	Raw             bool
}

type change struct {
	What    string // added, removed, edited
	Kind    string // customer, service, server, vm, node, dns, tunnel
	Ref     core.SourceRef
	Name    string
	Sub     string // owner, product...
	URL     string // empty when the object is gone or has no page
	Details []fieldChange
}

// object is an inventory entry reduced to what is compared.
type object struct {
	ref       core.SourceRef
	name, sub string
	url       string
	fields    []fieldChange // Field and New only
}

func (o *object) label(field, value string) {
	o.fields = append(o.fields, fieldChange{Field: field, New: value})
}

func (o *object) raw(field, value string) {
	o.fields = append(o.fields, fieldChange{Field: field, New: value, Raw: true})
}

// Kinds in display order, with the permission to read them.
var changeKinds = []struct{ kind, label, perm string }{
	{"customer", "Client", store.PermCustomers},
	{"service", "Service", store.PermCustomers},
	{"server", "Serveur", store.PermInfra},
	{"vm", "VM", store.PermInfra},
	{"node", "Node", store.PermInfra},
	{"dns", "Domaine", store.PermNetwork},
	{"tunnel", "Tunnel", store.PermNetwork},
}

func (s *Server) objects(ix *index, kind string) []object {
	var out []object
	switch kind {
	case "customer":
		for _, c := range ix.inv.Customers {
			o := object{ref: c.Ref, name: firstNonEmpty(c.Name, c.Email), sub: c.Email, url: "/facturation/clients/" + refURL(c.Ref)}
			o.raw("Nom", c.Name)
			o.raw("E-mail", c.Email)
			out = append(out, o)
		}
	case "service":
		for _, sv := range ix.inv.Services {
			o := object{ref: sv.Ref, name: firstNonEmpty(sv.Name, sv.Product, sv.Ref.ID), sub: sv.CustomerEmail, url: "/facturation/services/" + refURL(sv.Ref)}
			o.label("Statut", statusLabel(sv.Status))
			o.raw("Produit", sv.Product)
			o.raw("Échéance", s.fmtTime(sv.DueDate, "02/01/2006"))
			out = append(out, o)
		}
	case "server":
		for _, srv := range ix.inv.Servers {
			o := object{ref: srv.Ref, name: firstNonEmpty(srv.Name, srv.Ref.ID), sub: srv.OwnerEmail, url: "/infra/serveurs/" + refURL(srv.Ref)}
			state := "En service"
			if srv.Suspended {
				state = "Suspendu"
			}
			node := srv.NodeID
			if n := ix.nodeOf(srv); n != nil {
				node = firstNonEmpty(n.Name, n.FQDN, node)
			}
			addrs := make([]string, len(srv.IPs)) // the panel may reorder them
			for i, a := range srv.IPs {
				addrs[i] = a.String()
			}
			sort.Strings(addrs)
			o.label("État", state)
			o.raw("Node", node)
			o.raw("IP", strings.Join(addrs, ", "))
			o.raw("Nom", srv.Name)
			o.raw("Propriétaire", srv.OwnerEmail)
			out = append(out, o)
		}
	case "vm":
		for _, vm := range ix.inv.VMs {
			o := object{ref: vm.Ref, name: firstNonEmpty(vm.Name, vm.Ref.ID), sub: "VMID " + vm.Ref.ID, url: "/infra/nodes?q=" + url.QueryEscape(vm.Ref.ID)}
			o.label("État", vmStatusLabel(vm.Status))
			o.raw("Hôte", vm.NodeName)
			o.raw("Nom", vm.Name)
			out = append(out, o)
		}
	case "node":
		for _, n := range ix.inv.Nodes {
			o := object{ref: n.Ref, name: firstNonEmpty(n.Name, n.FQDN, n.Ref.ID), sub: n.FQDN, url: "/infra/nodes"}
			o.raw("État", n.Status)
			o.raw("Adresse", n.FQDN)
			o.raw("Allocations", num(n.AllocationsTotal))
			out = append(out, o)
		}
	case "dns":
		for _, rec := range ix.inv.IPs {
			o := object{ref: rec.Ref, name: firstNonEmpty(rec.Label, rec.Ref.ID), sub: rec.Zone, url: "/reseau?q=" + url.QueryEscape(rec.Label)}
			proxy := "IP exposée"
			if rec.Proxied {
				proxy = "Via Cloudflare"
			}
			o.raw("Adresse", rec.Addr.String())
			o.label("Proxy", proxy)
			o.raw("Nom", rec.Label)
			out = append(out, o)
		}
	case "tunnel":
		for _, t := range ix.inv.Tunnels {
			o := object{ref: t.Ref, name: firstNonEmpty(t.Name, t.Ref.ID), url: "/reseau"}
			o.raw("État", t.Status)
			o.raw("Nom", t.Name)
			out = append(out, o)
		}
	}
	return out
}

// comparableSources tells which sources can be compared: read without error in
// both inventories. Otherwise a failed or new source would look like a
// mass deletion or creation.
func comparableSources(old, cur *core.Inventory) (ok map[string]bool, skipped []string) {
	before := map[string]bool{}
	for _, s := range old.Sources {
		before[s.Name] = s.OK
	}
	ok = map[string]bool{}
	for _, s := range cur.Sources {
		if s.Kind == core.KindBackup {
			continue // backups come and go every day: they have their own page
		}
		if s.OK && before[s.Name] {
			ok[s.Name] = true
		} else {
			skipped = append(skipped, s.Name)
		}
	}
	return ok, skipped
}

func (s *Server) compare(old, cur *index, kind string, sources map[string]bool) []change {
	was := map[string]object{}
	for _, o := range s.objects(old, kind) {
		if sources[o.ref.Instance] {
			was[o.ref.String()] = o
		}
	}
	var out []change
	seen := map[string]bool{}
	for _, o := range s.objects(cur, kind) {
		key := o.ref.String()
		if !sources[o.ref.Instance] {
			continue
		}
		seen[key] = true
		c := change{Kind: kind, Ref: o.ref, Name: o.name, Sub: o.sub, URL: o.url}
		prev, known := was[key]
		if !known {
			c.What = changeAdded
			out = append(out, c)
			continue
		}
		for i, f := range o.fields {
			if f.Old = prev.fields[i].New; f.Old != f.New {
				c.Details = append(c.Details, f)
			}
		}
		if len(c.Details) > 0 {
			c.What = changeEdited
			out = append(out, c)
		}
	}
	for key, o := range was {
		if !seen[key] {
			out = append(out, change{What: changeRemoved, Kind: kind, Ref: o.ref, Name: o.name, Sub: o.sub})
		}
	}
	rank := map[string]int{changeRemoved: 0, changeAdded: 1, changeEdited: 2}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.What != b.What {
			return rank[a.What] < rank[b.What]
		}
		if a.Name != b.Name {
			return strings.ToLower(a.Name) < strings.ToLower(b.Name)
		}
		return a.Ref.String() < b.Ref.String()
	})
	return out
}

type changesData struct {
	Since   []option
	Kinds   []option
	Whats   []option
	From    time.Time
	To      time.Time
	History bool // an older inventory exists
	Short   bool // the history does not go back as far as asked
	Skipped string
	KPIs    []kpi
	Rows    []change
	Pager   pager
}

func (s *Server) changes(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	qv := r.URL.Query()
	since, kind, what := qv.Get("since"), qv.Get("kind"), qv.Get("what")
	days := map[string]int{"7d": 7, "30d": 30}[since]
	if days == 0 {
		since, days = "24h", 1
	}
	d := changesData{
		Since: options(since, "24h", "Depuis 24 heures", "7d", "Depuis 7 jours", "30d", "Depuis 30 jours"),
		Whats: options(what, "", "Tous les changements", changeAdded, "Nouveau", changeRemoved, "Disparu", changeEdited, "Modifié"),
		Kinds: []option{{Label: "Tous les objets", Selected: kind == ""}},
	}
	who := viewerOf(r)
	for _, k := range changeKinds {
		if who.CanRead(k.perm) {
			d.Kinds = append(d.Kinds, option{Value: k.kind, Label: k.label, Selected: kind == k.kind})
		}
	}
	page := view{Title: "Ce qui a changé", Nav: "changes", Snapshot: snap}

	history, ok := s.Store.(store.InventoryHistory)
	if ok && snap.Present {
		target := ix.inv.CollectedAt.AddDate(0, 0, -days)
		old, err := history.InventoryAt(r.Context(), target)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, err)
			return
		}
		if err == nil && old.CollectedAt.Before(ix.inv.CollectedAt) {
			d.History, d.From, d.To = true, old.CollectedAt, ix.inv.CollectedAt
			d.Short = old.CollectedAt.After(target)
			sources, skipped := comparableSources(old, ix.inv)
			d.Skipped = strings.Join(skipped, ", ")
			before := newIndex(old)
			count := map[string]int{}
			var rows []change
			for _, k := range changeKinds {
				if !who.CanRead(k.perm) {
					continue
				}
				for _, c := range s.compare(before, ix, k.kind, sources) {
					count[c.What]++
					if (kind == "" || kind == c.Kind) && (what == "" || what == c.What) {
						rows = append(rows, c)
					}
				}
			}
			tile := func(what, label, sub, icon string) kpi {
				return kpi{Label: label, Value: num(count[what]), Sub: sub, Icon: icon, URL: "/changements?since=" + since + "&what=" + what}
			}
			d.KPIs = []kpi{
				tile(changeAdded, "Nouveaux", "apparus sur la période", "plus"),
				tile(changeRemoved, "Disparus", "absents du dernier inventaire", "x"),
				tile(changeEdited, "Modifiés", "statut, échéance, node, adresse…", "refresh"),
			}
			p, lo, hi := paginate(r, len(rows), pageSize)
			d.Rows, d.Pager = rows[lo:hi], p
		}
	}
	page.Data = d
	s.render(w, r, http.StatusOK, "changes", page)
}

// KindLabel names the kind in the table.
func (c change) KindLabel() string {
	for _, k := range changeKinds {
		if k.kind == c.Kind {
			return k.label
		}
	}
	return c.Kind
}
