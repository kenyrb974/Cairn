package finance

import "math"

// Trial is a price change or a promotion to try on one offer.
type Trial struct {
	Price       Cents   // new price per month
	Existing    bool    // the current customers get the new price too
	Leaving     float64 // percent of them who leave because of it
	Discount    float64 // percent off the first months of a new customer
	PromoMonths int
	Arrivals    float64 // new customers per month today
	ArrivalsNew float64 // new customers per month with the change
	Loss        float64 // percent of the customers lost each month, change or not
	Stay        int     // months a customer stays, to judge a promotion; 0: unknown
	Months      int     // compared
}

// OfferFacts is what an offer brings in today.
type OfferFacts struct {
	Offer     string
	Customers int   // active services
	Paid      Cents // average paid per month by them
	Price     Cents // price in force
	Quote     Quote
}

// Facts gathers what is known of an offer; false when it does not exist.
func Facts(s *Settings, subs []Subscription, offer string, today Date) (OfferFacts, bool) {
	f := OfferFacts{Offer: offer}
	found := false
	for _, q := range s.Quotes(today, s.Rate(today.Time)) {
		if q.Offer == offer {
			f.Quote, f.Price, found = q, q.Price, true
		}
	}
	var sum Cents
	for _, sub := range subs {
		if sub.Offer == offer && sub.Status == "active" && sub.Amount > 0 {
			f.Customers++
			sum += sub.Monthly()
		}
	}
	f.Paid = f.Price
	if f.Customers > 0 {
		f.Paid = sum / Cents(f.Customers)
	}
	return f, found
}

// Outcome compares the offer today with the change.
type Outcome struct {
	// What one customer leaves each month once contributions, fees and the
	// cost of the offer itself are paid. The machine and the general charges
	// are left out: they stay the same whoever comes or goes.
	KeepNow, KeepNew, KeepPromo Cents
	// NetNew is what is left at the new price with the share of the machine
	// and of the charges; NetKnown is false when the cost is unknown.
	NetNew   Cents
	NetKnown bool

	// CanLeave: how many current customers may leave before the new price
	// brings in less than today. MustCome: how many must be won to make up
	// for a lower price. At most one is set; Hopeless: no number is enough.
	CanLeave, MustCome int
	Hopeless           bool

	// PromoCost is what the promotion gives up for one new customer, and
	// MoreNeeded the extra new customers it takes to break even, in percent.
	PromoCost  Cents
	MoreNeeded float64
	PromoNever bool // a customer leaves before the promotion pays for itself

	Rows               []OutcomeMonth
	TotalNow, TotalNew Cents
}

type OutcomeMonth struct {
	Month                      int // 1 is the first one
	CustomersNow, CustomersNew float64
	Now, New                   Cents // kept that month
}

// keep is what a price leaves each month before the shared costs.
func (s *Settings) keep(price, extra Cents, rate float64) Cents {
	if price <= 0 {
		return -extra
	}
	fee := Cents(0)
	if s.Pricing != nil {
		fee = s.Pricing.PaymentFee
	}
	return price - price.MulPct(rate) - price.MulPct(s.VariableCostPct) - fee - extra
}

// Simulate tries the change on the offer. It supposes nothing of its own:
// who leaves and who comes is what the trial says.
func Simulate(s *Settings, f OfferFacts, t Trial, today Date) Outcome {
	rate, extra := s.Rate(today.Time), f.Quote.Extra
	promo := t.Price - t.Price.MulPct(t.Discount)
	o := Outcome{KeepNow: s.keep(f.Paid, extra, rate), KeepNew: s.keep(t.Price, extra, rate), KeepPromo: s.keep(promo, extra, rate)}
	if q := f.Quote; q.Missing == "" {
		o.NetNew, o.NetKnown = o.KeepNew-q.Machine-q.General, true
	}

	n := float64(f.Customers)
	if t.Existing && f.Customers > 0 {
		today := n * float64(o.KeepNow)
		switch {
		case o.KeepNew <= 0:
			o.Hopeless = today > 0
		case o.KeepNew >= o.KeepNow:
			o.CanLeave = max(0, int(math.Floor(n-today/float64(o.KeepNew)+1e-9)))
		default:
			o.MustCome = int(math.Ceil(today/float64(o.KeepNew) - n - 1e-9))
		}
	}
	if t.Discount > 0 && t.PromoMonths > 0 {
		o.PromoCost = (o.KeepNew - o.KeepPromo) * Cents(t.PromoMonths)
		if t.Stay > 0 {
			full := float64(o.KeepNew) * float64(t.Stay)
			given := full - float64(o.KeepNew-o.KeepPromo)*float64(min(t.PromoMonths, t.Stay))
			if given <= 0 {
				o.PromoNever = true
			} else {
				o.MoreNeeded = 100 * (full/given - 1)
			}
		}
	}

	stay := 1 - t.Loss/100
	atPrice := s.keep(f.Price, extra, rate) // a customer who comes today
	kept := o.KeepNow
	left := n
	if t.Existing {
		kept, left = o.KeepNew, n*(1-t.Leaving/100)
	}
	for m := 1; m <= t.Months; m++ {
		row := OutcomeMonth{Month: m}
		old := math.Pow(stay, float64(m-1))
		row.CustomersNow, row.CustomersNew = n*old, left*old
		now, next := row.CustomersNow*float64(o.KeepNow), row.CustomersNew*float64(kept)
		for age := range m { // those who came age months ago
			alive := math.Pow(stay, float64(age))
			row.CustomersNow += t.Arrivals * alive
			row.CustomersNew += t.ArrivalsNew * alive
			now += t.Arrivals * alive * float64(atPrice)
			each := o.KeepNew
			if age < t.PromoMonths && t.Discount > 0 {
				each = o.KeepPromo
			}
			next += t.ArrivalsNew * alive * float64(each)
		}
		row.Now, row.New = Cents(math.Round(now)), Cents(math.Round(next))
		o.TotalNow += row.Now
		o.TotalNew += row.New
		o.Rows = append(o.Rows, row)
	}
	return o
}
