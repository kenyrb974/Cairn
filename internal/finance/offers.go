package finance

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
)

// How the share of a machine carried by a service is known.
const (
	ShareServer = "server" // the memory of its server
	ShareOffer  = "offer"  // the size written for its offer
)

// Earned is what services bring in and cost, per month.
type Earned struct {
	Income        Cents `json:"income"`
	Contributions Cents `json:"contributions"`
	Fees          Cents `json:"fees"`
	Extra         Cents `json:"extra"`   // own cost of the offer
	Machine       Cents `json:"machine"` // share of the machine
	General       Cents `json:"general"` // share of the recurring charges
	Net           Cents `json:"net"`
}

func (e *Earned) add(o Earned) {
	e.Income += o.Income
	e.Contributions += o.Contributions
	e.Fees += o.Fees
	e.Extra += o.Extra
	e.Machine += o.Machine
	e.General += o.General
	e.Net += o.Net
}

// ServiceResult is one active service. Without a Share, what its machine
// costs is not in its result.
type ServiceResult struct {
	Service  string `json:"service"` // core.SourceRef
	Name     string `json:"name"`
	Customer string `json:"customer"`
	Offer    string `json:"offer"`
	Category string `json:"category"`
	Node     string `json:"node"` // NodeCost.Name
	Priced   bool   `json:"priced"`
	Share    string `json:"share"` // ShareServer, ShareOffer or "": unknown
	Earned
}

// GroupResult adds up the services of an offer or of a category.
type GroupResult struct {
	Offer    string `json:"offer"` // "" for a category, or for services without a known offer
	Category string `json:"category"`
	Services int    `json:"services"`
	Unpriced int    `json:"unpriced"` // no known amount
	Unshared int    `json:"unshared"` // the cost of their machine is not counted
	Losing   int    `json:"losing"`   // services that cost more than they bring in
	Earned
}

// Unsold is what a machine costs that no active service carries: free
// room, suspended services, servers without a service.
type Unsold struct {
	Machine string  `json:"machine"`
	Pct     float64 `json:"pct"` // of the machine
	Cost    Cents   `json:"cost"`
	// Unshared counts the services on it whose size is unknown: part of
	// this is theirs.
	Unshared int `json:"unshared"`
}

// OfferReport shares the cost of the machines between the services on them.
type OfferReport struct {
	Services   []ServiceResult `json:"services"`
	Offers     []GroupResult   `json:"offers"`
	Categories []GroupResult   `json:"categories"`
	Unsold     []Unsold        `json:"unsold"`
	Total      Earned          `json:"total"` // of the services, without what is unsold
}

// ByOffer says what each active service leaves once its share of the
// machine is paid. The share is its size over what the machine is meant to
// sell, as for the calculated prices (Quotes): an offer is not blamed for
// the room nobody bought.
func ByOffer(inv *core.Inventory, s *Settings, subs []Subscription, today Date) OfferReport {
	month, rate := monthOf(today.Time), s.Rate(today.Time)
	var machines, general Cents
	nodes := map[string]NodeCost{}
	for _, n := range s.Nodes {
		if active(n.Since, n.Until, month) {
			nodes[n.Name], machines = n, machines+n.Monthly()
		}
	}
	for _, r := range s.Recurring {
		if active(r.Since, r.Until, month) {
			general += r.Monthly
		}
	}
	offers := map[string]Offer{}
	for _, o := range s.Offers {
		offers[o.Name] = o
	}
	var fee Cents
	if s.Pricing != nil {
		fee = s.Pricing.PaymentFee
	}
	memory, room := soldMemory(inv, nodes)

	var rep OfferReport
	var shares []float64
	carried, unknown := map[string]float64{}, map[string]int{}
	for _, sub := range subs {
		if sub.Status != core.StatusActive {
			continue
		}
		o := offers[sub.Offer]
		r := ServiceResult{Service: sub.Service, Name: sub.Name, Customer: sub.Customer, Offer: sub.Offer, Category: strings.TrimSpace(o.Category), Priced: sub.Amount > 0}
		r.Node, _ = s.OnMachine(sub)
		share := 0.0
		if n, ok := nodes[r.Node]; !ok {
			r.Node = "" // unknown, or no longer paid
		} else {
			sell := n.Capacity
			if sell <= 0 {
				sell = room[n.Name]
			}
			switch gb := memory[sub.Service]; {
			case sell > 0 && gb > 0 && sub.Node != "":
				share, r.Share = gb/sell, ShareServer
			case n.Capacity > 0 && o.Size > 0:
				share, r.Share = o.Size/n.Capacity, ShareOffer
			}
			carried[n.Name] += share
			if r.Share == "" {
				unknown[n.Name]++
			}
		}
		r.Income, r.Extra = sub.Monthly(), o.Extra
		if r.Priced {
			r.Fees = Cents(math.Round(float64(fee)/float64(max(sub.Cycle, 1)))) + r.Income.MulPct(s.VariableCostPct)
		}
		r.Contributions = r.Income.MulPct(rate)
		rep.Services, shares = append(rep.Services, r), append(shares, share)
	}
	generalOf := func(n NodeCost) float64 {
		if machines <= 0 {
			return 0
		}
		return float64(general) * float64(n.Monthly()) / float64(machines)
	}
	left := map[string]Cents{}
	for i := range rep.Services {
		r := &rep.Services[i]
		if n, ok := nodes[r.Node]; ok {
			// Sold beyond its size, a machine still costs only once.
			share := shares[i] / max(carried[n.Name], 1)
			r.Machine, r.General = Cents(math.Round(float64(n.Monthly())*share)), Cents(math.Round(generalOf(n)*share))
			left[n.Name] += r.Machine + r.General
		}
		r.Net = r.Income - r.Contributions - r.Fees - r.Extra - r.Machine - r.General
		rep.Total.add(r.Earned)
	}
	for _, n := range s.Nodes {
		if _, ok := nodes[n.Name]; !ok {
			continue
		}
		whole := n.Monthly() + Cents(math.Round(generalOf(n)))
		if cost := whole - left[n.Name]; cost > 0 && carried[n.Name] < 0.995 {
			rep.Unsold = append(rep.Unsold, Unsold{Machine: n.Name, Pct: (1 - carried[n.Name]) * 100, Cost: cost, Unshared: unknown[n.Name]})
		}
	}
	rep.Offers = groupResults(rep.Services, func(r ServiceResult) (string, string) { return r.Offer, r.Category })
	rep.Categories = groupResults(rep.Services, func(r ServiceResult) (string, string) { return "", r.Category })
	slices.SortStableFunc(rep.Services, func(a, b ServiceResult) int {
		return cmp.Or(cmp.Compare(a.Net, b.Net), strings.Compare(a.Name, b.Name))
	})
	return rep
}

// soldMemory gives the memory of the server of each service, and what the
// node of each machine may sell, in GB.
func soldMemory(inv *core.Inventory, nodes map[string]NodeCost) (service, machine map[string]float64) {
	service, machine = map[string]float64{}, map[string]float64{}
	if inv == nil {
		return
	}
	limits, servers := map[string]float64{}, map[string]float64{}
	for _, n := range inv.Nodes {
		if n.Resources != nil {
			limits[n.Ref.String()] = float64(n.Resources.MemoryLimit) / 1024
		}
	}
	for _, x := range inv.Servers {
		if x.Size != nil {
			servers[x.Ref.String()] = float64(x.Size.Memory) / 1024
		}
	}
	for _, l := range inv.Links {
		if l.Safe() {
			service[l.Service.String()] += servers[l.Server.String()]
		}
	}
	for name, n := range nodes {
		machine[name] = limits[n.Inventory]
	}
	return
}

func groupResults(list []ServiceResult, key func(ServiceResult) (offer, category string)) []GroupResult {
	var out []GroupResult
	at := map[[2]string]int{}
	for _, r := range list {
		o, c := key(r)
		i, ok := at[[2]string{o, c}]
		if !ok {
			i = len(out)
			at[[2]string{o, c}], out = i, append(out, GroupResult{Offer: o, Category: c})
		}
		g := &out[i]
		g.Services++
		if !r.Priced {
			g.Unpriced++
		}
		if r.Share == "" {
			g.Unshared++
		}
		if r.Net < 0 && r.Priced {
			g.Losing++
		}
		g.add(r.Earned)
	}
	slices.SortStableFunc(out, func(a, b GroupResult) int {
		return cmp.Or(cmp.Compare(a.Net, b.Net), strings.Compare(a.Offer, b.Offer), strings.Compare(a.Category, b.Category))
	})
	return out
}
