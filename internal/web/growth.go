package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/capacity"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/growth"
	"github.com/kenyrb974/cairn/internal/store"
)

// --- recording ----------------------------------------------------------------

const growthTick = 15 * time.Minute

// WatchGrowth keeps the mark of the month up to date until ctx ends, after
// having filled the past months the kept inventories still tell.
func (s *Server) WatchGrowth(ctx context.Context) {
	gs, ok := s.Store.(growth.Store)
	if !ok {
		return
	}
	caughtUp := false
	t := time.NewTicker(growthTick)
	defer t.Stop()
	for {
		caughtUp = s.recordGrowth(ctx, gs, !caughtUp) || caughtUp
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// recordGrowth reports whether everything was saved. A panic in it does
// not stop Cairn.
func (s *Server) recordGrowth(ctx context.Context, gs growth.Store, catchUp bool) (ok bool) {
	defer func() {
		if v := recover(); v != nil {
			ok = false
			s.Logf("croissance : erreur interne : %v\n%s", v, debug.Stack())
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var err error
	if h, has := s.Store.(store.InventoryHistory); catchUp && has {
		err = growth.CatchUp(ctx, gs, h, s.Now(), s.Loc)
		if rs, ok := s.Store.(capacity.Store); ok {
			err = errors.Join(err, capacity.CatchUp(ctx, rs, h, s.Now(), s.Loc))
		}
	}
	inv, _, lerr := s.loadInventory(ctx)
	if lerr == nil {
		lerr = growth.Record(ctx, gs, s.dated(inv), s.Loc)
		if rs, ok := s.Store.(capacity.Store); ok {
			lerr = errors.Join(lerr, capacity.Record(ctx, rs, inv, s.Loc))
		}
	}
	if err = errors.Join(err, lerr); err != nil && !errors.Is(err, context.Canceled) {
		s.Logf("croissance : relevé non enregistré : %v", err)
	}
	return err == nil
}

// dated gives a date to an inventory that holds typed entries only.
func (s *Server) dated(inv *core.Inventory) *core.Inventory {
	if !inv.CollectedAt.IsZero() {
		return inv
	}
	out := *inv
	out.CollectedAt = s.Now()
	return &out
}

// --- page -----------------------------------------------------------------------

type growthData struct {
	Periods    []option
	KPIs       []kpi
	Report     growth.Report
	Counted    []growth.Month // Report.Months, without those before the first mark
	Begins     bool           // the marks begin inside the period
	Alone      bool           // a single month is known: nothing to compare yet
	Holes      bool           // a month of the period was not read
	Undated    int            // customers whose start is unknown
	Chart      barChart
	Bands      []bandRow
	Departures []departureRow
	MoreLeft   int

	Money        bool // the account may see amounts
	Revenue      []revenueRow
	RevenueChart barChart
	BookFrom     time.Time // first receipt of the ledger
	BookBegins   bool      // it begins inside the period
}

type bandRow struct {
	Label string
	Count int
	Pct   int
}

type departureRow struct {
	Name, Sub, URL string
	Month          time.Time
	Stayed         int
}

type revenueRow struct {
	growth.Revenue
	Current bool
	Before  bool // before the first receipt
}

const maxDepartures = 20

func (s *Server) growth(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	months, _ := strconv.Atoi(r.URL.Query().Get("months"))
	if months != 6 && months != 24 {
		months = 12
	}
	d := growthData{
		Periods: options(strconv.Itoa(months), "6", "6 derniers mois", "12", "12 derniers mois", "24", "24 derniers mois"),
		Money:   viewerOf(r).CanRead(store.PermFinance),
	}
	page := view{Title: "Croissance", Nav: "growth", Snapshot: snap}

	var marks []growth.Mark
	if gs, ok := s.Store.(growth.Store); ok {
		var err error
		if marks, err = gs.GrowthMarks(r.Context()); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	inv := s.dated(ix.inv)
	marks = withFresh(marks, growth.Marks(inv, s.Loc))
	d.Report = growth.Build(marks, growth.Options{Now: s.Now(), Loc: s.Loc, Months: months, Sources: growth.Sources(inv)})
	s.fillGrowth(&d, ix)
	if d.Money {
		if ls, ok := s.ledgerStore(); ok {
			entries, err := ls.Entries(r.Context(), finance.EntryFilter{Kind: finance.Receipt})
			if err != nil {
				s.fail(w, r, err)
				return
			}
			fillRevenue(&d, growth.Revenues(entries, startsOf(marks, inv)))
		}
	}
	page.Data = d
	s.render(w, r, http.StatusOK, "growth", page)
}

// withFresh puts the reading on screen in place of the saved one, which
// may be a few minutes late.
func withFresh(marks, fresh []growth.Mark) []growth.Mark {
	out := slices.Clone(marks)
	for _, f := range fresh {
		i := slices.IndexFunc(out, func(m growth.Mark) bool { return m.Month == f.Month && m.Source == f.Source })
		if i < 0 {
			out = append(out, f)
		} else {
			out[i] = f
		}
	}
	return out
}

// startsOf tells when each service began, stopped ones included.
func startsOf(marks []growth.Mark, inv *core.Inventory) map[string]time.Time {
	out := map[string]time.Time{}
	for _, m := range marks {
		for _, sv := range m.Services {
			if !sv.Since.IsZero() {
				out[m.Source+":"+sv.ID] = sv.Since
			}
		}
	}
	for _, sv := range inv.Services {
		if !sv.CreatedAt.IsZero() {
			out[sv.Ref.String()] = sv.CreatedAt
		}
	}
	return out
}

func (s *Server) fillGrowth(d *growthData, ix *index) {
	rep := &d.Report
	if rep.Last == nil {
		return
	}
	d.Begins = rep.First.After(rep.Months[0].Month)
	d.Counted = rep.Months
	if d.Begins {
		d.Counted = rep.Months[slices.IndexFunc(rep.Months, func(m growth.Month) bool { return m.Month.Equal(rep.First) }):]
	}
	d.Alone = !slices.ContainsFunc(rep.Months, func(m growth.Month) bool { return m.Compared })
	last := rep.Last
	moved := func(compared bool, came, left int) string {
		if !compared {
			return "à la fin de " + monthLabel(last.Month)
		}
		return fmt.Sprintf("%s : +%d, −%d", monthLabel(last.Month), came, left)
	}
	d.KPIs = []kpi{
		{Label: "Clients", Value: num(last.Customers), Sub: moved(last.Compared, last.NewCustomers, last.LostCustomers), Icon: "users", URL: customersPath},
		{Label: "Services", Value: num(last.Services), Sub: moved(last.Compared, last.NewServices, last.LostServices), Icon: "receipt", URL: servicesPath},
	}
	kept := kpi{Label: "Clients restés", Value: "—", Sub: "il faut deux mois relevés", Icon: "check"}
	if k := rep.Kept; k.Base > 0 {
		kept.Value = strconv.Itoa(k.Pct()) + " %"
		kept.Sub = fmt.Sprintf("%s des %s clients de %s", num(k.Kept), num(k.Base), monthLabel(k.From))
	}
	age := kpi{Label: "Ancienneté", Value: "—", Sub: "date de départ inconnue", Icon: "clock"}
	if rep.Median >= 0 {
		age.Value, age.Sub = stayLabel(rep.Median), "la moitié des clients est là depuis plus longtemps"
	}
	d.KPIs = append(d.KPIs, kept, age)

	came, left := series{Class: "bar-result"}, series{Class: "bar-loss"}
	var slots []chartSlot
	for _, m := range d.Counted {
		for i, src := range m.Joined {
			if strings.HasPrefix(src, core.ManualSystem+":") {
				m.Joined[i] = core.ManualSystem // its instance name says nothing more
			}
		}
		d.Holes = d.Holes || !m.Known
		sl := chartSlot{Label: monthsFR[m.Month.Month()], Title: monthLabel(m.Month) + " : pas de comparaison"}
		if m.Compared {
			sl.Title = fmt.Sprintf("%s : arrivés %d, partis %d", monthLabel(m.Month), m.NewCustomers, m.LostCustomers)
		}
		slots = append(slots, sl)
		came.Values = append(came.Values, int64(m.NewCustomers))
		left.Values = append(left.Values, -int64(m.LostCustomers))
	}
	d.Chart = drawBars(slots, []series{came, left}, func(v int64) string { return num(int(max(v, -v))) })

	d.Undated = last.Customers - rep.Dated
	for _, b := range rep.Bands {
		row := bandRow{Label: b.Label, Count: b.Count}
		if rep.Dated > 0 {
			row.Pct = (100*b.Count + rep.Dated/2) / rep.Dated
		}
		d.Bands = append(d.Bands, row)
	}
	for i, dep := range rep.Departures {
		if i == maxDepartures {
			d.MoreLeft = len(rep.Departures) - i
			break
		}
		row := departureRow{Name: "#" + dep.ID, Sub: sourceLabel(dep.Source), Month: dep.Month, Stayed: dep.Stayed}
		c, ok := ix.customers[dep.Source+":"+dep.ID]
		if !ok {
			c, ok = ix.customers[dep.ID] // typed service of a customer from elsewhere
		}
		if ok {
			row.Name, row.Sub = firstNonEmpty(c.Name, c.Email, c.Ref.ID), c.Email
			row.URL = customersPath + "/" + refURL(c.Ref)
		} else if strings.HasPrefix(dep.ID, "mail-") || strings.HasPrefix(dep.ID, "service-") {
			row.Name = "" // our own identifier says nothing to anybody
		}
		d.Departures = append(d.Departures, row)
	}
}

func fillRevenue(d *growthData, byMonth map[time.Time]growth.Revenue) {
	for m := range byMonth {
		if d.BookFrom.IsZero() || m.Before(d.BookFrom) {
			d.BookFrom = m
		}
	}
	if d.BookFrom.IsZero() || len(d.Report.Months) == 0 {
		return
	}
	d.BookBegins = d.BookFrom.After(d.Report.Months[0].Month)
	renewed, first, other := series{Class: "bar-turnover"}, series{Class: "bar-first"}, series{Class: "bar-other"}
	var slots []chartSlot
	for _, m := range d.Report.Months {
		row := revenueRow{Revenue: byMonth[m.Month], Current: m.Current, Before: m.Month.Before(d.BookFrom)}
		row.Month = m.Month
		d.Revenue = append(d.Revenue, row)
		slots = append(slots, chartSlot{Label: monthsFR[m.Month.Month()],
			Title: fmt.Sprintf("%s : renouvellements %s, premiers paiements %s, autres %s", monthLabel(m.Month), row.Renewal, row.First, row.Other)})
		renewed.Values = append(renewed.Values, int64(row.Renewal))
		first.Values = append(first.Values, int64(row.First))
		other.Values = append(other.Values, int64(row.Other))
	}
	d.RevenueChart = drawBars(slots, []series{renewed, first, other}, func(v int64) string { return shortEUR(finance.Cents(v)) })

	// The current month is not over: the last full one is the figure.
	n := len(d.Revenue)
	full := d.Revenue[n-2]
	k := kpi{Label: "Revenu récurrent", Value: "—", Sub: "pas encore de mois complet", Icon: "refresh"}
	if !full.Before {
		k.Value, k.Sub = full.Renewal.String(), "renouvellements payés en "+monthLabel(full.Month)
	}
	d.KPIs = append(d.KPIs, k)
}

// stayLabel says a number of days as people do.
func stayLabel(days int) string {
	months := days * 12 / 365
	switch {
	case days < 0:
		return "—"
	case days < 2:
		return strconv.Itoa(days) + " jour"
	case days < 61:
		return strconv.Itoa(days) + " jours"
	case months < 24:
		return strconv.Itoa(months) + " mois"
	case months%12 == 0:
		return strconv.Itoa(months/12) + " ans"
	}
	return fmt.Sprintf("%d ans et %d mois", months/12, months%12)
}

// --- chart ------------------------------------------------------------------------

// barChart is a server-drawn SVG: one column per month, the positive
// values piled up from zero, the negative ones down from it.
type barChart struct {
	W, H, Left, Top, PlotH int
	ZeroY, LabelY          int
	Ticks                  []chartTick
	Slots                  []chartSlot
	Empty                  bool
}

type chartSlot struct {
	Label, Title string
	X, W, Mid    int
	Bars         []chartBar
}

type chartBar struct {
	Class      string
	X, Y, W, H int
}

type series struct {
	Class  string
	Values []int64
}

func drawBars(slots []chartSlot, list []series, label func(int64) string) barChart {
	c := barChart{W: 960, H: 240, Left: 64, Top: 12, Slots: slots}
	c.PlotH = c.H - c.Top - 32
	c.LabelY = c.H - 10
	var hi, lo int64
	for i := range slots {
		var up, down int64
		for _, s := range list {
			up += max(s.Values[i], 0)
			down += min(s.Values[i], 0)
		}
		hi, lo = max(hi, up), min(lo, down)
	}
	if hi == 0 && lo == 0 {
		c.Empty = true
		return c
	}
	step := niceStep(hi-lo, 4)
	top, bottom := ceilTo(hi, step), -ceilTo(-lo, step)
	y := func(v int64) int {
		return c.Top + int(float64(top-v)/float64(top-bottom)*float64(c.PlotH)+0.5)
	}
	c.ZeroY = y(0)
	for v := bottom; v <= top; v += step {
		c.Ticks = append(c.Ticks, chartTick{Y: y(v), Label: label(v)})
	}
	slotW := (c.W - c.Left) / len(slots)
	barW := min(28, slotW*6/10)
	for i := range slots {
		sl := &slots[i]
		sl.X, sl.W, sl.Mid = c.Left+i*slotW, slotW, c.Left+i*slotW+slotW/2
		var up, down int64
		for _, s := range list {
			v := s.Values[i]
			if v == 0 {
				continue
			}
			from := &up
			if v < 0 {
				from = &down
			}
			a, h := span2(y(*from), y(*from+v))
			if *from != 0 && v > 0 {
				h = max(h-2, 1) // a gap between two pieces of a pile
			} else if *from != 0 {
				a, h = a+2, max(h-2, 1)
			}
			*from += v
			sl.Bars = append(sl.Bars, chartBar{Class: s.Class, X: sl.Mid - barW/2, Y: a, W: barW, H: h})
		}
	}
	return c
}
