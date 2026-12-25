package web

import (
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// Address ranges typed in the console, who uses each address according to
// the inventory, and reservations. Reserving is a record in Cairn: nothing
// is configured on the network, in a panel or at the provider.

const (
	addressesPath = "/reseau/adresses"
	rangesPath    = addressesPath + "/plages"
	reservePath   = addressesPath + "/reserver"
	releasePath   = addressesPath + "/liberer"

	// listedRange: up to this size every address is listed, free ones
	// included; above, only those that something is known of.
	listedRange  = 4096
	shownHolders = 3
)

func (s *Server) addressRoutes(mux *http.ServeMux) {
	const netw = store.PermNetwork
	write := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, s.writer(netw, s.withSettings(h))) }
	mux.HandleFunc("GET "+addressesPath, s.space(netw, s.addresses))
	mux.HandleFunc("GET "+rangesPath+"/{id}", s.space(netw, s.rangePage))
	write("GET "+rangesPath+"/nouvelle", s.rangeForm)
	write("POST "+rangesPath+"/nouvelle", s.rangeSave)
	write("GET "+rangesPath+"/{id}/modifier", s.rangeForm)
	write("POST "+rangesPath+"/{id}/modifier", s.rangeSave)
	write("POST "+rangesPath+"/{id}/retirer", s.rangeRemove)
	write("GET "+reservePath, s.reserveForm)
	write("POST "+reservePath, s.reserveSave)
	write("POST "+releasePath, s.release)
}

func (s *Server) canReserve(r *http.Request) bool {
	return s.Settings != nil && viewerOf(r).CanWrite(store.PermNetwork)
}

func (s *Server) addressBook(ix *index) *core.AddressBook {
	return core.NewAddressBook(ix.inv, s.today().Time)
}

var addressStates = map[string]string{
	core.AddrConflict: "Conflit",
	core.AddrUsed:     "Utilisée",
	core.AddrReserved: "Réservée",
	core.AddrGateway:  "Passerelle",
	core.AddrDNS:      "Dans le DNS seulement",
	core.AddrFree:     "Libre",
	core.AddrEdge:     "Hors usage",
}

var addressTones = map[string]string{
	core.AddrConflict: "bad", core.AddrUsed: "ok", core.AddrReserved: "info", core.AddrDNS: "warn",
}

// party is one thing that has an address, with what this account may open.
type party struct {
	Icon, Name, URL       string
	Ports                 string
	Customer, CustomerURL string
}

func (ix *index) customerParty(ref string) (name, link string) {
	if ref == "" {
		return "", ""
	}
	if c := ix.customerByRef(ref); c != nil {
		return firstNonEmpty(c.Name, c.Email, c.Ref.ID), ix.link(store.PermCustomers, customersPath+"/"+refURL(c.Ref))
	}
	return ref, "" // no longer in the inventory
}

func (ix *index) party(u core.AddressUse) party {
	var p party
	switch {
	case u.Server != nil:
		p.Icon, p.Name, p.URL = "server", u.Server.ID, ix.link(store.PermInfra, "/infra/serveurs/"+refURL(*u.Server))
		if srv, ok := ix.servers[u.Server.String()]; ok {
			p.Name = firstNonEmpty(srv.Name, srv.Ref.ID)
		}
	case u.Service != nil:
		p.Icon, p.Name, p.URL = "receipt", u.Service.ID, ix.link(store.PermCustomers, servicesPath+"/"+refURL(*u.Service))
		if sv, ok := ix.services[u.Service.String()]; ok {
			p.Name = firstNonEmpty(sv.Name, sv.Product, sv.Ref.ID)
		}
	case u.Node != nil:
		p.Icon, p.Name, p.URL = "cpu", ix.machineName(u.Node.String()), ix.link(store.PermInfra, machinesPath+"/"+refURL(*u.Node))
	}
	var ports []string
	for _, n := range u.Ports {
		ports = append(ports, strconv.Itoa(int(n)))
	}
	p.Ports = strings.Join(ports, ", ")
	p.Customer, p.CustomerURL = ix.customerParty(u.Customer)
	return p
}

func (ix *index) machineName(ref string) string {
	if n, ok := ix.nodes[ref]; ok {
		return firstNonEmpty(n.Name, n.FQDN, n.Ref.ID)
	}
	return ref
}

type addressRow struct {
	core.AddressInfo
	Label, Tone string
	Range       *core.IPRange
	Parties     []party
	More        int
	// What the reservation says.
	Customer, CustomerURL string
	Machine, MachineURL   string
	Until                 finance.Date
	CanReserve            bool
}

func (ix *index) addressRow(i core.AddressInfo, b *core.AddressBook, edit bool) addressRow {
	row := addressRow{AddressInfo: i, Label: addressStates[i.State], Tone: firstNonEmpty(addressTones[i.State], "muted")}
	if rg, ok := b.RangeOf(i.Addr); ok {
		row.Range = &rg
	}
	for _, u := range i.Uses {
		if len(row.Parties) == shownHolders {
			row.More = len(i.Uses) - shownHolders
			break
		}
		row.Parties = append(row.Parties, ix.party(u))
	}
	if r := i.Reservation; r != nil {
		row.Customer, row.CustomerURL = ix.customerParty(r.Customer)
		if r.Host != "" {
			row.Machine = ix.machineName(r.Host)
			if n, ok := ix.nodes[r.Host]; ok {
				row.MachineURL = ix.link(store.PermInfra, machinesPath+"/"+refURL(n.Ref))
			}
		}
		row.Until = finance.Date{Time: r.Until}
	}
	row.CanReserve = edit && row.Range != nil && i.State != core.AddrGateway && i.State != core.AddrEdge
	return row
}

// haystack leaves the customer out when this account may not search them.
func (row addressRow) haystack(customers bool) string {
	parts := append([]string{row.Addr.String()}, row.Names...)
	for _, p := range row.Parties {
		parts = append(parts, p.Name)
		if customers {
			parts = append(parts, p.Customer)
		}
	}
	if r := row.Reservation; r != nil {
		parts = append(parts, r.Label, r.Note, row.Machine)
		if customers {
			parts = append(parts, row.Customer)
		}
	}
	return strings.Join(parts, " ")
}

type conflictRow struct {
	Addr, At, Text string
	Parties        []party
	Reservation    *core.IPReservation
	RangeURL       string
}

func (ix *index) conflictRows(b *core.AddressBook, list []core.AddressConflict) []conflictRow {
	var out []conflictRow
	for _, c := range list {
		row := conflictRow{Addr: c.Addr.String(), At: c.Addr.String(), Parties: []party{ix.party(c.A)}}
		if c.Port != 0 {
			row.At = netip.AddrPortFrom(c.Addr, c.Port).String()
		}
		switch {
		case c.Reserved:
			row.Text, row.Reservation = "Réservée pour autre chose", b.At(c.Addr).Reservation
		case c.Port != 0:
			row.Text = "Deux serveurs ont le même port sur cette adresse"
		default:
			row.Text = "Deux clients différents ont cette adresse"
		}
		if !c.Reserved {
			row.Parties = append(row.Parties, ix.party(c.B))
		}
		if rg, ok := b.RangeOf(c.Addr); ok {
			row.RangeURL = rangesPath + "/" + rg.ID + "?q=" + url.QueryEscape(row.Addr)
		}
		out = append(out, row)
	}
	return out
}

// --- every range ------------------------------------------------------------

type rangeRow struct {
	core.IPRange
	Used, Reserved, Conflicts int
	Free                      int
	Countable                 bool
	Bar                       barData
}

func newRangeRow(b *core.AddressBook, rg core.IPRange) rangeRow {
	row := rangeRow{IPRange: rg, Countable: rg.Size() > 0}
	busy, edges := 0, 0
	for _, a := range b.Known(rg) {
		switch b.At(a).State {
		case core.AddrConflict:
			row.Conflicts++
			row.Used++
		case core.AddrUsed:
			row.Used++
		case core.AddrReserved:
			row.Reserved++
		case core.AddrEdge:
			edges++
		case core.AddrFree: // its reservation is over
			continue
		}
		busy++
	}
	if row.Countable {
		row.Free = rg.Size() - busy
		if usable := rg.Size() - edges; usable > 0 {
			row.Bar = barData{Pct: (usable - row.Free) * 100 / usable, Tone: "ok"}
		}
		switch {
		case row.Bar.Pct >= 95:
			row.Bar.Tone = "bad"
		case row.Bar.Pct >= 80:
			row.Bar.Tone = "warn"
		}
	}
	return row
}

type outsideRow struct {
	Prefix string
	Count  int
	URL    string
}

type addressesData struct {
	KPIs      []kpi
	Ranges    []rangeRow
	Conflicts []conflictRow
	Expired   []addressRow
	Outside   []outsideRow
	CanEdit   bool
	Partial   bool // a source did not answer: a free address may not be
}

func (s *Server) addresses(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	b := s.addressBook(ix)
	d := addressesData{CanEdit: s.canReserve(r), Conflicts: ix.conflictRows(b, b.Conflicts()), Partial: len(ix.inv.Errors) > 0}
	used, reserved, free, conflicts := 0, 0, 0, 0
	for _, rg := range b.Ranges {
		row := newRangeRow(b, rg)
		used, reserved, free, conflicts = used+row.Used, reserved+row.Reserved, free+row.Free, conflicts+row.Conflicts
		d.Ranges = append(d.Ranges, row)
	}
	for _, res := range ix.inv.Reserved {
		if i := b.At(res.Addr); i.Expired {
			d.Expired = append(d.Expired, ix.addressRow(i, b, d.CanEdit))
		}
	}
	for p, n := range b.Outside() {
		d.Outside = append(d.Outside, outsideRow{p.String(), n, rangesPath + "/nouvelle?plage=" + url.QueryEscape(p.String())})
	}
	slices.SortFunc(d.Outside, func(x, y outsideRow) int {
		if x.Count != y.Count {
			return y.Count - x.Count
		}
		return strings.Compare(x.Prefix, y.Prefix)
	})
	tone := ""
	if conflicts > 0 {
		tone = "bad"
	}
	d.KPIs = []kpi{
		{Label: "Libres", Value: num(free), Sub: "sans les plages IPv6"},
		{Label: "Utilisées", Value: num(used), Sub: "vues sur un serveur, un service ou une machine"},
		{Label: "Réservées", Value: num(reserved), Sub: "mises de côté, pas encore utilisées"},
		{Label: "En conflit", Value: num(conflicts), Sub: "à corriger", Tone: tone},
	}
	s.render(w, r, http.StatusOK, "addresses", view{Title: "Adresses IP", Nav: "addresses", Snapshot: snap, Data: d})
}

// --- one range --------------------------------------------------------------

type rangeData struct {
	Row       rangeRow
	Rows      []addressRow
	Conflicts []conflictRow
	Pager     pager
	Q         string
	States    []option
	Next      string // first free address
	All       bool   // free addresses are listed too
	CanEdit   bool
	Partial   bool
}

func (s *Server) rangePage(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	i := slices.IndexFunc(ix.inv.Ranges, func(x core.IPRange) bool { return x.ID == r.PathValue("id") })
	if i < 0 {
		s.notFound(w, r)
		return
	}
	rg, b, qv := ix.inv.Ranges[i], s.addressBook(ix), r.URL.Query()
	state, q := qv.Get("etat"), query(qv)
	customers := ix.who.CanRead(store.PermCustomers)
	d := rangeData{Row: newRangeRow(b, rg), Q: strings.TrimSpace(qv.Get("q")), CanEdit: s.canReserve(r), Partial: len(ix.inv.Errors) > 0,
		All: rg.Size() > 0 && rg.Size() <= listedRange}
	if a, ok := b.NextFree(rg); ok {
		d.Next = a.String()
	}
	list := b.Known(rg)
	if d.All {
		list = list[:0]
		for a := rg.Prefix.Addr(); a.IsValid() && rg.Prefix.Contains(a); a = a.Next() {
			list = append(list, a)
		}
	}
	var rows []addressRow
	for _, a := range list {
		info := b.At(a)
		if state != "" && info.State != state && !(state == "expired" && info.Expired) {
			continue
		}
		row := ix.addressRow(info, b, d.CanEdit)
		if q != "" && !contains(row.haystack(customers), q) {
			continue
		}
		rows = append(rows, row)
	}
	for _, c := range b.Conflicts() {
		if rg.Prefix.Contains(c.Addr) {
			d.Conflicts = append(d.Conflicts, ix.conflictRows(b, []core.AddressConflict{c})...)
		}
	}
	p, lo, hi := paginate(r, len(rows), pageSize)
	d.Rows, d.Pager = rows[lo:hi], p
	pairs := []string{"", "Tous les états"}
	for _, st := range []string{core.AddrConflict, core.AddrUsed, core.AddrReserved, core.AddrFree, core.AddrDNS} {
		if st != core.AddrFree || d.All {
			pairs = append(pairs, st, addressStates[st])
		}
	}
	d.States = options(state, append(pairs, "expired", "Réservation terminée")...)
	s.render(w, r, http.StatusOK, "address_range", view{Title: rg.Name, Nav: "addresses", Snapshot: snap, Crumbs: []crumb{{"Adresses IP", addressesPath}}, Data: d})
}

type addressForm struct {
	V         url.Values
	Version   int
	Action    string
	Back      string
	Error     string
	Remove    string // address of the form that removes it, "" for a new one
	Customers []option
	Machines  []option
	Uses      []party // who already has the address
}

func (s *Server) rangeForm(w http.ResponseWriter, r *http.Request) {
	f := addressForm{V: url.Values{"prefix": {r.URL.Query().Get("plage")}}}
	if id := r.PathValue("id"); id != "" {
		e, ok := s.Settings.State().Range(id)
		if !ok {
			s.notFound(w, r)
			return
		}
		f.Version = e.Meta.Version
		f.V = url.Values{"name": {e.V.Name}, "prefix": {e.V.Prefix.String()}, "note": {e.V.Note}}
		if e.V.Gateway.IsValid() {
			f.V.Set("gateway", e.V.Gateway.String())
		}
	}
	s.renderRange(w, r, http.StatusOK, f)
}

func (s *Server) renderRange(w http.ResponseWriter, r *http.Request, status int, f addressForm) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	title := "Ajouter une plage"
	f.Action, f.Back = r.URL.Path, addressesPath
	if id := r.PathValue("id"); id != "" {
		title, f.Back = "Modifier la plage", rangesPath+"/"+url.PathEscape(id)
		f.Remove = f.Back + "/retirer"
	}
	s.render(w, r, status, "address_range_form", view{Title: title, Nav: "addresses", Snapshot: snap, Crumbs: []crumb{{"Adresses IP", addressesPath}}, Data: f})
}

func (s *Server) rangeSave(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.Settings.State().Range(id); id != "" && !ok {
		s.notFound(w, r)
		return
	}
	r.ParseForm()
	f := addressForm{V: r.PostForm, Version: formVersion(r)}
	x := settings.IPRange{Name: f.V.Get("name"), Note: f.V.Get("note")}
	var err error
	if x.Prefix, err = settings.ParseRange(f.V.Get("prefix")); err == nil && strings.TrimSpace(f.V.Get("gateway")) != "" {
		x.Gateway, err = settings.ParseAddress(f.V.Get("gateway"))
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	if err == nil {
		err = s.audited(ctx, actor, "ip.range", x.Prefix.String(), x.Name, func() (err error) {
			id, err = s.Settings.SaveRange(ctx, id, x, f.Version, actor)
			return err
		})
	}
	if err != nil {
		f.Error = s.settingError(err)
		s.renderRange(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Plage enregistrée."})
	http.Redirect(w, r, rangesPath+"/"+url.PathEscape(id), http.StatusSeeOther)
}

func (s *Server) rangeRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	e, ok := s.Settings.State().Range(id)
	if !ok {
		s.notFound(w, r)
		return
	}
	form := rangesPath + "/" + url.PathEscape(id) + "/modifier"
	if r.PostFormValue("confirm") == "" {
		s.settingsRefused(w, r, "Coche la case pour confirmer : rien n'a été retiré.", form)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err := s.audited(ctx, viewerOf(r).Name(), "ip.range.remove", e.V.Prefix.String(), e.V.Name, func() error { return s.Settings.RemoveRange(ctx, id) })
	if err != nil {
		s.settingsRefused(w, r, s.settingError(err), form)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Plage retirée de Cairn."})
	http.Redirect(w, r, addressesPath, http.StatusSeeOther)
}

// --- reservations -------------------------------------------------------------

var errAddrInUse = settings.UserError("Cette adresse est déjà utilisée par autre chose : prends-en une autre, ou choisis le client ou la machine qui l'utilise.")

func (s *Server) reserveForm(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	qv := r.URL.Query()
	f := addressForm{V: url.Values{"ip": {strings.TrimSpace(qv.Get("ip"))}}}
	if a, err := settings.ParseAddress(qv.Get("ip")); err == nil {
		if e, ok := s.Settings.State().Reservation(a); ok {
			f.Version = e.Meta.Version
			f.V = url.Values{"ip": {a.String()}, "label": {e.V.Label}, "customer": {e.V.Customer}, "host": {e.V.Host}, "until": {dateText(e.V.Until)}, "note": {e.V.Note}}
		}
	}
	s.renderReserve(w, r, http.StatusOK, f, ix, snap)
}

func (s *Server) renderReserve(w http.ResponseWriter, r *http.Request, status int, f addressForm, ix *index, snap snapshotInfo) {
	title := "Réserver une adresse"
	f.Action, f.Back = reservePath, addressesPath
	f.Customers = s.customerOptions(ix, f.V.Get("customer"))
	f.Machines = machineOptions(ix, f.V.Get("host"))
	crumbs := []crumb{{"Adresses IP", addressesPath}}
	if a, err := settings.ParseAddress(f.V.Get("ip")); err == nil {
		b := s.addressBook(ix)
		row := ix.addressRow(b.At(a), b, false)
		f.Uses = row.Parties
		if row.Range != nil {
			f.Back = rangesPath + "/" + url.PathEscape(row.Range.ID)
			crumbs = append(crumbs, crumb{row.Range.Name, f.Back})
		}
		if f.Version > 0 {
			title, f.Remove = "Réservation de "+a.String(), releasePath
		}
	}
	s.render(w, r, status, "address_reserve", view{Title: title, Nav: "addresses", Snapshot: snap, Crumbs: crumbs, Data: f})
}

// machineOptions: nil when this account may not see the machines.
func machineOptions(ix *index, current string) []option {
	if !ix.who.CanRead(store.PermInfra) {
		return nil
	}
	out := []option{{Label: "Aucune"}}
	found := current == ""
	for _, n := range ix.inv.Nodes {
		o := option{Value: n.Ref.String(), Label: firstNonEmpty(n.Name, n.FQDN, n.Ref.ID) + " · " + n.Ref.Instance, Selected: n.Ref.String() == current}
		found = found || o.Selected
		out = append(out, o)
	}
	return keepCurrent(out, current, found)
}

func (s *Server) reserveSave(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	r.ParseForm()
	f := addressForm{V: r.PostForm, Version: formVersion(r)}
	a, err := settings.ParseAddress(f.V.Get("ip"))
	var old settings.Entry[settings.IPReservation]
	if err == nil {
		old, _ = s.Settings.State().Reservation(a)
	}
	x := settings.IPReservation{Label: f.V.Get("label"), Note: f.V.Get("note")}
	var problems [3]error
	x.Until, problems[0] = formDate(f.V, "until")
	x.Customer, problems[1] = chosen(f.V, "customer", old.V.Customer, ix.who.CanRead(store.PermCustomers), func(ref string) bool { return ix.customerByRef(ref) != nil })
	x.Host, problems[2] = chosen(f.V, "host", old.V.Host, ix.who.CanRead(store.PermInfra), func(ref string) bool { _, ok := ix.nodes[ref]; return ok })
	if err = errors.Join(append(problems[:], err)...); err == nil && f.Version == 0 && old.Meta.Version > 0 {
		err = settings.ErrAddrTaken
	}
	if err == nil {
		// An existing reservation that keeps its holder may still be edited
		// when it is in conflict: the conflict is already reported.
		was := core.IPReservation{Until: old.V.Until.Time}
		if old.Meta.Version == 0 || was.Expired(s.today().Time) || old.V.Customer != x.Customer || old.V.Host != x.Host {
			if _, taken := s.addressBook(ix).Blocker(core.IPReservation{Addr: a, Customer: x.Customer, Host: x.Host}); taken {
				err = errAddrInUse
			}
		}
	}
	if err == nil {
		ctx, cancel := s.detached(r)
		defer cancel()
		actor := viewerOf(r).Name()
		err = s.audited(ctx, actor, "ip.reserve", a.String(), strings.TrimSpace(x.Label), func() error {
			return s.Settings.Reserve(ctx, a, x, f.Version, actor)
		})
	}
	if err != nil {
		f.Error = s.settingError(err)
		s.renderReserve(w, r, http.StatusUnprocessableEntity, f, ix, snap)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Adresse réservée dans Cairn.", Lines: []string{"Rien n'a changé sur le réseau : règle l'adresse toi-même sur la machine ou dans le panel."}})
	http.Redirect(w, r, s.rangeURL(a), http.StatusSeeOther)
}

// rangeURL opens the range of an address, on that address.
func (s *Server) rangeURL(a netip.Addr) string {
	for _, e := range s.Settings.State().Ranges {
		if e.V.Prefix.Contains(a) {
			return rangesPath + "/" + url.PathEscape(e.ID) + "?q=" + url.QueryEscape(a.String())
		}
	}
	return addressesPath
}

func (s *Server) release(w http.ResponseWriter, r *http.Request) {
	a, err := settings.ParseAddress(r.PostFormValue("ip"))
	e, ok := s.Settings.State().Reservation(a)
	if err != nil || !ok {
		s.settingsRefused(w, r, "Cette adresse n'est plus réservée.", addressesPath)
		return
	}
	form := reservePath + "?ip=" + url.QueryEscape(a.String())
	if r.PostFormValue("confirm") == "" {
		s.settingsRefused(w, r, "Coche la case pour confirmer : l'adresse reste réservée.", form)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, viewerOf(r).Name(), "ip.release", a.String(), e.V.Label, func() error { return s.Settings.Release(ctx, a) }); err != nil {
		s.settingsRefused(w, r, s.settingError(err), form)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Adresse libérée dans Cairn."})
	http.Redirect(w, r, s.rangeURL(a), http.StatusSeeOther)
}

// --- search -------------------------------------------------------------------

// findAddresses lists what the address book knows of a search: the address
// itself when it is in a range, else the reservations with this text.
func (s *Server) findAddresses(ix *index, q string) []addressRow {
	if len(ix.inv.Ranges) == 0 || !ix.who.CanRead(store.PermNetwork) || strings.TrimSpace(q) == "" {
		return nil
	}
	b, t := s.addressBook(ix), parseTarget(q)
	edit := s.Settings != nil && ix.who.CanWrite(store.PermNetwork)
	if t.Prefix.IsValid() && t.Prefix.IsSingleIP() {
		if _, ok := b.RangeOf(t.Prefix.Addr()); !ok {
			return nil
		}
		return []addressRow{ix.addressRow(b.At(t.Prefix.Addr()), b, edit)}
	}
	var out []addressRow
	for _, res := range ix.inv.Reserved {
		row := ix.addressRow(b.At(res.Addr), b, edit)
		if t.Prefix.IsValid() && t.Prefix.Contains(res.Addr) || !t.Prefix.IsValid() && contains(row.haystack(ix.who.CanRead(store.PermCustomers)), strings.ToLower(t.Text)) {
			out = append(out, row)
		}
	}
	slices.SortFunc(out, func(x, y addressRow) int { return x.Addr.Compare(y.Addr) })
	return out[:min(len(out), 50)]
}
