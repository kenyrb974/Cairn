package finance

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Kinds of a Movement.
const (
	MoveRenewal  = "renewal"  // a service that renews
	MoveInvoice  = "invoice"  // an invoice already sent, or a payment expected
	MoveCharge   = "charge"   // machine or recurring charge of the settings
	MoveBill     = "bill"     // a bill entered in Cairn
	MovePurchase = "purchase" // usual purchases, on average
	MoveLevy     = "levy"     // contributions and taxes
)

const (
	doubtfulAfter = 60 // days late: such an invoice is no longer counted on
	lateDelay     = 30 // days left to a late payer
)

// Movement is money expected on a day. Amount is negative when it goes out.
type Movement struct {
	Date   Date   `json:"date"`
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Amount Cents  `json:"amount"`
	Fee    Cents  `json:"fee,omitempty"`  // payment fees taken from it
	Late   bool   `json:"late,omitempty"` // it should have been paid already
}

// ForecastMonth sums the movements of a month; the outgoing ones are positive.
type ForecastMonth struct {
	Month     time.Time `json:"month"`
	Renewals  Cents     `json:"renewals"`
	Invoices  Cents     `json:"invoices"`
	Fees      Cents     `json:"fees"`
	Charges   Cents     `json:"charges"`
	Bills     Cents     `json:"bills"`
	Purchases Cents     `json:"purchases"`
	Levies    Cents     `json:"levies"`
	End       Cents     `json:"end"`      // on the accounts at the end of the month
	Cautious  Cents     `json:"cautious"` // same, in the cautious scenario
}

func (m ForecastMonth) In() Cents { return m.Renewals + m.Invoices }

// Fixed and Bought group what goes out, for a table that fits a screen.
func (m ForecastMonth) Fixed() Cents  { return m.Charges + m.Fees }
func (m ForecastMonth) Bought() Cents { return m.Bills + m.Purchases }

func (m ForecastMonth) Out() Cents { return m.Fees + m.Charges + m.Bills + m.Purchases + m.Levies }

// LowPoint is the day with the least money.
type LowPoint struct {
	Date    Date  `json:"date"`
	Balance Cents `json:"balance"`
}

type Forecast struct {
	Start       Cents           `json:"start"` // today
	Months      []ForecastMonth `json:"months"`
	Movements   []Movement      `json:"movements"` // everything renewed, oldest first
	Low         LowPoint        `json:"low"`
	CautiousLow LowPoint        `json:"cautious_low"`
	Loss        float64         `json:"loss_pct"` // share of the services lost each month, cautious scenario

	Doubtful      Cents `json:"doubtful"`       // invoices too late to be counted on
	Unpriced      int   `json:"unpriced"`       // active services whose price nobody knows
	LevyUnknown   bool  `json:"levy_unknown"`   // the CFE could not be estimated
	LevyScheduled bool  `json:"levy_scheduled"` // false: contributions are spread monthly, for want of settings
}

// ForecastInput is everything the forecast reads.
type ForecastInput struct {
	Settings    *Settings
	Entries     []Entry
	Bills       []Bill
	Skips       []Skip
	Receivables []Receivables
	Subs        []Subscription
	Today       Date
	Months      int     // full months after the current one
	Start       Cents   // on the accounts today
	Loss        float64 // percent of the services lost each month
}

// charge is a monthly cost of the settings.
type charge struct {
	name         string
	monthly      Cents
	since, until Date
}

// monthlyCharges leaves out the part that repeating bills already follow:
// their dates are the real ones.
func monthlyCharges(s *Settings, bills []Bill) []charge {
	followed := map[string]Cents{}
	for _, b := range bills {
		if step := repeatMonths[b.Repeat]; b.Planned != "" && step > 0 && b.ClosedOn == nil {
			followed[b.Planned] += b.Amount / Cents(step)
		}
	}
	var out []charge
	add := func(c charge) {
		if c.monthly -= followed[c.name]; c.monthly > 0 {
			out = append(out, c)
		}
	}
	for _, n := range s.Nodes {
		add(charge{n.Name, n.Monthly(), n.Since, n.Until})
	}
	for _, r := range s.Recurring {
		add(charge{r.Name, r.Monthly, r.Since, r.Until})
	}
	return out
}

// CashToday brings the balance typed in the settings to today: the ledger
// since that day, and the charges of the settings nobody writes in it, which
// are taken as paid on the first of the month.
func CashToday(s *Settings, bills []Bill, entries []Entry, today Date) (Cents, bool) {
	if s == nil || s.Cash == nil {
		return 0, false
	}
	on := s.Cash.On
	total := s.Cash.Balance
	recorded := map[string]Cents{} // charge + month; payments of repeating bills apart
	for _, e := range LiveEntries(entries) {
		if e.Planned != "" && !strings.Contains(e.Bill, "@") {
			recorded[e.Planned+" "+e.Date.Format("2006-01")] += e.Amount
		}
		if !e.Date.After(on.Time) || e.Date.After(today.Time) {
			continue
		}
		if e.Kind == Receipt {
			total += e.Amount - e.Amount.MulPct(s.VariableCostPct)
		} else {
			total -= e.Amount
		}
	}
	for _, c := range monthlyCharges(s, bills) {
		for m := monthOf(on.Time).AddDate(0, 1, 0); !m.After(today.Time); m = m.AddDate(0, 1, 0) {
			if active(c.since, c.until, m) {
				total -= max(0, c.monthly-recorded[c.name+" "+m.Format("2006-01")])
			}
		}
	}
	return total, true
}

// openInvoices lists the invoices of the last readings that the ledger does
// not know as paid.
func openInvoices(recv []Receivables, entries []Entry) []OpenInvoice {
	paid := map[[2]string]bool{}
	for _, e := range entries {
		if e.Kind == Receipt && e.ExternalID != "" {
			paid[[2]string{e.Source, e.ExternalID}] = true
		}
	}
	var out []OpenInvoice
	for _, r := range recv {
		for _, i := range r.Invoices {
			if i.Amount > 0 && !foreign(i.Currency) && !paid[[2]string{i.Source, i.ExternalID}] {
				out = append(out, i)
			}
		}
	}
	return out
}

// BuildForecast follows the accounts day by day until the end of the last
// month. It counts no new customer. The cautious scenario loses some services
// every month and gets nothing from late payers.
func BuildForecast(in ForecastInput) Forecast {
	f := Forecast{Start: in.Start, Loss: in.Loss, LevyScheduled: in.Settings.Dues != nil && in.Settings.Dues.Contributions != ""}
	for _, s := range in.Subs {
		if s.Status == core.StatusActive && s.Amount == 0 {
			f.Unpriced++
		}
	}
	for _, i := range openInvoices(in.Receivables, in.Entries) {
		if !i.Due.IsZero() && daysBetween(i.Due, in.Today) > doubtfulAfter {
			f.Doubtful += i.Amount
		}
	}
	first := monthOf(in.Today.Time)
	f.Months = make([]ForecastMonth, in.Months+1)
	for i := range f.Months {
		f.Months[i].Month = first.AddDate(0, i, 0)
	}
	f.Movements, f.LevyUnknown = in.movements(false)
	cautious, _ := in.movements(true)

	run := func(list []Movement, ends func(i int, balance Cents)) LowPoint {
		balance, k := in.Start, 0
		low := LowPoint{in.Today, balance}
		for i := range f.Months {
			for ; k < len(list) && list[k].Date.Before(first.AddDate(0, i+1, 0)); k++ {
				if balance += list[k].Amount - list[k].Fee; balance < low.Balance {
					low = LowPoint{list[k].Date, balance}
				}
			}
			ends(i, balance)
		}
		return low
	}
	f.Low = run(f.Movements, func(i int, b Cents) { f.Months[i].End = b })
	f.CautiousLow = run(cautious, func(i int, b Cents) { f.Months[i].Cautious = b })
	for _, m := range f.Movements {
		row := &f.Months[(m.Date.Year()-first.Year())*12+int(m.Date.Month()-first.Month())]
		row.Fees += m.Fee
		switch m.Kind {
		case MoveRenewal:
			row.Renewals += m.Amount
		case MoveInvoice:
			row.Invoices += m.Amount
		case MoveCharge:
			row.Charges -= m.Amount
		case MoveBill:
			row.Bills -= m.Amount
		case MovePurchase:
			row.Purchases -= m.Amount
		case MoveLevy:
			row.Levies -= m.Amount
		}
	}
	return f
}

func (in ForecastInput) movements(cautious bool) (out []Movement, levyUnknown bool) {
	s, today := in.Settings, in.Today
	first := monthOf(today.Time)
	end := Date{first.AddDate(0, in.Months+1, -1)}
	add := func(m Movement) {
		if m.Amount != 0 && !m.Date.After(end.Time) {
			out = append(out, m)
		}
	}
	receive := func(m Movement) {
		m.Fee = m.Amount.MulPct(s.VariableCostPct)
		add(m)
	}
	// late gives the day a payment is hoped for; false: do not count on it.
	late := func(due Date) (Date, bool, bool) {
		hoped := Date{today.AddDate(0, 0, lateDelay)}
		if due.IsZero() {
			return hoped, false, true
		}
		if d := daysBetween(due, today); d > 0 {
			return hoped, true, !cautious && d <= doubtfulAfter
		}
		return due, false, true
	}

	invoiced := map[string]bool{}
	for _, i := range openInvoices(in.Receivables, in.Entries) {
		for _, sv := range i.Services {
			invoiced[sv] = true
		}
		if on, isLate, ok := late(i.Due); ok {
			receive(Movement{Date: on, Kind: MoveInvoice, Label: i.Party, Amount: i.Amount, Late: isLate})
		}
	}
	for _, sub := range in.Subs {
		if sub.Status != core.StatusActive || sub.Amount <= 0 {
			continue
		}
		// next is counted from the first deadline, so that the 31st comes back.
		from, step := sub.Due, max(sub.Cycle, 1)
		if from.IsZero() {
			from = today
			if !sub.LastPaid.IsZero() {
				from = sub.LastPaid
			}
			from = addMonths(from, step)
		}
		n := 0
		if invoiced[sub.Service] {
			n++ // that deadline is the open invoice
		}
		for ; ; n++ {
			on := addMonths(from, n*step)
			if on.After(end.Time) {
				break
			}
			if on.Before(today.Time) {
				continue
			}
			amount := sub.Amount
			if cautious {
				amount = Cents(math.Round(float64(amount) * math.Pow(1-in.Loss/100, float64(daysBetween(today, on))/daysPerMonth)))
			}
			receive(Movement{Date: on, Kind: MoveRenewal, Label: cmp.Or(sub.Name, sub.Service), Amount: amount})
		}
	}

	for _, c := range monthlyCharges(s, in.Bills) {
		for m := first.AddDate(0, 1, 0); !m.After(end.Time); m = m.AddDate(0, 1, 0) {
			if active(c.since, c.until, m) {
				add(Movement{Date: Date{m}, Kind: MoveCharge, Label: c.name, Amount: -c.monthly})
			}
		}
	}
	if usual, spent := usualPurchases(in.Entries, today); usual > 0 {
		for m := first; !m.After(end.Time); m = m.AddDate(0, 1, 0) {
			on, amount := Date{m.AddDate(0, 0, 14)}, usual
			if m.Equal(first) {
				amount = max(0, usual-spent)
				on = Date{maxTime(on.Time, today.Time)}
			}
			add(Movement{Date: on, Kind: MovePurchase, Amount: -amount})
		}
	}

	// Contributions follow the turnover, the expected one included.
	book := slices.Clone(in.Entries)
	for _, d := range buildDues(in.Bills, in.Skips, nil, in.Entries, today, end.Time, today) {
		if !d.Open() {
			continue
		}
		if d.Kind == Receipt {
			if on, isLate, ok := late(d.Date); ok {
				add(Movement{Date: on, Kind: MoveInvoice, Label: d.Party, Amount: d.Remaining, Late: isLate})
			}
			continue
		}
		if d.Planned != "" && d.Repeat == "" {
			continue // counted with the monthly charges
		}
		kind := MoveBill
		if d.Kind == Levy {
			kind = MoveLevy
		}
		add(Movement{Date: Date{maxTime(d.Date.Time, today.Time)}, Kind: kind, Label: d.Party, Amount: -d.Remaining, Late: d.Late()})
	}
	for _, m := range out {
		if m.Amount > 0 {
			book = append(book, Entry{Kind: Receipt, Date: m.Date, Amount: m.Amount})
		}
	}
	rules := *s
	if rules.Dues == nil {
		rules.Dues = &DuesSettings{Since: Date{first}, CFE: true}
	}
	if rules.Dues.Contributions == "" {
		dues := *rules.Dues
		dues.Contributions, dues.Since = Monthly, Date{maxTime(dues.Since.Time, first)}
		rules.Dues = &dues
	}
	for _, d := range buildDues(nil, in.Skips, &rules, book, today, end.Time, end) {
		if !d.Open() || d.Date.After(end.Time) {
			continue
		}
		levyUnknown = levyUnknown || d.Unknown
		add(Movement{Date: Date{maxTime(d.Date.Time, today.Time)}, Kind: MoveLevy, Label: d.Label, Amount: -d.Remaining, Late: d.Late()})
	}
	// The same day, what goes out comes first.
	slices.SortStableFunc(out, func(a, b Movement) int {
		return cmp.Or(a.Date.Compare(b.Date.Time), cmp.Compare(a.Amount, b.Amount), cmp.Compare(a.Label, b.Label))
	})
	return out, levyUnknown
}

// usualPurchases averages the purchases nobody announced (neither a bill nor
// a charge of the settings) over the last three finished months, or fewer
// when the ledger is younger. spent is the same for the current month.
func usualPurchases(entries []Entry, today Date) (usual, spent Cents) {
	first := monthOf(today.Time)
	from := first
	for _, e := range entries {
		if m := monthOf(e.Date.Time); m.Before(from) {
			from = m
		}
	}
	from = maxTime(from, first.AddDate(0, -3, 0))
	months := (first.Year()-from.Year())*12 + int(first.Month()-from.Month())
	if months == 0 {
		return 0, 0
	}
	var sum Cents
	for _, e := range LiveEntries(entries) {
		if e.Kind != Purchase || e.Planned != "" || e.Bill != "" || e.Date.Before(from) || e.Date.After(today.Time) {
			continue
		}
		if e.Date.Before(first) {
			sum += e.Amount
		} else {
			spent += e.Amount
		}
	}
	return max(0, sum/Cents(months)), spent
}
