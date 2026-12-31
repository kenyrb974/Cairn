package web

import (
	"cmp"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/capacity"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
)

// What each machine earns, and when more of them will be needed.

const (
	machineProfitPath = "/facturation/machines"
	needsPath         = "/infra/besoins"
)

func (s *Server) needsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+machineProfitPath, s.space(store.PermFinance, s.machineResults))
	mux.HandleFunc("GET "+offerProfitPath, s.space(store.PermFinance, s.offerResults))
	mux.HandleFunc("GET "+needsPath, s.space(store.PermInfra, s.roomNeeds)) // amounts: finance only
	mux.HandleFunc("GET "+emptyingPath, s.space(store.PermInfra, s.emptying))
}

// --- profitability of each machine ----------------------------------------------

type profitRow struct {
	finance.MachineResult
	URL    string
	Linked bool // to a node of the inventory
	Known  bool // that node tells what is sold
	Memory gauge
	Full   finance.Cents // left each month if all its memory were sold like today
	CanSay bool          // Full means something
}

// Never: even full, it loses money.
func (m profitRow) Never() bool { return m.CanSay && m.Full < 0 }

type machineService struct {
	Name, Customer, URL, Offer string
	Suspended, Assumed         bool
	Amount                     finance.Cents
}

type machinesData struct {
	Problem, Hint string
	Setup         bool
	KPIs          []kpi
	Rows          []profitRow
	Losing        int
	Unlinked      int
	Assumed       int

	One      *profitRow
	Year     finance.MonthRow
	Chart    trendChart
	Services []machineService
}

// fullFrom: under this share sold, what a full machine would bring in is a
// guess.
const fullFromPct = 20

func (s *Server) profitRow(m finance.MachineResult, nodes map[string]core.Node) profitRow {
	row := profitRow{MachineResult: m, URL: machineProfitPath + "?machine=" + url.QueryEscape(m.Name)}
	n, ok := nodes[m.Inventory]
	if row.Linked = ok && m.Inventory != ""; !row.Linked || n.Resources == nil {
		return row
	}
	r := n.Resources
	row.Known, row.Memory = true, newGauge(r.MemorySold, r.MemoryLimit)
	if m.Services > 0 && m.Unpriced == 0 && r.Unlimited == 0 && row.Memory.Pct >= fullFromPct {
		fixed := m.Cost + m.General
		sold := max(float64(r.MemoryLimit)/float64(r.MemorySold), 1)
		row.Full, row.CanSay = finance.Cents(math.Round(float64(m.Net+fixed)*sold))-fixed, true
	}
	return row
}

func (s *Server) machineResults(w http.ResponseWriter, r *http.Request) {
	inv, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var d machinesData
	title := "Par machine"
	show := func() {
		s.render(w, r, http.StatusOK, "machines", view{Title: title, Nav: "machines", Snapshot: snap, Data: d})
	}
	b, err := s.loadBilling(r.Context(), inv)
	if err != nil {
		var ok bool
		if d.Problem, d.Hint, ok = financeProblem(err); !ok {
			s.fail(w, r, err)
			return
		}
		d.Setup = s.Settings != nil
		show()
		return
	}
	today := s.today()
	nodes := map[string]core.Node{}
	for _, n := range inv.Nodes {
		nodes[n.Ref.String()] = n
	}
	var income, cost, net finance.Cents
	machines := 0
	for _, m := range finance.Machines(b.Settings, b.Subs, today) {
		row := s.profitRow(m, nodes)
		d.Assumed += m.Assumed
		if m.Name != "" {
			machines++
			income, cost, net = income+m.Income, cost+m.Cost+m.General, net+m.Net
			if m.Net < 0 {
				d.Losing++
			}
			if !row.Linked {
				d.Unlinked++
			}
		}
		d.Rows = append(d.Rows, row)
	}

	if name := r.URL.Query().Get("machine"); name != "" {
		i := slices.IndexFunc(d.Rows, func(m profitRow) bool { return m.Name == name })
		if i < 0 {
			s.notFound(w, r)
			return
		}
		d.One, title = &d.Rows[i], name
		s.fillMachine(&d, b, today)
		show()
		return
	}
	tone := "ok"
	if net < 0 {
		tone = "bad"
	}
	d.KPIs = []kpi{
		{Label: "Elles rapportent", Value: income.String(), Sub: "par mois, d'après ce que paient les services actifs", Icon: "receipt"},
		{Label: "Elles coûtent", Value: cost.String(), Sub: "par mois, charges générales comprises", Icon: "cpu"},
		{Label: "Il te reste", Value: net.String(), Sub: "par mois, cotisations et frais payés", Icon: "chart", Tone: tone},
	}
	if machines > 0 {
		k := kpi{Label: "Machines qui perdent de l'argent", Value: num(d.Losing), Sub: fmt.Sprintf("sur %d", machines), Icon: "alert"}
		if d.Losing > 0 {
			k.Tone = "warn"
		}
		d.KPIs = append(d.KPIs, k)
	}
	show()
}

// fillMachine adds the last twelve months of one machine, and its services.
func (s *Server) fillMachine(d *machinesData, b *billingFacts, today finance.Date) {
	name := d.One.Name
	to := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	rep := finance.BuildReport(b.Entries, b.Settings, finance.Filter{From: to.AddDate(0, -11, 0), To: to, Node: name})
	d.Year = rep.Total
	var points []trendPoint
	for _, m := range rep.Rows {
		points = append(points, trendPoint{Label: monthsFR[m.Month.Month()], Values: []int64{int64(m.Turnover), int64(m.Result)},
			Title: fmt.Sprintf("%s : reçu %s, il reste %s", monthLabel(m.Month), m.Turnover, m.Result)})
	}
	d.Chart = drawTrend(points, []string{"a", "c"}, func(v int64) string { return shortEUR(finance.Cents(v)) })
	for _, sub := range b.Subs {
		on, assumed := b.Settings.OnMachine(sub)
		if on != name || sub.Status != core.StatusActive && sub.Status != core.StatusSuspended {
			continue
		}
		d.Services = append(d.Services, machineService{Name: cmp.Or(sub.Name, sub.Service), Customer: sub.Customer, URL: servicesPath + "/" + url.PathEscape(sub.Service), Offer: sub.Offer,
			Suspended: sub.Status == core.StatusSuspended, Assumed: assumed, Amount: sub.Monthly()})
	}
	slices.SortStableFunc(d.Services, func(a, b machineService) int {
		return cmp.Or(cmp.Compare(b.Amount, a.Amount), strings.Compare(a.Name, b.Name))
	})
}

func (s *Server) apiMachineResults(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if b := s.apiBilling(w, r); b != nil {
		pageOf(w, r, finance.Machines(b.Settings, b.Subs, s.today()))
	}
}

// --- hardware to come -------------------------------------------------------------

const (
	defaultReserve = 10 // percent kept free
	defaultDelay   = 14 // days to get a machine
)

type needRow struct {
	Node         core.Node
	Memory, Disk gauge
	MemoryPace   string
	DiskPace     string
	Known        bool
	FullAt       time.Time
	Now          bool // full already
}

type needsData struct {
	Error          string
	Months         []option
	Reserve, Delay string
	Models         []option
	None           bool // no node says what is sold
	Early          bool // not enough weeks yet
	Weeks          int
	KPIs           []kpi
	Chart          trendChart
	Rows           []needRow
	Period         int
	MemoryMissing  string
	DiskMissing    string
	Enough         bool
	Count          int
	Model          string
	ModelSize      string
	Cost           finance.Cents
	Closed         bool
	Unknown        bool
	Loads          []loadRow
}

// loadRow is a machine whose measures say it will reach a limit.
type loadRow struct {
	Name, URL, What string
	Now, Limit      string
	At              time.Time
}

// paceLabel prints MiB a week as "+3 Go".
func paceLabel(n capacity.Need) string {
	if !n.Known {
		return "—"
	}
	v := int64(math.Round(n.Pace))
	switch text := gb(max(v, -v)); {
	case text == "0" || text == "0,0":
		return "0 Go"
	case v < 0:
		return "−" + text + " Go"
	default:
		return "+" + text + " Go"
	}
}

func (s *Server) roomNeeds(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	qv, now := r.URL.Query(), s.Now()
	d := needsData{Period: 6, Reserve: qv.Get("reserve"), Delay: qv.Get("delai")}
	status := http.StatusOK
	show := func() {
		s.render(w, r, status, "needs", view{Title: "Besoins à venir", Nav: "needs", Snapshot: snap, Data: d})
	}
	if m, _ := strconv.Atoi(qv.Get("months")); m == 3 || m == 12 {
		d.Period = m
	}
	d.Months = options(strconv.Itoa(d.Period), "3", "3 mois", "6", "6 mois", "12", "12 mois")
	whole := func(v string, limit, def int) int {
		if v = strings.TrimSpace(v); v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > limit {
			d.Error, status = "Écris des nombres entiers : une réserve de 0 à 50 %, un délai de 0 à 365 jours.", http.StatusBadRequest
			return def
		}
		return n
	}
	reserve, delay := whole(d.Reserve, 50, defaultReserve), whole(d.Delay, 365, defaultDelay)
	d.Reserve, d.Delay = cmp.Or(d.Reserve, strconv.Itoa(defaultReserve)), cmp.Or(d.Delay, strconv.Itoa(defaultDelay))

	// The nodes as they are, dated now: an old inventory still tells today.
	var cur []capacity.Mark
	var open []core.Node
	closed := map[string]bool{}
	for _, m := range capacity.Marks(s.dated(ix.inv), s.Loc) {
		m.Week = capacity.WeekOf(now, s.Loc)
		cur = append(cur, m)
	}
	for _, n := range ix.inv.Nodes {
		switch {
		case n.Resources == nil:
			d.Unknown = d.Unknown || ix.kinds[n.Ref.Instance] == core.KindPanel
		case n.Maintenance:
			closed[n.Ref.String()], d.Closed = true, true
		case n.Resources.MemoryLimit > 0:
			open = append(open, n)
		}
	}
	d.Loads = s.loadsToCome(r)
	if d.None = len(cur) == 0; d.None {
		show()
		return
	}
	var marks []capacity.Mark
	if rs, ok := s.Store.(capacity.Store); ok {
		var err error
		if marks, err = rs.RoomMarks(r.Context(), capacity.WeekOf(now.AddDate(0, 0, -7*capacity.Weeks), s.Loc)); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	all, nodes := capacity.Plan(marks, cur, closed, float64(reserve), now)
	d.Weeks, d.Early = all.Weeks, !all.Memory.Known

	for _, n := range ix.inv.Nodes {
		if n.Resources == nil {
			continue
		}
		f, res := nodes[n.Ref.String()], n.Resources
		full := f.FullAt()
		d.Rows = append(d.Rows, needRow{Node: n, Memory: newGauge(res.MemorySold, res.MemoryLimit), Disk: newGauge(res.DiskSold, res.DiskLimit),
			MemoryPace: paceLabel(f.Memory), DiskPace: paceLabel(f.Disk), Known: f.Memory.Known, FullAt: full, Now: !full.IsZero() && !full.After(now)})
	}
	slices.SortStableFunc(d.Rows, func(a, b needRow) int { // the first full on top, those never full last
		if a.FullAt.IsZero() != b.FullAt.IsZero() {
			if a.FullAt.IsZero() {
				return 1
			}
			return -1
		}
		return cmp.Or(a.FullAt.Compare(b.FullAt), cmp.Compare(b.Memory.Pct, a.Memory.Pct), strings.Compare(a.Node.Name, b.Node.Name))
	})

	full, order := kpi{Label: "Plus de place", Value: "—", Sub: "pas assez de semaines relevées", Icon: "clock"}, kpi{Label: "Commander avant le", Value: "—", Icon: "alert"}
	switch at := all.FullAt(); {
	case d.Early:
	case at.IsZero():
		full.Sub = "pas avant deux ans, à ce rythme"
	case !at.After(now):
		full.Value, full.Sub, full.Tone = "Déjà", "la réserve est entamée", "bad"
		order.Value, order.Sub, order.Tone = "Maintenant", "la place est à sa limite", "bad"
	default:
		full.Value, full.Sub = s.fmtTime(at, "02/01/2006"), "à ce rythme, réserve gardée"
		by := at.AddDate(0, 0, -delay)
		order.Value, order.Sub = s.fmtTime(by, "02/01/2006"), fmt.Sprintf("pour une machine prête en %d jours", delay)
		if !by.After(now) {
			order.Value, order.Tone = "Maintenant", "bad"
		} else if by.Before(now.AddDate(0, 1, 0)) {
			order.Tone = "warn"
		}
	}
	d.KPIs = []kpi{full, order,
		{Label: "Mémoire libre", Value: gb(all.Memory.Free()) + " Go", Sub: fmt.Sprintf("vendu par semaine : %s", paceLabel(all.Memory)), Icon: "cpu"},
		{Label: "Disque libre", Value: gb(all.Disk.Free()) + " Go", Sub: fmt.Sprintf("vendu par semaine : %s", paceLabel(all.Disk)), Icon: "archive"},
	}

	if !d.Early {
		weeks := float64(d.Period) * 365.25 / 12 / 7
		mem, disk := all.Memory.Missing(weeks, float64(reserve)), all.Disk.Missing(weeks, float64(reserve))
		d.MemoryMissing, d.DiskMissing, d.Enough = gb(mem), gb(disk), mem == 0 && disk == 0
		s.machineModel(&d, r, open, qv.Get("modele"), mem, disk)
	}
	var points []trendPoint
	for _, h := range all.History {
		points = append(points, trendPoint{Label: h.Monday.Format("02/01"), Values: []int64{h.Memory, h.MemoryLimit},
			Title: fmt.Sprintf("Semaine du %s : %s Go vendus sur %s", h.Monday.Format("02/01"), gb(h.Memory), gb(h.MemoryLimit))})
	}
	for i := range points { // a label out of four is enough
		if len(points) > 13 && (len(points)-1-i)%4 != 0 {
			points[i].Label = ""
		}
	}
	d.Chart = drawTrend(points, []string{"a", "c"}, func(v int64) string { return gb(v) + " Go" })
	show()
}

// loadsToCome repeats what the measures foresee: a node can be short of
// processor long before it is sold out. The forecasts are those of the
// Performances pages.
func (s *Server) loadsToCome(r *http.Request) []loadRow {
	watch := s.usageWatcher()
	ms, ok := s.Store.(metrics.Store)
	if watch == nil || !ok {
		return nil
	}
	s.usageWarnings(r) // brings the forecasts up to date
	list, err := ms.UsageNow(r.Context(), s.Now().Add(-metrics.KeepRecent))
	if err != nil {
		s.Logf("web: needs: %v", err)
		return nil
	}
	labels := map[string]string{metrics.CPUFull: "Processeur", metrics.MemoryFull: "Mémoire", metrics.DiskFull: "Disque"}
	var out []loadRow
	for _, x := range list {
		if x.Kind == core.UsageServer {
			continue // sold to one customer: a larger offer, not a machine
		}
		for _, f := range watch.Forecasts(x.Ref.String()) {
			out = append(out, loadRow{Name: cmp.Or(x.Name, x.Ref.ID), URL: performancePath + "/" + refURL(x.Ref), What: labels[f.What],
				Now: pctText(f.Now), Limit: pctText(float64(f.Limit)), At: f.At})
		}
	}
	slices.SortStableFunc(out, func(a, b loadRow) int { return a.At.Compare(b.At) })
	return out
}

// machineModel counts the machines to add, like one of those already there.
func (s *Server) machineModel(d *needsData, r *http.Request, open []core.Node, asked string, mem, disk int64) {
	if len(open) == 0 {
		return
	}
	slices.SortStableFunc(open, func(a, b core.Node) int { return cmp.Compare(b.Resources.MemoryLimit, a.Resources.MemoryLimit) })
	i := max(0, slices.IndexFunc(open, func(n core.Node) bool { return n.Ref.String() == asked }))
	for j, n := range open {
		d.Models = append(d.Models, option{Value: n.Ref.String(), Label: cmp.Or(n.Name, n.FQDN, n.Ref.ID), Selected: i == j})
	}
	n := open[i]
	d.Model, d.ModelSize = d.Models[i].Label, gb(n.Resources.MemoryLimit)+" Go / "+gb(n.Resources.DiskLimit)+" Go"
	count := math.Ceil(float64(mem) / float64(n.Resources.MemoryLimit))
	if n.Resources.DiskLimit > 0 {
		count = max(count, math.Ceil(float64(disk)/float64(n.Resources.DiskLimit)))
	}
	d.Count = int(count)
	if !viewerOf(r).CanRead(store.PermFinance) {
		return
	}
	if st, err := s.settings(); err == nil && st != nil {
		for _, c := range st.Nodes {
			if c.Inventory == n.Ref.String() && (c.Until.IsZero() || !c.Until.Before(s.today().Time)) {
				d.Cost = c.Monthly() * finance.Cents(d.Count)
			}
		}
	}
}
