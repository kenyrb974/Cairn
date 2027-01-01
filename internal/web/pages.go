package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

const pageSize = 50

// load reads the inventory and builds the index; it renders the error page
// itself and returns nil on failure.
func (s *Server) load(w http.ResponseWriter, r *http.Request) (*index, snapshotInfo) {
	inv, info, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return nil, info
	}
	ix := s.indexOf(inv)
	ix.who = viewerOf(r)
	ix.explain = s.canExplain(ix.who)
	return ix, info
}

// --- dashboard -------------------------------------------------------------

type kpi struct {
	Label, Value, Sub, Tone, Icon, URL string
}

type capacityRow struct {
	Node    core.Node
	Servers int
	Pct     int
	Tone    string
}

type dashboardData struct {
	KPIs      []kpi
	Severity  []sevCount
	Findings  []findingRow
	Sources   []core.SourceInfo
	Capacity  []capacityRow
	Audit     []auditRow
	Finance   *financeSummary
	Dues      *duesSummary
	HasLedger bool
	Widgets   []extensionWidget
}

type sevCount struct {
	Severity drift.Severity
	Count    int
}

type financeSummary struct {
	Month      time.Time
	Turnover   finance.Cents
	BreakEven  finance.Cents
	Progress   int
	YearResult finance.Cents
	YearTurn   finance.Cents
	Ceiling    finance.Cents
	CeilingPct int
	Error      string
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	inv := ix.inv
	d := dashboardData{Sources: inv.Sources}

	active, suspended := 0, 0
	for _, sv := range inv.Services {
		switch sv.Status {
		case core.StatusActive:
			active++
		case core.StatusSuspended:
			suspended++
		}
	}
	srvSusp := 0
	for _, sv := range inv.Servers {
		if sv.Suspended {
			srvSusp++
		}
	}
	high := ix.drift.Counts[drift.High]
	alertTone, alertSub := "ok", "aucune anomalie critique"
	if high > 0 {
		alertTone, alertSub = "bad", num(high)+" critique"+plural(high)
	} else if len(ix.drift.Findings) > 0 {
		alertTone, alertSub = "warn", "à vérifier"
	} else if snap.Errors > 0 {
		alertTone, alertSub = "warn", "lecture incomplète"
	}
	who := viewerOf(r)
	if who.CanRead(store.PermCustomers) {
		d.KPIs = append(d.KPIs,
			kpi{Label: "Clients", Value: num(len(inv.Customers)), Sub: "toutes facturations", Icon: "users", URL: "/facturation/clients"},
			kpi{Label: "Services actifs", Value: num(active), Sub: num(suspended) + " suspendu" + plural(suspended) + " · " + num(len(inv.Services)) + " au total", Icon: "receipt", URL: "/facturation/services?status=active"})
		if n, err := s.waitingHandovers(r.Context()); err != nil {
			s.Logf("web: cessions : %v", err)
		} else if n > 0 {
			d.KPIs = append(d.KPIs, kpi{Label: "Cessions de services", Value: num(n), Sub: "à faire", Tone: "warn", Icon: "arrow", URL: handoversPath})
		}
	}
	if who.CanRead(store.PermTickets) {
		if k, ok := s.ticketKPI(r); ok {
			d.KPIs = append(d.KPIs, k)
		}
	}
	if who.CanRead(store.PermInfra) {
		if list, err := s.waitingRequests(r.Context(), inv); err != nil {
			s.Logf("web: demandes des clients : %v", err)
		} else if len(list) > 0 {
			d.KPIs = append(d.KPIs, kpi{Label: "Demandes de clients", Value: num(len(list)), Sub: "serveurs à importer", Tone: "warn", Icon: "arrow", URL: transfersPath})
		}
		d.KPIs = append(d.KPIs, kpi{Label: "Serveurs", Value: num(len(inv.Servers)), Sub: num(srvSusp) + " suspendu" + plural(srvSusp), Icon: "server", URL: "/infra/serveurs"})
	}
	if who.CanRead(store.PermIssues) {
		d.KPIs = append(d.KPIs, kpi{Label: "Anomalies", Value: num(len(ix.drift.Findings)), Sub: alertSub, Tone: alertTone, Icon: "alert", URL: "/anomalies"})
	}
	for _, sev := range []drift.Severity{drift.High, drift.Medium, drift.Low, drift.Info} {
		d.Severity = append(d.Severity, sevCount{sev, ix.drift.Counts[sev]})
	}
	rows := ix.findingRows(ix.drift.Findings)
	if len(rows) > 6 {
		rows = rows[:6]
	}
	d.Findings = rows

	perNode := map[string]int{}
	for _, sv := range inv.Servers {
		if n := ix.nodeOf(sv); n != nil {
			perNode[n.Ref.String()]++
		}
	}
	for _, n := range inv.Nodes {
		if n.AllocationsTotal == 0 && ix.kinds[n.Ref.Instance] != core.KindPanel {
			continue
		}
		p := pct(n.AllocationsUsed, n.AllocationsTotal)
		d.Capacity = append(d.Capacity, capacityRow{Node: n, Servers: perNode[n.Ref.String()], Pct: p, Tone: capacityTone(p)})
	}
	sort.SliceStable(d.Capacity, func(i, j int) bool { return d.Capacity[i].Pct > d.Capacity[j].Pct })
	if len(d.Capacity) > 6 {
		d.Capacity = d.Capacity[:6]
	}

	if who.CanRead(store.PermAudit) {
		if events, err := s.Store.ListAudit(r.Context(), store.AuditFilter{Limit: 6}); err == nil {
			d.Audit = s.auditRows(r.Context(), who, ix, events)
		} else {
			s.Logf("web: audit: %v", err)
		}
	}
	if who.CanRead(store.PermFinance) {
		d.Finance, d.HasLedger = s.financeSummary(r)
		d.Dues = s.duesSummary(r.Context())
	}

	d.Widgets = s.widgets(r, extension.OnDashboard, "")
	s.render(w, r, http.StatusOK, "dashboard", view{Title: "Tableau de bord", Nav: "dashboard", Snapshot: snap, Data: d})
}

func capacityTone(p int) string {
	switch {
	case p >= 90:
		return "bad"
	case p >= 75:
		return "warn"
	}
	return "ok"
}

func (s *Server) financeSummary(r *http.Request) (*financeSummary, bool) {
	ls, ok := s.ledgerStore()
	if !ok {
		return nil, false
	}
	settings, err := s.settings()
	if err != nil {
		return &financeSummary{Error: err.Error()}, true
	}
	if settings == nil {
		return nil, true
	}
	entries, err := ls.Entries(r.Context(), finance.EntryFilter{})
	if err != nil {
		s.Logf("web: ledger: %v", err)
		return &financeSummary{Error: "livre de recettes illisible"}, true
	}
	now := s.Now().In(s.Loc)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	rep := finance.BuildReport(entries, settings, finance.Filter{From: time.Date(now.Year(), 1, 1, 0, 0, 0, 0, time.UTC), To: month})
	sum := &financeSummary{Month: month, YearResult: rep.Total.Result, YearTurn: rep.Total.Turnover, Ceiling: settings.MicroCeiling}
	if n := len(rep.Rows); n > 0 {
		cur := rep.Rows[n-1]
		sum.Turnover, sum.BreakEven = cur.Turnover, cur.BreakEven
		sum.Progress = pctCents(cur.Turnover, cur.BreakEven)
	}
	sum.CeilingPct = pctCents(sum.YearTurn, sum.Ceiling)
	return sum, true
}

// duesSummary is what is late or next, on both sides.
type duesSummary struct {
	Late      finance.Cents
	LateCount int
	Next      *finance.Due
	Owed      finance.Cents // late customer invoices
	Debtors   int
}

func (s *Server) duesSummary(ctx context.Context) *duesSummary {
	set, err := s.loadDues(ctx)
	if err != nil {
		if !errors.Is(err, errNoBillStore) {
			s.Logf("web: dues: %v", err)
		}
		return nil
	}
	sum := &duesSummary{}
	for _, d := range set.Dues {
		switch {
		case d.Kind == finance.Receipt || !d.Open():
		case d.Late():
			sum.Late += d.Remaining
			sum.LateCount++
		case sum.Next == nil && !d.Running:
			sum.Next = &d
		}
	}
	bs, _ := s.billStore()
	recv, err := bs.Receivables(ctx)
	if err != nil {
		s.Logf("web: receivables: %v", err)
	}
	for _, p := range finance.BuildDebtors(recv, set.Dues, set.Entries, s.today()) {
		if p.Late > 0 {
			sum.Owed += p.Late
			sum.Debtors++
		}
	}
	return sum
}

func pctCents(part, total finance.Cents) int {
	if total <= 0 {
		return 0
	}
	p := int(int64(part) * 100 / int64(total))
	return max(0, min(p, 100))
}

func num(n int) string { return groupDigits(strconv.Itoa(n)) }

func plural(n int) string {
	if n > 1 {
		return "s"
	}
	return ""
}

// --- customers ------------------------------------------------------------

type customerRow struct {
	core.Customer
	Services int
	Active   int
	Servers  int
	Issues   int
	Worst    drift.Severity
}

type customersData struct {
	Handovers bool // the customers may give their services away
	Rows      []customerRow
	Pager     pager
	Q         string
	Sources   []option
}

func (ix *index) customerServices(c core.Customer) []core.Service {
	var out []core.Service
	key := emailKey(c.Ref, c.Email)
	for _, s := range ix.inv.Services {
		if s.CustomerRef == c.Ref.String() || s.CustomerRef == "" && c.Email != "" && emailKey(s.Ref, s.CustomerEmail) == key {
			out = append(out, s)
		}
	}
	return out
}

func (ix *index) customerRow(c core.Customer) customerRow {
	row := customerRow{Customer: c}
	var fs []drift.Finding
	for _, s := range ix.customerServices(c) {
		row.Services++
		if s.Status == core.StatusActive {
			row.Active++
		}
		if _, ok := ix.linkSvc[s.Ref.String()]; ok {
			row.Servers++
		}
		fs = append(fs, ix.findings[s.Ref.String()]...)
	}
	row.Issues, row.Worst = len(fs), worst(fs)
	return row
}

func (s *Server) customers(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	src := r.URL.Query().Get("source")
	all := ix.findCustomers(r.URL.Query())
	p, lo, hi := paginate(r, len(all), pageSize)
	d := customersData{Pager: p, Q: r.URL.Query().Get("q"), Sources: ix.sourceOptions(src, core.KindBilling, core.KindManual)}
	for _, c := range all[lo:hi] {
		d.Rows = append(d.Rows, ix.customerRow(c))
	}
	if ts, ok := s.portalStore(); ok {
		set, err := ts.PortalSettings(r.Context())
		if err != nil {
			s.Logf("web: portal: %v", err)
		}
		d.Handovers = set.Handovers
	}
	s.render(w, r, http.StatusOK, "customers", view{Title: "Clients", Nav: "customers", Snapshot: snap, Data: d})
}

type customerData struct {
	Row      customerRow
	Services []serviceRow
	Machines []machineRow // rented for this customer
	Findings []findingRow
	Receipts []finance.Entry
	Paid     finance.Cents
	More     int    // receipts not shown
	BookURL  string // the receipts book filtered on this customer
	Hosts    []hostRow
	Portal   *portalCard
	Tickets  *customerTickets
}

func (s *Server) customer(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	c, ok := ix.customers[r.PathValue("ref")]
	if !ok {
		s.notFound(w, r)
		return
	}
	d := customerData{Row: ix.customerRow(c), Machines: ix.machines(s.today(), func(m core.Node) bool { return m.Machine.CustomerRef == c.Ref.String() })}
	var fs []drift.Finding
	refs := map[string]bool{}
	for _, sv := range ix.customerServices(c) {
		d.Services = append(d.Services, ix.serviceRow(sv))
		fs = append(fs, ix.findings[sv.Ref.String()]...)
		refs[sv.Ref.String()] = true
	}
	d.Findings = ix.findingRows(fs)
	d.Tickets = s.ticketsOf(r, ix, c)
	d.Hosts = s.hostsWhere(r, ix, func(h hostRow) bool { return h.Service != nil && refs[h.Service.String()] })
	d.Receipts, d.Paid = s.receiptsFor(r, refs)
	d.Receipts, d.More = cut(d.Receipts, recentReceipts)
	d.BookURL = "/facturation/livre?q=" + url.QueryEscape(firstNonEmpty(c.Name, c.Email))
	var err error
	if d.Portal, err = s.portalCard(r.Context(), c); err != nil {
		s.fail(w, r, err)
		return
	}
	title := firstNonEmpty(c.Name, c.Email, c.Ref.String())
	s.render(w, r, http.StatusOK, "customer", view{Title: title, Nav: "customers", Snapshot: snap,
		Crumbs: []crumb{{"Clients", "/facturation/clients"}}, Blocks: s.widgets(r, extension.OnCustomer, c.Ref.String()), Data: d})
}

const recentReceipts = 12

func cut(e []finance.Entry, n int) ([]finance.Entry, int) {
	if len(e) <= n {
		return e, 0
	}
	return e[:n], len(e) - n
}

// receiptsFor returns the receipts that paid one of the services, for
// the accounts that may see money.
func (s *Server) receiptsFor(r *http.Request, services map[string]bool) ([]finance.Entry, finance.Cents) {
	ls, ok := s.ledgerStore()
	if !ok || len(services) == 0 || !viewerOf(r).CanRead(store.PermFinance) {
		return nil, 0
	}
	entries, err := ls.Entries(r.Context(), finance.EntryFilter{Kind: finance.Receipt})
	if err != nil {
		s.Logf("web: ledger: %v", err)
		return nil, 0
	}
	var out []finance.Entry
	var total finance.Cents
	for _, e := range entries {
		for _, ref := range e.Services {
			if services[ref] {
				out = append(out, e)
				total += e.Amount
				break
			}
		}
	}
	finance.SortBook(out)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i] // newest first
	}
	return out, total
}

// --- services -------------------------------------------------------------

type servicesData struct {
	Rows     []serviceRow
	Pager    pager
	Q        string
	Statuses []option
	Links    []option
	Sources  []option
}

func (s *Server) services(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	qv := r.URL.Query()
	status, link, src := qv.Get("status"), qv.Get("link"), qv.Get("source")
	rows := ix.findServices(qv)
	p, lo, hi := paginate(r, len(rows), pageSize)
	d := servicesData{Rows: rows[lo:hi], Pager: p, Q: qv.Get("q"),
		Statuses: options(status, "", "Tous les statuts", "active", "Actif", "suspended", "Suspendu", "pending", "En attente", "expired", "Expiré", "cancelled", "Résilié"),
		Links:    options(link, "", "Tous les liens", "safe", "Lien fiable", "probable", "Lien probable", "none", "Sans serveur", "issues", "Avec anomalie"),
		Sources:  ix.sourceOptions(src, core.KindBilling, core.KindManual),
	}
	s.render(w, r, http.StatusOK, "services", view{Title: "Services", Nav: "services", Snapshot: snap, Data: d})
}

type serviceData struct {
	Row      serviceRow
	Servers  []option // to link it by hand, administrators only
	Findings []findingRow
	Audit    []auditRow
	Receipts []finance.Entry
	Paid     finance.Cents
	More     int
	BookURL  string
	Hosts    []hostRow
}

func (s *Server) service(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	sv, ok := ix.services[r.PathValue("ref")]
	if !ok {
		s.notFound(w, r)
		return
	}
	d := serviceData{Row: ix.serviceRow(sv), Findings: ix.findingRows(ix.findings[sv.Ref.String()])}
	d.Servers = s.linkOptions(ix, sv)
	d.Audit = s.auditFor(r, ix, sv.Ref.String())
	d.Hosts = s.hostsWhere(r, ix, func(h hostRow) bool { return h.Service != nil && *h.Service == sv.Ref })
	d.Receipts, d.Paid = s.receiptsFor(r, map[string]bool{sv.Ref.String(): true})
	d.Receipts, d.More = cut(d.Receipts, recentReceipts)
	if c := d.Row.Customer; c != nil {
		d.BookURL = "/facturation/livre?q=" + url.QueryEscape(firstNonEmpty(c.Name, c.Email))
	}
	crumbs := []crumb{{"Services", "/facturation/services"}}
	s.render(w, r, http.StatusOK, "service", view{Title: firstNonEmpty(sv.Name, sv.Product, sv.Ref.ID), Nav: "services", Snapshot: snap, Crumbs: crumbs, Blocks: s.widgets(r, extension.OnService, sv.Ref.String()), Data: d})
}

func (s *Server) auditFor(r *http.Request, ix *index, target string) []auditRow {
	events, err := s.Store.ListAudit(r.Context(), store.AuditFilter{Target: target, Limit: 50})
	if err != nil {
		s.Logf("web: audit: %v", err)
	}
	return s.auditRows(r.Context(), viewerOf(r), ix, events)
}

// --- servers --------------------------------------------------------------

type serversData struct {
	Rows    []serverRow
	Pager   pager
	Q       string
	States  []option
	Sources []option
	Nodes   []option
}

func (s *Server) servers(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	qv := r.URL.Query()
	state, src, node := qv.Get("state"), qv.Get("source"), qv.Get("node")
	rows := ix.findServers(qv)
	p, lo, hi := paginate(r, len(rows), pageSize)
	nodes := []option{{Value: "", Label: "Tous les nodes", Selected: node == ""}}
	for _, n := range ix.inv.Nodes {
		if ix.kinds[n.Ref.Instance] == core.KindPanel {
			nodes = append(nodes, option{Value: n.Ref.String(), Label: firstNonEmpty(n.Name, n.FQDN) + " · " + n.Ref.Instance, Selected: node == n.Ref.String()})
		}
	}
	d := serversData{Rows: rows[lo:hi], Pager: p, Q: qv.Get("q"),
		States:  options(state, "", "Tous les états", "running", "En service", "suspended", "Suspendu", "own", "Interne ou de test"),
		Sources: ix.sourceOptions(src, core.KindPanel),
		Nodes:   nodes,
	}
	s.render(w, r, http.StatusOK, "servers", view{Title: "Serveurs des clients", Nav: "servers", Snapshot: snap, Data: d})
}

type serverData struct {
	Measured    bool // its performance page exists
	Row         serverRow
	Customer    *core.Customer
	CustomerURL string
	Findings    []findingRow
	Audit       []auditRow
	VM          *core.VM
	Hosts       []hostRow
	Own         ownForm
}

func (s *Server) server(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	sv, ok := ix.servers[r.PathValue("ref")]
	if !ok {
		s.notFound(w, r)
		return
	}
	d := serverData{Row: ix.serverRow(sv), Findings: ix.findingRows(ix.findings[sv.Ref.String()])}
	if d.Row.Service != nil {
		if d.Customer = ix.customerOf(*d.Row.Service); d.Customer != nil {
			d.CustomerURL = ix.link(store.PermCustomers, "/facturation/clients/"+refURL(d.Customer.Ref))
		}
	}
	d.Measured, d.Own = s.measured(r, sv.Ref), s.ownForm(ix, sv)
	d.Audit = s.auditFor(r, ix, sv.Ref.String())
	d.Hosts = s.hostsWhere(r, ix, func(h hostRow) bool { return h.Server != nil && *h.Server == sv.Ref })
	s.render(w, r, http.StatusOK, "server", view{Title: firstNonEmpty(sv.Name, sv.Ref.ID), Nav: "servers", Snapshot: snap,
		Crumbs: []crumb{{"Serveurs des clients", "/infra/serveurs"}}, Blocks: s.widgets(r, extension.OnServer, sv.Ref.String()), Data: d})
}

// --- infrastructure -------------------------------------------------------

type panelNodeRow struct {
	capacityRow
	Cost     *finance.NodeCost
	Issues   int
	Worst    drift.Severity
	Findings []findingRow
}

type infraData struct {
	PanelNodes []panelNodeRow
	Machines   []machineRow // typed in the console
	HostNodes  []core.Node
	VMs        []core.VM
	Pager      pager
	VMStates   []option
	VMHosts    []option
	Q          string
	Unmatched  []finance.NodeCost // finance nodes not in the inventory (Plesk, cPanel...)
	SettingsOK bool
}

func (s *Server) infrastructure(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	d := infraData{}
	settings, err := s.settings()
	if err != nil {
		s.Logf("web: finance settings: %v", err)
	}
	costs := map[string]finance.NodeCost{}
	if settings != nil {
		d.SettingsOK = true
		for _, n := range settings.Nodes {
			if n.Inventory != "" {
				costs[n.Inventory] = n
			}
		}
	}
	perNode := map[string]int{}
	for _, sv := range ix.inv.Servers {
		if n := ix.nodeOf(sv); n != nil {
			perNode[n.Ref.String()]++
		}
	}
	matched := map[string]bool{}
	for _, n := range ix.inv.Nodes {
		if ix.kinds[n.Ref.Instance] == core.KindHypervisor {
			d.HostNodes = append(d.HostNodes, n)
			continue
		}
		if n.Ref.Manual() {
			continue
		}
		p := pct(n.AllocationsUsed, n.AllocationsTotal)
		row := panelNodeRow{capacityRow: capacityRow{Node: n, Servers: perNode[n.Ref.String()], Pct: p, Tone: capacityTone(p)}}
		if c, ok := costs[n.Ref.String()]; ok {
			if viewerOf(r).CanRead(store.PermFinance) {
				row.Cost = &c
			}
			matched[c.Name] = true
		}
		fs := ix.findings[n.Ref.String()]
		row.Issues, row.Worst, row.Findings = len(fs), worst(fs), ix.findingRows(fs)
		d.PanelNodes = append(d.PanelNodes, row)
	}
	d.Machines = ix.machines(s.today(), nil)
	for i, m := range d.Machines {
		if c, ok := costs[m.Ref.String()]; ok {
			if viewerOf(r).CanRead(store.PermFinance) {
				d.Machines[i].Cost = c.Monthly()
			}
			matched[c.Name] = true
		}
	}
	if settings != nil {
		for _, n := range settings.Nodes {
			if !matched[n.Name] {
				d.Unmatched = append(d.Unmatched, n)
			}
		}
	}

	qv := r.URL.Query()
	state, host := qv.Get("state"), qv.Get("host")
	vms := ix.findVMs(qv)
	hosts := map[string]bool{}
	for _, vm := range ix.inv.VMs {
		hosts[vm.NodeName] = true
	}
	p, lo, hi := paginate(r, len(vms), pageSize)
	d.VMs, d.Pager, d.Q = vms[lo:hi], p, qv.Get("q")
	d.VMStates = options(state, "", "Toutes", "running", "En marche", "stopped", "Arrêtées", "template", "Modèles")
	d.VMHosts = []option{{Value: "", Label: "Tous les hôtes", Selected: host == ""}}
	names := make([]string, 0, len(hosts))
	for h := range hosts {
		names = append(names, h)
	}
	sort.Strings(names)
	for _, h := range names {
		d.VMHosts = append(d.VMHosts, option{Value: h, Label: h, Selected: h == host})
	}
	s.render(w, r, http.StatusOK, "infrastructure", view{Title: "Machines", Nav: "infrastructure", Snapshot: snap, Data: d})
}

// --- anomalies ------------------------------------------------------------

type ruleRow struct {
	Code     string
	Severity drift.Severity
	Text     string
	Count    int
	Skipped  string
	Runbooks []store.Runbook // that answer it
}

type anomaliesData struct {
	Rows       []findingRow
	Pager      pager
	Severity   []sevCount
	Rules      []ruleRow
	Sev        []option
	Codes      []option
	Q          string
	TotalCount int
	Runbooks   []store.Runbook // for the rule chosen
	NewRunbook string          // where to write one for it
}

func (s *Server) anomalies(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	qv := r.URL.Query()
	sev, code := qv.Get("severity"), qv.Get("code")
	perCode := map[string]int{}
	for _, f := range ix.drift.Findings {
		perCode[f.Code]++
	}
	fs := ix.findFindings(qv)
	rows := ix.findingRows(fs)
	p, lo, hi := paginate(r, len(rows), pageSize)
	d := anomaliesData{Rows: rows[lo:hi], Pager: p, Q: qv.Get("q"), TotalCount: len(ix.drift.Findings)}
	for _, sv := range []drift.Severity{drift.High, drift.Medium, drift.Low, drift.Info} {
		d.Severity = append(d.Severity, sevCount{sv, ix.drift.Counts[sv]})
	}
	skipped := map[string]string{}
	for _, sk := range ix.drift.NotEvaluated {
		skipped[sk.Code] = sk.Reason
	}
	codes := []option{{Value: "", Label: "Toutes les règles", Selected: code == ""}}
	answers, err := s.runbooksByRule(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Runbooks = answers[code]
	if ruleTextFR[code] != "" && s.runbookStore() != nil && viewerOf(r).CanWrite(store.PermRunbooks) {
		d.NewRunbook = runbooksPath + "/nouvelle?code=" + code
	}
	for _, rule := range drift.Rules {
		d.Rules = append(d.Rules, ruleRow{Runbooks: answers[rule.Code], Code: rule.Code, Severity: rule.Severity, Text: ruleTextFR[rule.Code], Count: perCode[rule.Code], Skipped: skipped[rule.Code]})
		codes = append(codes, option{Value: rule.Code, Label: rule.Code + " · " + ruleTextFR[rule.Code], Selected: rule.Code == code})
	}
	d.Codes = codes
	d.Sev = options(sev, "", "Toutes gravités", "high", "Critique", "medium", "Moyenne", "low", "Faible", "info", "Info")
	s.render(w, r, http.StatusOK, "anomalies", view{Title: "Anomalies", Nav: "anomalies", Snapshot: snap, Data: d})
}

// ruleTextFR translates drift.Rules for the console.
var ruleTextFR = map[string]string{
	"D01": "Service actif en facturation, serveur suspendu dans le panel",
	"D02": "Service suspendu, expiré ou résilié, serveur toujours actif",
	"D03": "Serveur du panel sans service de facturation",
	"D04": "Service actif sans serveur dans le panel",
	"D05": "IP du service absente des allocations du serveur lié",
	"D07": "Enregistrement DNS vers une IP de vos plages qu'aucun serveur n'utilise",
	"D08": "Lien seulement probable (même propriétaire et nom), inutilisable pour une action",
	"D09": "external_id du serveur et server_id du service désignent des serveurs différents",
	"D10": "Node du panel hébergé sur une VM ou un conteneur Proxmox arrêté",
	"D11": "VM, conteneur ou serveur sans bonne sauvegarde assez récente",
	"D12": "Dernière sauvegarde d'une VM, d'un conteneur ou d'un serveur en échec",
	"D13": "Source de sauvegarde sans sauvegarde assez récente",
	"D14": "Deux serveurs, services ou machines sur la même adresse",
	"D15": "Adresse réservée, utilisée par autre chose que prévu",
	"D16": "Disque d'un hôte qui s'annonce en panne",
	"D17": "SSD d'un hôte usé à 90 % ou plus",
}

// RuleText is the French text of an anomaly's code, "" when unknown.
func RuleText(code string) string { return ruleTextFR[code] }

// --- audit ----------------------------------------------------------------

type auditData struct {
	Rows   []auditRow
	Pager  pager
	Actor  string
	Target string
	Until  string // a day
	Steps  []option
	Older  string // where the log goes on, when it is longer than one reading
	Kept   bool   // MongoDB refuses to change it
}

// auditRead is how many events the page reads at once.
const auditRead = 1000

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	inv, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	qv := r.URL.Query()
	step := qv.Get("step")
	f := store.AuditFilter{Actor: strings.TrimSpace(qv.Get("actor")), Target: strings.TrimSpace(qv.Get("target")), Step: store.AuditStep(step), Limit: auditRead + 1}
	d := auditData{Actor: f.Actor, Target: f.Target, Kept: s.Account != nil && s.Account.AppendOnly,
		Steps: options(step, "", "Toutes les étapes", "intent", "Intention", "done", "Réussie", "failed", "Échec", "unknown", "Résultat inconnu")}
	if t, err := time.Parse(time.RFC3339Nano, qv.Get("until")); err == nil { // the "older" link
		f.Until, d.Until = t, t.In(s.Loc).Format(time.DateOnly)
	} else if day, err := time.ParseInLocation(time.DateOnly, qv.Get("until"), s.Loc); err == nil {
		f.Until, d.Until = day.AddDate(0, 0, 1).Add(-time.Millisecond), day.Format(time.DateOnly)
	}
	events, err := s.Store.ListAudit(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(events) > auditRead {
		// Goes on at the first event not shown. Others of the same instant
		// may be shown twice, none is missing.
		next := *r.URL
		q := next.Query()
		q.Del("page")
		next.RawQuery = q.Encode()
		d.Older = withQuery(&next, "until", events[auditRead].Time.UTC().Format(time.RFC3339Nano))
		events = events[:auditRead]
	}
	p, lo, hi := paginate(r, len(events), 100)
	var ix *index
	if inv != nil {
		ix = s.indexOf(inv)
		ix.who = viewerOf(r)
	}
	d.Rows, d.Pager = s.auditRows(r.Context(), viewerOf(r), ix, events[lo:hi]), p
	for i := range d.Rows {
		d.Rows[i].ActorURL = "/systeme/journal?actor=" + url.QueryEscape(d.Rows[i].Actor)
	}
	s.render(w, r, http.StatusOK, "audit", view{Title: "Historique des actions", Nav: "audit", Snapshot: snap, Data: d})
}

// --- sources --------------------------------------------------------------

type sourcesData struct {
	Stats  []core.SourceStats
	Kinds  map[string]core.Kind
	Errors []core.CollectError
	Links  [2]int
	Kept   map[string]time.Time
}

func (s *Server) sources(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	st := core.ComputeStats(ix.inv)
	d := sourcesData{Stats: st.Sources, Kinds: ix.kinds, Errors: ix.inv.Errors, Links: [2]int{st.LinksSafe, st.LinksProbable}, Kept: map[string]time.Time{}}
	for _, src := range snap.Kept {
		d.Kept[src.Name] = src.KeptAt
	}
	s.render(w, r, http.StatusOK, "sources", view{Title: "Systèmes connectés", Nav: "sources", Snapshot: snap, Data: d})
}

// --- API documentation ------------------------------------------------------

type apiDocsData struct {
	Routes []apiRoute
	Base   string
}

func (s *Server) apiDocs(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	s.render(w, r, http.StatusOK, "apidocs", view{Title: "Documentation de l'API", Nav: "api", Snapshot: snap, Crumbs: []crumb{{"Jetons d'API", "/systeme/jetons"}},
		Data: apiDocsData{Routes: s.apiRoutes(), Base: scheme + "://" + r.Host + mountOf(r)}})
}
