package web

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// Customers, services and machines typed in the console, and the buttons
// that let a page be filled from the page itself. Entries belong to the
// area of their page (customers, infra), not to the configuration.

const (
	customersPath = "/facturation/clients"
	servicesPath  = "/facturation/services"
	machinesPath  = "/infra/nodes"
	backupsPath   = "/infra/sauvegardes"
)

func (s *Server) manualRoutes(mux *http.ServeMux) {
	const cust, infr = store.PermCustomers, store.PermInfra
	form := func(perm, path string, get, post http.HandlerFunc) {
		mux.HandleFunc("GET "+path, s.writer(perm, s.withSettings(get)))
		mux.HandleFunc("POST "+path, s.writer(perm, s.withSettings(post)))
	}
	post := func(perm, path string, h http.HandlerFunc) {
		mux.HandleFunc("POST "+path, s.writer(perm, s.withSettings(h)))
	}
	form(cust, customersPath+"/nouveau", s.customerForm, s.customerSave)
	form(cust, customersPath+"/{ref}/modifier", s.customerForm, s.customerSave)
	post(cust, customersPath+"/{ref}/retirer", s.entryRemove("customer"))
	form(cust, servicesPath+"/nouveau", s.serviceForm, s.serviceSave)
	form(cust, servicesPath+"/{ref}/modifier", s.serviceForm, s.serviceSave)
	post(cust, servicesPath+"/{ref}/retirer", s.entryRemove("service"))
	post(store.PermSettings, servicesPath+"/{ref}/lien", s.serviceLink)
	post(infr, "/infra/serveurs/{ref}/usage", s.ownSave)
	form(infr, machinesPath+"/nouvelle", s.machineForm, s.machineSave)
	form(infr, machinesPath+"/{ref}/modifier", s.machineForm, s.machineSave)
	post(infr, machinesPath+"/{ref}/retirer", s.entryRemove("machine"))
}

func (s *Server) withManual(inv *core.Inventory) *core.Inventory {
	if s.Settings == nil {
		return inv
	}
	return core.WithManual(inv, s.Settings.State().Manual())
}

// --- add buttons ----------------------------------------------------------------

type pageAdd struct {
	Label, URL string
	Perm       string // area whose write permission it needs
	Main       bool
}

func connectURL(group, page string) string {
	return sourcesPath + "?groupe=" + group + "&retour=" + url.QueryEscape(page)
}

func financeURL(page string) string { return backTo(financePath, page) }

// backTo opens a form that comes back to the page.
func backTo(form, page string) string { return form + "?retour=" + url.QueryEscape(page) }

var pageButtons = map[string][]pageAdd{
	customersPath: {{"Ajouter un client", backTo(customersPath+"/nouveau", customersPath), store.PermCustomers, true},
		{"Brancher une facturation", connectURL("facturation", customersPath), store.PermSettings, false}},
	servicesPath: {{"Ajouter un service", backTo(servicesPath+"/nouveau", servicesPath), store.PermCustomers, true},
		{"Brancher une facturation", connectURL("facturation", servicesPath), store.PermSettings, false}},
	machinesPath: {{"Ajouter un VPS ou une machine", backTo(machinesPath+"/nouvelle", machinesPath), store.PermInfra, true},
		{"Brancher un panel ou Proxmox", connectURL("machines", machinesPath), store.PermSettings, false},
		{"Régler les coûts", financeURL(machinesPath), store.PermSettings, false}},
	"/infra/serveurs":          {{"Brancher un panel", connectURL("machines", "/infra/serveurs"), store.PermSettings, true}},
	"/infra/capacite":          {{"Brancher un panel", connectURL("machines", "/infra/capacite"), store.PermSettings, true}},
	backupsPath:                {{"Brancher des sauvegardes", connectURL("sauvegardes", backupsPath), store.PermSettings, true}},
	logsPath:                   {{"Brancher Loki", connectURL("logs", logsPath), store.PermSettings, true}},
	"/reseau":                  {{"Lier un compte Cloudflare", cloudflarePath, store.PermNetwork, true}},
	addressesPath:              {{"Ajouter une plage", rangesPath + "/nouvelle", store.PermNetwork, true}},
	"/facturation/rentabilite": {{"Régler coûts et offres", financeURL("/facturation/rentabilite"), store.PermSettings, false}},
	"/facturation/a-payer":     {{"Régler les échéances automatiques", financeURL("/facturation/a-payer"), store.PermSettings, false}},
	"/facturation/prix":        {{"Régler marge, charges et offres", financeURL("/facturation/prix"), store.PermSettings, false}},
	cashPath:                   {{"Régler le solde et les charges", financeURL(cashPath) + "#tresorerie", store.PermSettings, false}},
	"/facturation/cotisations": {{"Régler l'activité et l'ACRE", financeURL("/facturation/cotisations"), store.PermSettings, false}},
	"/systeme/sources":         {{"Brancher un système", sourcesPath, store.PermSettings, true}},
}

// pageAdds lists what this account may add from a page of the menu.
func (s *Server) pageAdds(path string, v *viewer) []pageAdd {
	if s.Settings == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(pageButtons[path]), func(a pageAdd) bool { return !v.CanWrite(a.Perm) })
}

// backParam is the page of this console to come back to, or def.
func backParam(r *http.Request, def string) string {
	if v := r.FormValue("retour"); v != "" {
		return safeNext(v)
	}
	return def
}

// --- machines on the pages ------------------------------------------------------

var machineTypes = []option{{Value: "vps", Label: "VPS"}, {Value: "dedicated", Label: "Serveur dédié"}, {Value: "web", Label: "Hébergement web"}, {Value: "other", Label: "Autre"}}

func machineTypeLabel(t string) string {
	for _, o := range machineTypes {
		if o.Value == t {
			return o.Label
		}
	}
	return t
}

type machineRow struct {
	core.Node
	Customer    *core.Customer
	CustomerURL string
	Services    int
	Days        int // before the renewal
	Cost        finance.Cents
}

// machines lists the machines typed in the console, the next to renew first.
func (ix *index) machines(today finance.Date, keep func(core.Node) bool) []machineRow {
	on := map[string]int{}
	for _, sv := range ix.inv.Services {
		on[sv.HostRef]++
	}
	var out []machineRow
	for _, n := range ix.inv.Nodes {
		if n.Machine == nil || keep != nil && !keep(n) {
			continue
		}
		row := machineRow{Node: n, Services: on[n.Ref.String()]}
		if c := ix.customerByRef(n.Machine.CustomerRef); c != nil {
			row.Customer, row.CustomerURL = c, ix.link(store.PermCustomers, customersPath+"/"+refURL(c.Ref))
		}
		if d := n.Machine.Renewal; !d.IsZero() {
			row.Days = int(d.Sub(today.Time).Hours() / 24)
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Machine.Renewal, out[j].Machine.Renewal
		if a.IsZero() != b.IsZero() {
			return b.IsZero()
		}
		return a.Before(b)
	})
	return out
}

// typedOn lists who a machine serves according to what was typed: the
// services put on it, and the customer it is rented for.
func (ix *index) typedOn(n core.Node, under []core.Node) []impactRow {
	hit := map[string]core.Node{n.Ref.String(): n}
	for _, x := range under {
		hit[x.Ref.String()] = x
	}
	var out []impactRow
	add := func(node core.Node, name string, sv *core.Service, c *core.Customer) {
		row := impactRow{Typed: true, serverRow: serverRow{Server: core.Server{Name: name}, Service: sv, Node: &node}}
		if sv != nil {
			row.ServiceURL = ix.link(store.PermCustomers, servicesPath+"/"+refURL(sv.Ref))
		}
		if c != nil {
			row.Name, row.Email, row.URL = c.Name, strings.TrimSpace(c.Email), ix.link(store.PermCustomers, customersPath+"/"+refURL(c.Ref))
		}
		out = append(out, row)
	}
	for _, sv := range ix.inv.Services {
		node, ok := hit[sv.HostRef]
		if v := ix.vps(sv.Ref); v != nil {
			node, ok = hit[v.Ref.String()]
		}
		if ok && (sv.Status == core.StatusActive || sv.Status == core.StatusPending) {
			add(node, firstNonEmpty(node.Name, node.FQDN), &sv, ix.customerOf(sv))
		}
	}
	if n.Machine != nil && n.Machine.CustomerRef != "" {
		add(n, firstNonEmpty(n.Name, n.FQDN), nil, ix.customerByRef(n.Machine.CustomerRef))
	}
	return out
}

// --- forms ----------------------------------------------------------------------

type entryForm struct {
	Kind      string // customer, service, machine
	V         url.Values
	ID        string // "" for a new one
	Version   int
	Action    string
	Remove    string
	Back      string
	Error     string
	Types     []option
	Statuses  []option
	Customers []option // nil: this account may not see customers
	Hosts     []option // nil: this account may not see machines
	Cost      bool
}

// entryID reads the reference in the address; it must be a typed entry.
func entryID(r *http.Request) (id string, ok bool) {
	ref := r.PathValue("ref")
	if ref == "" {
		return "", true
	}
	id, ok = strings.CutPrefix(ref, core.ManualRef("").String())
	return id, ok && id != ""
}

func (s *Server) customerOptions(ix *index, current string) []option {
	if !ix.who.CanRead(store.PermCustomers) {
		return nil
	}
	list := slices.Clone(ix.inv.Customers)
	sort.SliceStable(list, func(i, j int) bool {
		return strings.ToLower(firstNonEmpty(list[i].Name, list[i].Email)) < strings.ToLower(firstNonEmpty(list[j].Name, list[j].Email))
	})
	out := []option{{Label: "Aucun"}}
	found := current == ""
	for _, c := range list {
		o := option{Value: c.Ref.String(), Label: firstNonEmpty(c.Name, c.Email, c.Ref.ID), Selected: c.Ref.String() == current}
		if c.Name != "" && c.Email != "" {
			o.Label += " · " + c.Email
		}
		found = found || o.Selected
		out = append(out, o)
	}
	return keepCurrent(out, current, found)
}

// hostOptions: the machines, then the panel servers no other service has.
func (s *Server) hostOptions(ix *index, current string) []option {
	if !ix.who.CanRead(store.PermInfra) {
		return nil
	}
	out := []option{{Label: "Je ne sais pas"}}
	found := current == ""
	add := func(ref core.SourceRef, label string) {
		o := option{Value: ref.String(), Label: label, Selected: ref.String() == current}
		found = found || o.Selected
		out = append(out, o)
	}
	for _, n := range ix.inv.Nodes {
		add(n.Ref, "Machine "+firstNonEmpty(n.Name, n.FQDN, n.Ref.ID))
	}
	for _, srv := range ix.freeServers(current) {
		add(srv.Ref, "Serveur "+firstNonEmpty(srv.Name, srv.Ref.ID)+" · "+srv.Ref.Instance+" n° "+srv.Ref.ID)
	}
	return keepCurrent(out, current, found)
}

// keepCurrent: a source that did not answer must not empty a field.
func keepCurrent(list []option, current string, found bool) []option {
	if !found {
		list = append(list, option{Value: current, Label: current, Selected: true})
	}
	return list
}

func (ix *index) freeServers(current string) []core.Server {
	var out []core.Server
	for _, srv := range ix.inv.Servers {
		if l, taken := ix.linkSrv[srv.Ref.String()]; !taken || !l.Safe() || srv.Ref.String() == current {
			out = append(out, srv)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func (s *Server) renderEntry(w http.ResponseWriter, r *http.Request, status int, f entryForm) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	f.Action, f.Back = r.URL.Path, backParam(r, "")
	if f.ID != "" {
		f.Remove = strings.TrimSuffix(r.URL.Path, "/modifier") + "/retirer"
	}
	page := map[string]struct {
		add, nav, label, list string
	}{
		"customer": {"Ajouter un client", "customers", "Clients", customersPath},
		"service":  {"Ajouter un service", "services", "Services", servicesPath},
		"machine":  {"Ajouter un VPS ou une machine", "infrastructure", "Machines", machinesPath},
	}[f.Kind]
	title := page.add
	if f.ID != "" {
		title = "Modifier " + f.V.Get("name")
	}
	if f.Kind != "customer" {
		f.Customers = s.customerOptions(ix, f.V.Get("customer"))
	}
	switch f.Kind {
	case "service":
		f.Hosts = s.hostOptions(ix, f.V.Get("host"))
		f.Statuses = options(f.V.Get("status"), "active", "Actif", "suspended", "Suspendu", "pending", "En attente", "expired", "Expiré", "cancelled", "Résilié")
	case "machine":
		for _, o := range machineTypes {
			o.Selected = o.Value == f.V.Get("type")
			f.Types = append(f.Types, o)
		}
		f.Cost = viewerOf(r).CanWrite(store.PermFinance)
	}
	s.render(w, r, status, "manual_form", view{Title: title, Nav: page.nav, Snapshot: snap, Crumbs: []crumb{{page.label, page.list}}, Data: f})
}

// saveEntry audits and applies a form, then opens the record.
func (s *Server) saveEntry(w http.ResponseWriter, r *http.Request, f entryForm, act, detail, page string, save func(ctx context.Context, actor string) (string, error)) {
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	target := f.Kind
	if f.ID != "" {
		target = core.ManualRef(f.ID).String()
	}
	id := ""
	err := s.audited(ctx, actor, act, target, detail, func() (err error) {
		id, err = save(ctx, actor)
		return err
	})
	if err != nil {
		f.Error = s.settingError(err)
		s.renderEntry(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Enregistré."})
	http.Redirect(w, r, backParam(r, page+"/"+refURL(core.ManualRef(id))), http.StatusSeeOther)
}

func (s *Server) entryRemove(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st := s.Settings.State()
		id, ok := entryID(r)
		var name, page string
		var remove func(context.Context, string) error
		switch kind {
		case "customer":
			e, found := st.ManualCustomer(id)
			ok, name, page, remove = ok && found, e.V.Name, customersPath, s.Settings.RemoveCustomer
		case "service":
			e, found := st.ManualService(id)
			ok, name, page, remove = ok && found, e.V.Name, servicesPath, s.Settings.RemoveService
		default:
			e, found := st.ManualMachine(id)
			ok, name, page, remove = ok && found, e.V.Name, machinesPath, s.Settings.RemoveMachine
		}
		if !ok {
			s.notFound(w, r)
			return
		}
		ref := core.ManualRef(id)
		if r.PostFormValue("confirm") == "" {
			s.settingsRefused(w, r, "Coche la case pour confirmer : rien n'a été retiré.", page+"/"+refURL(ref)+"/modifier")
			return
		}
		ctx, cancel := s.detached(r)
		defer cancel()
		if err := s.audited(ctx, viewerOf(r).Name(), "manual.remove", ref.String(), name, func() error { return remove(ctx, id) }); err != nil {
			s.settingsRefused(w, r, s.settingError(err), page+"/"+refURL(ref)+"/modifier")
			return
		}
		s.notify(r, &flash{Tone: "ok", Title: "Retiré de Cairn."})
		http.Redirect(w, r, page, http.StatusSeeOther)
	}
}

// formEntry prepares what every form shares.
func formEntry(r *http.Request, kind, id string) entryForm {
	r.ParseForm()
	return entryForm{Kind: kind, ID: id, V: r.PostForm, Version: formVersion(r)}
}

func (s *Server) customerForm(w http.ResponseWriter, r *http.Request) {
	id, ok := entryID(r)
	f := entryForm{Kind: "customer", ID: id, V: url.Values{}}
	if id != "" {
		var e settings.Entry[settings.ManualCustomer]
		if e, ok = s.Settings.State().ManualCustomer(id); ok {
			f.Version = e.Meta.Version
			f.V.Set("name", e.V.Name)
			f.V.Set("email", e.V.Email)
		}
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	s.renderEntry(w, r, http.StatusOK, f)
}

func (s *Server) customerSave(w http.ResponseWriter, r *http.Request) {
	id, ok := entryID(r)
	if _, found := s.Settings.State().ManualCustomer(id); !ok || id != "" && !found {
		s.notFound(w, r)
		return
	}
	f := formEntry(r, "customer", id)
	c := settings.ManualCustomer{Name: f.V.Get("name"), Email: f.V.Get("email")}
	s.saveEntry(w, r, f, "manual.customer", c.Name, customersPath, func(ctx context.Context, actor string) (string, error) {
		return s.Settings.SaveCustomer(ctx, id, c, f.Version, actor)
	})
}

func (s *Server) serviceForm(w http.ResponseWriter, r *http.Request) {
	id, ok := entryID(r)
	q := r.URL.Query()
	f := entryForm{Kind: "service", ID: id, V: url.Values{"status": {"active"}, "customer": {q.Get("client")}, "host": {q.Get("machine")}}}
	if id != "" {
		var e settings.Entry[settings.ManualService]
		if e, ok = s.Settings.State().ManualService(id); ok {
			x := e.V
			f.Version = e.Meta.Version
			f.V = url.Values{"name": {x.Name}, "product": {x.Product}, "customer": {x.Customer}, "host": {x.Host}, "status": {string(x.Status)},
				"due": {dateText(x.Due)}, "ips": {joinIPs(x.IPs)}, "note": {x.Note}}
			if len(x.IPs) == 0 {
				f.V.Set("ips", "")
			}
		}
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	s.renderEntry(w, r, http.StatusOK, f)
}

var (
	errIPs  = settings.UserError("Une adresse IP est illisible : écris par exemple 203.0.113.10, séparées par des virgules.")
	errDate = settings.UserError("Une date est illisible.")
	errRef  = settings.UserError("Ce client ou cette machine n'existe plus : choisis dans la liste.")
)

func formDate(v url.Values, key string) (finance.Date, error) {
	raw := strings.TrimSpace(v.Get(key))
	if raw == "" {
		return finance.Date{}, nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil || t.Year() < 1990 || t.Year() > 2200 {
		return finance.Date{}, errDate
	}
	return finance.Date{Time: t}, nil
}

// chosen returns what a list sent. An account that does not see the list
// keeps what was stored; anything else must be in the inventory.
func chosen(v url.Values, key, stored string, visible bool, known func(string) bool) (string, error) {
	ref := v.Get(key)
	if !visible {
		return stored, nil
	}
	if ref == "" || ref == stored {
		return ref, nil
	}
	if !known(ref) {
		return "", errRef
	}
	return ref, nil
}

func (s *Server) serviceSave(w http.ResponseWriter, r *http.Request) {
	id, ok := entryID(r)
	old, found := s.Settings.State().ManualService(id)
	if !ok || id != "" && !found {
		s.notFound(w, r)
		return
	}
	f := formEntry(r, "service", id)
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	x := settings.ManualService{Name: f.V.Get("name"), Product: f.V.Get("product"), Status: core.ServiceStatus(f.V.Get("status")), Note: f.V.Get("note")}
	var problems [4]error
	x.Due, problems[0] = formDate(f.V, "due")
	for _, p := range strings.FieldsFunc(f.V.Get("ips"), func(c rune) bool { return c == ',' || c == ' ' || c == ';' }) {
		ip, err := netip.ParseAddr(p)
		if err != nil {
			problems[1] = errIPs
			break
		}
		x.IPs = append(x.IPs, ip)
	}
	x.Customer, problems[2] = chosen(f.V, "customer", old.V.Customer, ix.who.CanRead(store.PermCustomers), func(ref string) bool { return ix.customerByRef(ref) != nil })
	x.Host, problems[3] = chosen(f.V, "host", old.V.Host, ix.who.CanRead(store.PermInfra), func(ref string) bool {
		_, node := ix.nodes[ref]
		return node || slices.ContainsFunc(ix.freeServers(""), func(srv core.Server) bool { return srv.Ref.String() == ref })
	})
	s.saveEntry(w, r, f, "manual.service", x.Name, servicesPath, func(ctx context.Context, actor string) (string, error) {
		if err := errors.Join(problems[:]...); err != nil {
			return "", err
		}
		return s.Settings.SaveService(ctx, id, x, f.Version, actor)
	})
}

func (s *Server) machineForm(w http.ResponseWriter, r *http.Request) {
	id, ok := entryID(r)
	today := s.today()
	month := finance.Date{Time: today.AddDate(0, 0, 1-today.Day())}
	f := entryForm{Kind: "machine", ID: id, V: url.Values{"type": {"vps"}, "customer": {r.URL.Query().Get("client")}, "since": {dateText(month)}}}
	if id != "" {
		var e settings.Entry[settings.ManualMachine]
		if e, ok = s.Settings.State().ManualMachine(id); ok {
			x := e.V
			f.Version = e.Meta.Version
			f.V = url.Values{"name": {x.Name}, "type": {x.Type}, "provider": {x.Provider}, "address": {x.Address}, "customer": {x.Customer},
				"renewal": {dateText(x.Renewal)}, "backups": {x.Backups}, "note": {x.Note}, "since": {dateText(month)}}
			if viewerOf(r).CanWrite(store.PermFinance) && x.Cost > 0 {
				f.V.Set("cost", amountText(x.Cost))
				f.V.Set("since", dateText(x.Since))
			}
		}
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	s.renderEntry(w, r, http.StatusOK, f)
}

func (s *Server) machineSave(w http.ResponseWriter, r *http.Request) {
	id, ok := entryID(r)
	old, found := s.Settings.State().ManualMachine(id)
	if !ok || id != "" && !found {
		s.notFound(w, r)
		return
	}
	f := formEntry(r, "machine", id)
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	x := settings.ManualMachine{Name: f.V.Get("name"), Type: f.V.Get("type"), Provider: f.V.Get("provider"), Address: f.V.Get("address"),
		Backups: f.V.Get("backups"), Note: f.V.Get("note"), Cost: old.V.Cost, Since: old.V.Since}
	var problems [4]error
	x.Renewal, problems[0] = formDate(f.V, "renewal")
	x.Customer, problems[1] = chosen(f.V, "customer", old.V.Customer, ix.who.CanRead(store.PermCustomers), func(ref string) bool { return ix.customerByRef(ref) != nil })
	if ix.who.CanWrite(store.PermFinance) { // the others neither see nor change it
		x.Cost, x.Since = 0, finance.Date{}
		if raw := strings.TrimSpace(f.V.Get("cost")); raw != "" {
			if x.Cost, problems[2] = finance.ParseEUR(raw); problems[2] != nil {
				problems[2] = settings.ErrCost
			}
			x.Since, problems[3] = formDate(f.V, "since")
		}
	}
	s.saveEntry(w, r, f, "manual.machine", x.Name, machinesPath, func(ctx context.Context, actor string) (string, error) {
		if err := errors.Join(problems[:]...); err != nil {
			return "", err
		}
		return s.Settings.SaveMachine(ctx, id, x, f.Version, actor)
	})
}

// --- link between a service of a billing system and a server ----------------------

// linkOptions lists the servers, then the VMs, a service may be linked to by
// hand, for administrators. One typed in the console names its server in its
// own form: only the VMs are left. nil: the page offers nothing.
func (s *Server) linkOptions(ix *index, sv core.Service) []option {
	if s.Settings == nil || ix.who == nil || !ix.who.CanWrite(store.PermSettings) {
		return nil
	}
	current := s.Settings.State().Links[sv.Ref.String()]
	out := []option{{Label: "Laisser Cairn trouver"}}
	found := current == ""
	add := func(ref core.SourceRef, label string) {
		o := option{Value: ref.String(), Label: label + " · " + ref.Instance + " n° " + ref.ID, Selected: ref.String() == current}
		found = found || o.Selected
		out = append(out, o)
	}
	if sv.Ref.Manual() {
		out[0].Label = "Aucun VPS"
	} else {
		for _, srv := range ix.freeServers(firstNonEmpty(current, ix.linkSvc[sv.Ref.String()].Server.String())) {
			add(srv.Ref, firstNonEmpty(srv.Name, srv.Ref.ID))
		}
	}
	taken := map[core.SourceRef]bool{}
	for _, l := range ix.inv.VMLinks {
		taken[l.Server] = l.Service != sv.Ref
	}
	vms := slices.DeleteFunc(core.RentableVMs(ix.inv), func(v core.VM) bool { return taken[v.Ref] })
	slices.SortStableFunc(vms, func(a, b core.VM) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	for _, v := range vms {
		add(v.Ref, "VPS · "+firstNonEmpty(v.Name, v.Ref.ID))
	}
	if sv.Ref.Manual() && len(vms) == 0 && found {
		return nil
	}
	return keepCurrent(out, current, found)
}

func (s *Server) serviceLink(w http.ResponseWriter, r *http.Request) {
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	sv, ok := ix.services[r.PathValue("ref")]
	if !ok {
		s.notFound(w, r)
		return
	}
	page, server := servicesPath+"/"+refURL(sv.Ref), r.PostFormValue("server")
	if server != "" && !slices.ContainsFunc(s.linkOptions(ix, sv), func(o option) bool { return o.Value == server }) {
		s.settingsRefused(w, r, "Ce serveur n'existe plus, ou il est déjà lié à un autre service.", page)
		return
	}
	s.changeSetting(w, r, "settings.link", sv.Ref.String(), "serveur "+strconv.Quote(server), "Lien enregistré.", page, true, func(ctx context.Context, actor string) error {
		return s.Settings.SaveLink(ctx, sv.Ref.String(), server, actor)
	})
}
