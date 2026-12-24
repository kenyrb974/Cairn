package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// Suggestions under the search box, while the operator types. The box is a
// plain form that works without them: static/suggest.js only shows what
// this file answers.

const (
	suggestPerKind = 4
	suggestMin     = 2 // characters
	suggestMax     = 200
	// suggestCache: typing a name asks several times in a row, so the
	// index of the inventory is kept this long.
	suggestCache = 15 * time.Second
)

// suggestion is one line. Its page is always one that the account may open.
type suggestion struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Sub   string `json:"sub,omitempty"`
	URL   string `json:"url"`
}

type suggestOut struct {
	Items  []suggestion `json:"items"`
	Status string       `json:"status"` // read aloud, and shown when there is none
}

// suggestIndex keeps the index of the latest inventory for a moment.
type suggestIndex struct {
	mu sync.Mutex
	ix *index
	at time.Time
	st *settings.State // the settings it was built with, typed entries included
}

func (s *Server) indexFor(ctx context.Context, v *viewer) (*index, error) {
	c := &s.suggestIndex
	c.mu.Lock()
	defer c.mu.Unlock()
	var st *settings.State // replaced as a whole by each change
	if s.Settings != nil {
		st = s.Settings.State()
	}
	if age := time.Since(c.at); c.ix == nil || c.st != st || age > suggestCache {
		inv, _, err := s.loadInventory(ctx)
		if err != nil {
			return nil, err
		}
		c.ix, c.at, c.st = newIndex(inv), time.Now(), st
	}
	ix := *c.ix // the maps are shared and only read
	ix.who = v
	return &ix, nil
}

// forget makes the next suggestions read the inventory again. Call it when
// a page changed what the inventory holds.
func (c *suggestIndex) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ix = nil
}

func (s *Server) suggest(w http.ResponseWriter, r *http.Request) {
	q, out := strings.TrimSpace(r.URL.Query().Get("q")), suggestOut{Items: []suggestion{}}
	if n := utf8.RuneCountInString(q); n >= suggestMin && n <= suggestMax {
		v := viewerOf(r)
		ix, err := s.indexFor(r.Context(), v)
		if err != nil {
			s.Logf("web: suggestions: %v", err)
			http.Error(w, "erreur interne", http.StatusInternalServerError)
			return
		}
		out.Items = append(out.Items, s.suggestions(r.Context(), ix, v, q)...)
		c := catalogs[s.langOf(r)]
		for i := range out.Items {
			out.Items[i].Kind = c.text(out.Items[i].Kind)
		}
		switch n := len(out.Items); n {
		case 0:
			out.Status = c.text("Aucun résultat.")
		case 1:
			out.Status = c.text("1 suggestion")
		default:
			out.Status = c.text(num(n) + " suggestions")
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(out)
}

// suggestions lists the best matches, customers first. A kind is only
// looked up when the account may open its pages.
func (s *Server) suggestions(ctx context.Context, ix *index, v *viewer, q string) []suggestion {
	cust, infra, network := v.CanRead(store.PermCustomers), v.CanRead(store.PermInfra), v.CanRead(store.PermNetwork)
	t := parseTarget(q)
	d := ix.search(q, cust, infra, false)

	groups := make([][]suggestion, 6)
	seen := map[string]bool{}
	add := func(group int, kind, label, sub, url string) {
		if len(groups[group]) < suggestPerKind && !seen[url] {
			seen[url] = true
			groups[group] = append(groups[group], suggestion{kind, label, sub, url})
		}
	}
	customer := func(c core.Customer) {
		if cust {
			add(0, "Client", firstNonEmpty(c.Name, c.Email, c.Ref.ID), c.Email, "/facturation/clients/"+refURL(c.Ref))
		}
	}
	service := func(sv core.Service, c *core.Customer) {
		if cust {
			sub := sv.CustomerEmail
			if c != nil {
				sub = firstNonEmpty(c.Name, c.Email)
			}
			add(1, "Service", firstNonEmpty(sv.Name, sv.Product, sv.Ref.ID), sub, "/facturation/services/"+refURL(sv.Ref))
		}
	}
	server := func(row serverRow, addrs string) {
		if infra {
			add(2, "Serveur", firstNonEmpty(row.Name, row.Ref.ID), addrs, "/infra/serveurs/"+refURL(row.Ref))
		}
	}
	for _, h := range d.Holders { // an address, or a domain that leads to one
		if h.Customer != nil {
			customer(*h.Customer)
		}
		if h.Service != nil {
			service(*h.Service, h.Customer)
		}
		if h.Server != nil {
			server(*h.Server, h.Addrs)
		}
	}
	for _, c := range d.Customers {
		customer(c.Customer)
	}
	for _, sv := range d.Services {
		service(sv.Service, sv.Customer)
	}
	for _, sv := range d.Servers {
		server(sv, joinIPs(sv.IPs))
	}
	for _, n := range d.Nodes {
		add(3, "Machine", firstNonEmpty(n.Name, n.FQDN, n.Ref.ID), n.FQDN, "/infra/nodes/"+refURL(n.Ref))
	}
	for _, vm := range d.VMs {
		add(4, "Machine virtuelle", firstNonEmpty(vm.Name, vm.Ref.ID), vm.NodeName, "/infra/nodes?q="+url.QueryEscape(vm.Ref.ID))
	}
	if network {
		for _, h := range s.hosts(ctx, v, ix) {
			var values []string
			match := contains(h.Name, strings.ToLower(t.Text))
			for _, rec := range h.Records {
				values = append(values, rec.Value)
				if a, err := netip.ParseAddr(rec.Value); err == nil && t.Prefix.IsValid() {
					match = match || t.Prefix.Contains(a.Unmap())
				} else {
					match = match || contains(rec.Value, strings.ToLower(t.Text))
				}
			}
			// Who owns the domain is not part of the match: it would tell
			// a network account which customer is behind it.
			if match {
				add(5, "Domaine", h.Name, strings.Join(values, ", "), "/reseau/domaines/"+url.PathEscape(h.Name))
			}
		}
	}
	var out []suggestion
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}
