package web

import (
	"cmp"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/growth"
	"github.com/kenyrb974/cairn/internal/store"
)

// Which services end, when and how; and what a price or a promotion would
// change. Both read, neither writes.

const (
	churnPath      = "/facturation/resiliations"
	simulationPath = "/facturation/simulation"
	maxStops       = 30
)

func (s *Server) churnRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+churnPath, s.space(store.PermCustomers, s.churn)) // amounts: finance only
	mux.HandleFunc("GET "+simulationPath, s.space(store.PermFinance, s.simulation))
}

type stopRow struct {
	Name, Customer, URL string
	Offer               string
	How                 string
	Month               time.Time
	Stayed              int
	Amount              finance.Cents
}

type offerChurn struct {
	Offer string // "" : unknown
	Live  int
	Stops int
	Lost  finance.Cents
}

func (o offerChurn) Pct() int { return pct(o.Stops, o.Live+o.Stops) }

type howRow struct {
	Label, Hint string
	Count, Pct  int
}

type churnData struct {
	Periods []option
	None    bool // no mark at all
	Alone   bool // nothing to compare yet
	Begins  bool
	First   time.Time
	Holes   bool
	Money   bool
	KPIs    []kpi
	Chart   barChart
	How     []howRow
	Bands   []bandRow
	Median  int
	Undated int
	Offers  []offerChurn
	Cohorts []growth.Cohort
	Ages    []int
	Stops   []stopRow
	More    int
}

// How a service ended, from what the billing system says of it today.
const (
	howCancelled = "Résilié"
	howExpired   = "Non renouvelé"
	howGone      = "Effacé de la facturation"
	howBack      = "Revenu depuis"
	howOther     = "Autre état"
)

var howHints = map[string]string{
	howCancelled: "arrêté dans la facturation, par toi ou par le client",
	howExpired:   "l'échéance est passée sans paiement",
	howGone:      "sa raison n'est plus connue",
	howBack:      "de nouveau actif ou suspendu",
	howOther:     "ni résilié, ni expiré dans la facturation",
}

func howEnded(sv *core.Service) string {
	switch {
	case sv == nil:
		return howGone
	case growth.Live(sv.Status):
		return howBack
	case sv.Status == core.StatusCancelled:
		return howCancelled
	case sv.Status == core.StatusExpired:
		return howExpired
	}
	return howOther
}

func (s *Server) churn(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	months, _ := strconv.Atoi(r.URL.Query().Get("months"))
	if months != 6 && months != 24 {
		months = 12
	}
	d := churnData{Periods: options(strconv.Itoa(months), "6", "6 derniers mois", "12", "12 derniers mois", "24", "24 derniers mois"),
		Money: viewerOf(r).CanRead(store.PermFinance), Ages: growth.CohortAges}
	show := func() {
		s.render(w, r, http.StatusOK, "churn", view{Title: "Résiliations", Nav: "churn", Snapshot: snap, Data: d})
	}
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
	o := growth.Options{Now: s.Now(), Loc: s.Loc, Months: months, Sources: growth.Sources(inv)}
	rep, c := growth.Build(marks, o), growth.BuildChurn(marks, o)
	if d.None = rep.Last == nil; d.None {
		show()
		return
	}

	// What each service was worth, and its offer. Without finance settings,
	// the product of the billing system stands for the offer.
	st, err := s.settings()
	if err != nil || st == nil {
		st = &finance.Settings{}
	}
	var entries []finance.Entry
	if ls, ok := s.ledgerStore(); ok && d.Money {
		if entries, err = ls.Entries(r.Context(), finance.EntryFilter{Kind: finance.Receipt}); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	subs, services := map[string]finance.Subscription{}, map[string]*core.Service{}
	for _, sub := range finance.Subscriptions(ix.inv, entries, st, s.today(), s.Loc) {
		subs[sub.Service] = sub
	}
	for i := range ix.inv.Services {
		services[ix.inv.Services[i].Ref.String()] = &ix.inv.Services[i]
	}
	offerOf := func(ref string) string {
		if sv := services[ref]; sv != nil {
			return cmp.Or(subs[ref].Offer, sv.Product)
		}
		return ""
	}

	byOffer := map[string]*offerChurn{}
	at := func(offer string) *offerChurn {
		if byOffer[offer] == nil {
			byOffer[offer] = &offerChurn{Offer: offer}
		}
		return byOffer[offer]
	}
	suspended := 0
	for ref, sv := range services {
		if growth.Live(sv.Status) {
			at(offerOf(ref)).Live++
		}
		if sv.Status == core.StatusSuspended {
			suspended++
		}
	}
	how, perMonth := map[string]int{}, map[time.Time]int64{}
	var lost finance.Cents
	known := 0
	for i, x := range c.Stops {
		sv := services[x.Ref()]
		row := stopRow{Month: x.Month, Stayed: x.Stayed, How: howEnded(sv), Offer: offerOf(x.Ref())}
		how[row.How]++
		perMonth[x.Month]++
		if sub := subs[x.Ref()]; sub.Basis == finance.BasisPaid {
			row.Amount = sub.Monthly()
		}
		group := at(row.Offer)
		if row.How != howBack {
			lost += row.Amount
			if row.Amount > 0 {
				known++
			}
			group.Lost += row.Amount
			group.Stops++
		}
		if i >= maxStops {
			d.More++
			continue
		}
		if sv != nil {
			row.Name, row.Customer, row.URL = firstNonEmpty(sv.Name, sv.Ref.ID), firstNonEmpty(subs[x.Ref()].Customer, sv.CustomerEmail), servicesPath+"/"+refURL(sv.Ref)
		}
		d.Stops = append(d.Stops, row)
	}
	for _, g := range byOffer {
		d.Offers = append(d.Offers, *g)
	}
	slices.SortFunc(d.Offers, func(a, b offerChurn) int {
		return cmp.Or(cmp.Compare(b.Stops, a.Stops), cmp.Compare(b.Live, a.Live), strings.Compare(a.Offer, b.Offer))
	})
	for _, label := range []string{howCancelled, howExpired, howGone, howOther, howBack} {
		if n := how[label]; n > 0 {
			d.How = append(d.How, howRow{label, howHints[label], n, pct(n, len(c.Stops))})
		}
	}
	for _, b := range c.Bands {
		d.Bands = append(d.Bands, bandRow{b.Label, b.Count, pct(b.Count, c.Dated)})
	}
	d.Median, d.Undated, d.Cohorts = c.Median, len(c.Stops)-c.Dated, c.Cohorts

	bars := series{Class: "bar-loss"}
	var slots []chartSlot
	d.Alone = true
	for _, m := range rep.Months {
		if m.Month.Before(rep.First) {
			continue
		}
		d.Alone = d.Alone && !m.Compared
		d.Holes = d.Holes || !m.Known
		slots = append(slots, chartSlot{Label: monthsFR[m.Month.Month()], Title: fmt.Sprintf("%s : arrêtés %d", monthLabel(m.Month), perMonth[m.Month])})
		bars.Values = append(bars.Values, perMonth[m.Month])
	}
	d.Chart = drawBars(slots, []series{bars}, func(v int64) string { return num(int(v)) })
	d.First, d.Begins = rep.First, rep.First.After(rep.Months[0].Month)

	rate := kpi{Label: "Part perdue par mois", Value: "—", Sub: "il faut deux mois relevés", Icon: "chart"}
	if loss, ok := rep.ServiceLoss(); ok {
		rate.Value, rate.Sub = rateLabel(loss), "des services, en moyenne"
	}
	stayed := kpi{Label: "Durée avant l'arrêt", Value: stayLabel(c.Median), Sub: "la moitié s'arrête plus tôt", Icon: "clock"}
	if c.Median < 0 {
		stayed.Sub = "date de départ inconnue"
	}
	d.KPIs = []kpi{{Label: "Services arrêtés", Value: num(len(c.Stops) - how[howBack]), Sub: "sur la période", Icon: "receipt"}, rate, stayed,
		{Label: "Suspendus en ce moment", Value: num(suspended), Sub: "souvent les prochains à partir", Icon: "alert", URL: servicesPath + "?status=suspended"}}
	if d.Money {
		k := kpi{Label: "Revenu perdu par mois", Value: "—", Sub: "aucun paiement connu pour ces services", Icon: "book"}
		if known > 0 {
			k.Value, k.Sub = lost.String(), fmt.Sprintf("d'après le dernier paiement connu de %d", known)
		}
		d.KPIs = append(d.KPIs, k)
	}
	show()
}

// --- simulation -----------------------------------------------------------------

type simulationData struct {
	Problem, Hint string
	Setup         bool
	NoOffer       bool
	Error         string
	Offers        []option
	Existing      bool
	V             map[string]string
	Facts         finance.OfferFacts
	Asked         bool // a change was typed
	Raise, Cut    bool
	Promo         bool
	PromoMonths   int
	O             finance.Outcome
	KPIs          []kpi
	Chart         trendChart
	Hints         map[string]string // placeholders: what was measured
	Counted       int               // active, paid services linked to the offer
	Nobody        bool              // no customer, now or later: nothing to add up
	Stay          int
}

func (s *Server) simulation(w http.ResponseWriter, r *http.Request) {
	inv, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	qv := r.URL.Query()
	d := simulationData{V: map[string]string{}, Hints: map[string]string{}}
	status := http.StatusOK
	show := func() {
		s.render(w, r, status, "simulation", view{Title: "Simulation", Nav: "simulation", Snapshot: snap, Data: d})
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
	offer := qv.Get("offre")
	if d.NoOffer = len(b.Settings.Offers) == 0; d.NoOffer {
		show()
		return
	}
	var ok bool
	if d.Facts, ok = finance.Facts(b.Settings, b.Subs, offer, today); !ok {
		offer = b.Settings.Offers[0].Name
		d.Facts, _ = finance.Facts(b.Settings, b.Subs, offer, today)
	}
	for _, o := range b.Settings.Offers {
		d.Offers = append(d.Offers, option{Value: o.Name, Label: o.Name, Selected: o.Name == offer})
	}

	bad := func(msg string) {
		if d.Error == "" {
			d.Error, status = msg, http.StatusBadRequest
		}
	}
	number := func(key string, limit, def float64) float64 {
		v := strings.TrimSpace(qv.Get(key))
		if d.V[key] = v; v == "" {
			return def
		}
		p, ok := parsePercent(v, limit)
		if !ok {
			bad("Essai refusé : un des nombres est illisible ou trop grand.")
			return def
		}
		return p
	}
	loss, _ := s.serviceLoss(r.Context(), inv)
	arrivals := recentArrivals(inv, b.Subs, offer, s.Now().In(s.Loc))
	d.Counted, d.Hints["clients"] = d.Facts.Customers, strconv.Itoa(d.Facts.Customers)
	d.Hints["perte"], d.Hints["arrivees"] = percentText(math.Round(loss*10)/10), percentText(math.Round(arrivals*10)/10)

	// The box only counts once the form was sent.
	d.Existing = qv.Get("offre") == "" || qv.Get("actuels") != ""
	if n := int(number("clients", 100000, float64(d.Facts.Customers))); d.V["clients"] != "" {
		d.Facts.Customers = n // typed: replaces the count
	}
	t := finance.Trial{Price: d.Facts.Price, Existing: d.Existing, Months: 12, Leaving: number("departs", 100, 0), Discount: number("remise", 100, 0), Loss: number("perte", 100, loss)}
	t.Arrivals = number("arrivees", 10000, arrivals)
	t.ArrivalsNew = number("arrivees_apres", 10000, t.Arrivals)
	t.PromoMonths = int(number("duree", 36, 1))
	t.Stay = int(number("reste", 240, 0))
	if t.Stay == 0 && t.Loss > 0 {
		t.Stay = int(math.Round(min(100/t.Loss, 60)))
	}
	d.Stay = t.Stay
	if v := strings.TrimSpace(qv.Get("prix")); v != "" {
		d.V["prix"] = v
		if c, err := finance.ParseEUR(v); err != nil || c <= 0 {
			bad("Essai refusé : écris un prix en euros, par exemple 9,99.")
		} else {
			t.Price = c
		}
	}
	priced := t.Price != d.Facts.Price
	if !priced {
		t.Existing = false // nothing changes for them
	}
	d.Promo, d.PromoMonths = t.Discount > 0 && t.PromoMonths > 0, t.PromoMonths
	d.Asked = d.Error == "" && d.Facts.Price > 0 && (priced || d.Promo)
	if d.Asked {
		d.O = finance.Simulate(b.Settings, d.Facts, t, today)
		d.Raise, d.Cut = t.Existing && d.O.KeepNew >= d.O.KeepNow, t.Existing && d.O.KeepNew < d.O.KeepNow
		s.fillSimulation(&d, t)
	}
	show()
}

func (s *Server) fillSimulation(d *simulationData, t finance.Trial) {
	o := d.O
	d.Nobody = o.TotalNow == 0 && o.TotalNew == 0
	gap := o.TotalNew - o.TotalNow
	sign, tone := "", "ok"
	if gap > 0 {
		sign = "+"
	} else if gap < 0 {
		tone = "bad"
	}
	d.KPIs = []kpi{
		{Label: "Un client te laisse", Value: o.KeepNew.String(), Sub: "par mois, contre " + o.KeepNow.String() + " aujourd'hui", Icon: "receipt"},
	}
	if !d.Nobody {
		d.KPIs = append(d.KPIs, kpi{Label: "Écart sur 12 mois", Value: sign + gap.String(), Sub: "avec les départs et arrivées indiqués", Tone: tone, Icon: "chart"})
	}
	if o.NetKnown {
		k := kpi{Label: "Une fois la machine payée", Value: o.NetNew.String(), Sub: "par client et par mois, au nouveau prix", Icon: "cpu"}
		if o.NetNew < 0 {
			k.Tone = "bad"
		}
		d.KPIs = append(d.KPIs, k)
	}
	points := make([]trendPoint, 0, len(o.Rows))
	for _, m := range o.Rows {
		points = append(points, trendPoint{Label: strconv.Itoa(m.Month), Title: fmt.Sprintf("Mois %d : sans rien changer %s, avec le changement %s", m.Month, m.Now, m.New),
			Values: []int64{int64(m.Now), int64(m.New)}})
	}
	d.Chart = drawTrend(points, []string{"a", "c"}, func(v int64) string { return shortEUR(finance.Cents(v)) })
}

// recentArrivals averages the services of an offer begun during the last
// three finished months, those that stopped since included.
func recentArrivals(inv *core.Inventory, subs []finance.Subscription, offer string, now time.Time) float64 {
	end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	from := end.AddDate(0, -3, 0)
	of := map[string]bool{}
	for _, sub := range subs {
		of[sub.Service] = sub.Offer == offer
	}
	n := 0
	for _, sv := range inv.Services {
		if of[sv.Ref.String()] && sv.Status != core.StatusPending && !sv.CreatedAt.Before(from) && sv.CreatedAt.Before(end) {
			n++
		}
	}
	return float64(n) / 3
}
