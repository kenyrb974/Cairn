package finance

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Activity rates for micro-entrepreneurs, 2026, from service-public.fr
// (F36232, checked 2026-12-13). Percent of turnover.
var DefaultRates = map[string]struct{ Base, WithVL float64 }{
	"bic_services": {21.2, 22.9}, // prestations de services BIC (hosting)
	"bic_sales":    {12.3, 13.3}, // vente de marchandises
	"bnc":          {25.6, 27.8}, // libérale non réglementée
	"bnc_cipav":    {23.2, 25.4}, // libérale réglementée, Cipav
}

// Settings is finance.json.
type Settings struct {
	Regime   string `json:"regime"`   // "micro" (only one supported for now)
	Activity string `json:"activity"` // key of DefaultRates
	// VersementLiberatoire adds income tax to the URSSAF payment.
	VersementLiberatoire bool `json:"versement_liberatoire"`
	// RateOverride replaces the default rate (percent), e.g. after a legal change.
	RateOverride *float64 `json:"rate_override,omitempty"`
	ACRE         *ACRE    `json:"acre,omitempty"`
	CreationDate Date     `json:"creation_date"`

	CFE CFE `json:"cfe"`

	// Thresholds for alerts, annual turnover in euros.
	MicroCeiling Cents `json:"micro_ceiling"`
	VATFranchise Cents `json:"vat_franchise"`

	Nodes     []NodeCost  `json:"nodes"`
	Offers    []Offer     `json:"offers"`
	Recurring []Recurring `json:"recurring"`
	// VariableCostPct is the share of turnover eaten by payment fees etc.
	VariableCostPct float64 `json:"variable_cost_pct"`
	// Pricing sets the calculated prices of the offers.
	Pricing *Pricing `json:"pricing,omitempty"`

	// Dues adds the URSSAF and CFE deadlines to the bills to pay.
	Dues *DuesSettings `json:"dues,omitempty"`

	// Cash is where the forecast starts from.
	Cash *CashPoint `json:"cash,omitempty"`
}

// CashPoint is what was on the accounts at the end of a day.
type CashPoint struct {
	Balance Cents `json:"balance"`
	On      Date  `json:"on"`
	Floor   Cents `json:"floor,omitempty"` // warn when the forecast goes under it
}

// DuesSettings: which official deadlines to follow, and from when.
type DuesSettings struct {
	Contributions string `json:"contributions"`     // "monthly", "quarterly", or "" to leave URSSAF out
	Since         Date   `json:"since"`             // earlier periods are considered settled
	Method        string `json:"method,omitempty"`  // how you usually pay: card, sepa...
	Account       string `json:"account,omitempty"` // card or account used
	CFE           bool   `json:"cfe"`
}

type ACRE struct {
	Until Date    `json:"until"`
	Rate  float64 `json:"rate"` // reduced rate in percent
}

// CFE: either the amount of the last tax notice, or base × communal rate.
type CFE struct {
	LastAmount  *Cents  `json:"last_amount,omitempty"`
	MinimumBase *Cents  `json:"minimum_base,omitempty"`
	CommuneRate float64 `json:"commune_rate,omitempty"` // percent
}

// NodeCost is a machine and what it costs per month.
type NodeCost struct {
	Name      string `json:"name"`
	Inventory string `json:"inventory,omitempty"` // node ref, e.g. pterodactyl:eu:1
	Panel     string `json:"panel,omitempty"`     // pterodactyl, plesk, cpanel, directadmin...
	Rent      Cents  `json:"rent"`                // server / VPS rent
	License   Cents  `json:"license"`             // Plesk, cPanel... licence
	Other     Cents  `json:"other"`               // IPs, bandwidth, backups
	// Capacity is what you mean to sell on it, in GB: memory, or disk for
	// web hosting. It shares the cost between the offers.
	Capacity float64 `json:"capacity_gb,omitempty"`
	Since    Date    `json:"since,omitempty"`
	Until    Date    `json:"until,omitempty"`
}

func (n NodeCost) Monthly() Cents { return n.Rent + n.License + n.Other }

// Offer is one of your products, for filters and break-even in clients.
type Offer struct {
	Name     string   `json:"name"`
	Price    Cents    `json:"price"` // per month; unused when calculated
	Node     string   `json:"node,omitempty"`
	Products []string `json:"products,omitempty"` // billing product refs, e.g. clientxcms:main:3

	PriceMode string   `json:"price_mode,omitempty"` // PriceForced or PriceCalculated
	Size      float64  `json:"size_gb,omitempty"`    // same unit as the machine's capacity
	Extra     Cents    `json:"extra_cost,omitempty"` // per customer: IP, licence...
	Margin    *float64 `json:"margin,omitempty"`     // instead of Pricing.Margin

	Category string `json:"category,omitempty"` // to add up offers: games, web hosting...
}

// Recurring is a monthly charge that is not a node (domain, accountant...).
type Recurring struct {
	Name     string `json:"name"`
	Category string `json:"category"`
	Monthly  Cents  `json:"monthly"`
	Since    Date   `json:"since,omitempty"`
	Until    Date   `json:"until,omitempty"`
}

// Date is a day, written "2006-01-02" in JSON.
type Date struct{ time.Time }

func (d *Date) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*d = Date{}
		return nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return fmt.Errorf("date %q: want YYYY-MM-DD", s)
	}
	*d = Date{t}
	return nil
}

func (d Date) MarshalJSON() ([]byte, error) {
	if d.IsZero() {
		return []byte(`""`), nil
	}
	return json.Marshal(d.UTC().Format("2006-01-02"))
}

// LoadSettings reads and validates finance.json.
func LoadSettings(path string) (*Settings, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read finance settings: %w", err)
	}
	return ParseSettings(raw, path)
}

// ParseSettings reads and validates settings; name is for the errors.
func ParseSettings(raw []byte, name string) (*Settings, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var s Settings
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	return &s, s.Validate()
}

func (s *Settings) Validate() error {
	var errs []error
	if s.Regime != "micro" {
		errs = append(errs, fmt.Errorf("regime %q not supported yet (only \"micro\")", s.Regime))
	}
	if _, ok := DefaultRates[s.Activity]; !ok && s.RateOverride == nil {
		errs = append(errs, fmt.Errorf("activity %q unknown: use bic_services, bic_sales, bnc or bnc_cipav", s.Activity))
	}
	if s.CreationDate.IsZero() {
		errs = append(errs, errors.New("creation_date is required (CFE exemptions depend on it)"))
	}
	if d := s.Dues; d != nil {
		if d.Contributions != "" && d.Contributions != Monthly && d.Contributions != Quarterly {
			errs = append(errs, fmt.Errorf("dues.contributions %q: use monthly or quarterly", d.Contributions))
		}
		if d.Since.IsZero() {
			errs = append(errs, errors.New("dues.since is required: the first period to follow"))
		}
	}
	if s.Cash != nil && s.Cash.On.IsZero() {
		errs = append(errs, errors.New("cash.on is required: the day of the balance"))
	}
	seen := map[string]bool{}
	for _, n := range s.Nodes {
		if n.Name == "" || seen[n.Name] {
			errs = append(errs, fmt.Errorf("node %q: empty or duplicate name", n.Name))
		}
		seen[n.Name] = true
	}
	for _, o := range s.Offers {
		if o.Node != "" && !seen[o.Node] {
			errs = append(errs, fmt.Errorf("offer %q: unknown node %q", o.Name, o.Node))
		}
	}
	errs = append(errs, s.validatePricing()...)
	return errors.Join(errs...)
}

// Rate returns the contribution rate (percent) that applies on a day.
func (s *Settings) Rate(day time.Time) float64 {
	if s.ACRE != nil && !day.After(s.ACRE.Until.Time) {
		return s.ACRE.Rate
	}
	if s.RateOverride != nil {
		return *s.RateOverride
	}
	r := DefaultRates[s.Activity]
	if s.VersementLiberatoire {
		return r.WithVL
	}
	return r.Base
}

// active reports whether a [since, until] window covers the month.
func active(since, until Date, month time.Time) bool {
	end := month.AddDate(0, 1, -1)
	if !since.IsZero() && since.After(end) {
		return false
	}
	if !until.IsZero() && until.Before(month) {
		return false
	}
	return true
}
