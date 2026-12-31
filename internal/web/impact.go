package web

import (
	"encoding/csv"
	"net/http"
	"sort"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
)

// The node page answers "this machine is down (or will be): who is hit?".
// It lists the customers and their emails for the operator to use; Cairn
// contacts nobody.

type impactRow struct {
	serverRow
	Name  string // customer, from billing
	Email string // billing email, else the owner in the panel
	URL   string // customer page, "" when the viewer cannot open it
	Typed bool   // a service or a machine typed in the console, not a panel server
}

type impactData struct {
	Node   core.Node
	VM     *core.VM // set for a VM or a container: Node then only names it
	Host   bool     // a hypervisor or a VM: hits the panel nodes running on it
	Nodes  []core.Node
	KPIs   []kpi
	Rows   []impactRow
	Emails string
	CSV    string

	Servers, Customers int // in service

	// The rest is filled for the page only.
	Above     []depend
	Under     []depend
	Watch     []metrics.Warning
	Measured  bool
	Restart   bool // it is a VPS, that this account may restart
	Incidents []noticeRow
	Hosts     []hostRow // names that lead to it, or to a server on it
	HostTotal int
	Backups   []coverageRow
	Checked   int // machines and servers whose backups are followed
}

func (ix *index) impact(n core.Node) impactData {
	d := impactData{Node: n, CSV: "/infra/nodes/" + refURL(n.Ref) + "/clients.csv"}
	if v, ok := ix.vm(n.Ref); ok {
		d.VM = &v
	}
	if ix.kinds[n.Ref.Instance] == core.KindHypervisor {
		d.Host = true
		for _, pn := range ix.inv.Nodes {
			if ix.kinds[pn.Ref.Instance] != core.KindPanel {
				continue
			}
			if vm, ok := core.NodeVM(pn, ix.inv.VMs); ok && (vm.Ref == n.Ref || d.VM == nil && vm.Ref.Instance == n.Ref.Instance && vm.NodeName == n.Name) {
				d.Nodes = append(d.Nodes, pn)
			}
		}
	} else {
		d.Nodes = []core.Node{n}
	}
	hit := map[string]bool{}
	for _, pn := range d.Nodes {
		hit[pn.Ref.String()] = true
	}

	emails := map[string]bool{}
	running, suspended, unbilled := 0, 0, 0
	for _, srv := range ix.inv.Servers {
		row := impactRow{serverRow: ix.serverRow(srv), Email: srv.OwnerEmail}
		if row.Node == nil || !hit[row.Node.Ref.String()] {
			continue
		}
		if sv := row.Service; sv != nil {
			row.Email = firstNonEmpty(sv.CustomerEmail, srv.OwnerEmail)
			if c := ix.customerOf(*sv); c != nil {
				row.Name, row.URL = c.Name, ix.link(store.PermCustomers, "/facturation/clients/"+refURL(c.Ref))
			}
		}
		row.Email = strings.TrimSpace(row.Email)
		d.Rows = append(d.Rows, row)
		if srv.Suspended { // already off for its customer
			suspended++
			continue
		}
		running++
		if row.Service == nil {
			unbilled++
		}
		if row.Email != "" {
			emails[strings.ToLower(row.Email)] = true
		}
	}
	for _, row := range ix.typedOn(n, d.Nodes) {
		d.Rows = append(d.Rows, row)
		running++
		if row.Email != "" {
			emails[strings.ToLower(row.Email)] = true
		}
	}
	sort.SliceStable(d.Rows, func(i, j int) bool {
		a, b := d.Rows[i], d.Rows[j]
		if a.Suspended != b.Suspended {
			return b.Suspended
		}
		if a.Email != b.Email {
			return a.Email < b.Email
		}
		return a.Server.Name < b.Server.Name
	})
	list := make([]string, 0, len(emails))
	for e := range emails {
		list = append(list, e)
	}
	sort.Strings(list)
	d.Emails = strings.Join(list, ", ")
	d.Servers, d.Customers = running, len(list)

	tone := ""
	if len(list) > 0 {
		tone = "warn"
	}
	sub := "dont " + num(unbilled) + " non reliés à la facturation"
	if suspended > 0 {
		sub = num(suspended) + " déjà suspendu(s), non compté(s)"
	}
	d.KPIs = []kpi{
		{Label: "Clients touchés", Value: num(len(list)), Sub: "avec au moins un serveur en service", Icon: "users", Tone: tone},
		{Label: "Serveurs arrêtés", Value: num(running), Sub: sub, Icon: "server"},
	}
	return d
}

func (s *Server) nodeFor(w http.ResponseWriter, r *http.Request) (*index, snapshotInfo, core.Node, bool) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return nil, snap, core.Node{}, false
	}
	n, ok := ix.machine(r.PathValue("ref"))
	if !ok {
		s.notFound(w, r)
	}
	return ix, snap, n, ok
}

func (s *Server) nodeImpact(w http.ResponseWriter, r *http.Request) {
	ix, snap, n, ok := s.nodeFor(w, r)
	if !ok {
		return
	}
	s.render(w, r, http.StatusOK, "node", view{Title: firstNonEmpty(n.Name, n.FQDN, n.Ref.ID), Nav: "infrastructure", Snapshot: snap,
		Crumbs: []crumb{{"Machines", "/infra/nodes"}}, Data: s.machineData(r, ix, n)})
}

func (s *Server) nodeImpactCSV(w http.ResponseWriter, r *http.Request) {
	ix, _, n, ok := s.nodeFor(w, r)
	if !ok {
		return
	}
	s.impactCSV(w, r, ix.impact(n).Rows)
}

func (s *Server) impactCSV(w http.ResponseWriter, r *http.Request, rows []impactRow) {
	csvHeaders(w, "cairn-clients-touches.csv")
	if r.Method == http.MethodHead {
		return
	}
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	cw.Write([]string{"client", "email", "serveur", "ip", "node", "service", "statut_service", "suspendu"})
	for _, row := range rows {
		service, status, suspended := "", "", "non"
		if row.Service != nil {
			service, status = firstNonEmpty(row.Service.Name, row.Service.Product, row.Service.Ref.ID), string(row.Service.Status)
		}
		if row.Suspended {
			suspended = "oui"
		}
		line := []string{row.Name, row.Email, row.Server.Name, joinIPs(row.IPs), firstNonEmpty(row.Node.Name, row.Node.FQDN), service, status, suspended}
		for i, v := range line {
			line[i] = csvCell(v)
		}
		cw.Write(line)
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		s.Logf("web: csv: %v", err)
	}
}

// csvCell stops a spreadsheet from running a customer or server name such
// as "=HYPERLINK(...)" as a formula.
func csvCell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}
