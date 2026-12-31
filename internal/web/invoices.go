package web

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/finance"
)

const invoicesPath = "/facturation/factures"

type invoicesData struct {
	KPIs    []kpi
	Rows    []finance.Invoice
	Pager   pager
	Q       string
	States  []option
	Years   []option
	Sources []finance.Receivables
	CanRead bool // the live sources can be read from here
	Billing []extLink
}

// extLink opens a billing system, where the invoices are issued.
type extLink struct{ Label, URL string }

func (s *Server) invoiceList(ctx context.Context) ([]finance.Invoice, []finance.Entry, []finance.Receivables, error) {
	ls, ok := s.ledgerStore()
	bs, bills := s.billStore()
	if !ok || !bills {
		return nil, nil, nil, errNoBillStore
	}
	entries, err := ls.Entries(ctx, finance.EntryFilter{Kind: finance.Receipt})
	if err != nil {
		return nil, nil, nil, err
	}
	recv, err := bs.Receivables(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	return finance.BuildInvoices(entries, recv, s.today()), entries, recv, nil
}

// keepInvoices filters by state, year (an unpaid invoice belongs to every
// year) and text.
func keepInvoices(list []finance.Invoice, state string, year int, q string) []finance.Invoice {
	q = strings.ToLower(q)
	return slices.DeleteFunc(slices.Clone(list), func(i finance.Invoice) bool {
		switch state {
		case "":
		case "owed":
			if !i.Owed() {
				return true
			}
		case "given": // refunded, in part or in full
			if i.Refunded == 0 {
				return true
			}
		default:
			if string(i.State) != state {
				return true
			}
		}
		return year != 0 && !i.Owed() && i.Date.Year() != year || q != "" && !contains(i.Party+" "+i.Reference+" "+i.Method, q)
	})
}

func (s *Server) invoices(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, entries, recv, err := s.invoiceList(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	qv := r.URL.Query()
	d := invoicesData{Q: strings.TrimSpace(qv.Get("q")), Sources: recv, CanRead: s.Operator != nil, Billing: s.billingLinks()}
	state := qv.Get("etat")
	d.States = options(state, "", "Toutes", "owed", "À payer", "late", "En retard", "paid", "Payées", "given", "Remboursées, en tout ou en partie")
	year, _ := strconv.Atoi(qv.Get("year"))
	d.Years = []option{{Label: "Toutes", Selected: year == 0}}
	var years []int
	for _, i := range list {
		if !i.Owed() && !slices.Contains(years, i.Date.Year()) {
			years = append(years, i.Date.Year())
		}
	}
	slices.Sort(years)
	slices.Reverse(years)
	for _, y := range years {
		d.Years = append(d.Years, option{Value: strconv.Itoa(y), Label: strconv.Itoa(y), Selected: y == year})
	}
	t := finance.TotalInvoices(list, entries, s.today())
	tone := ""
	if t.LateCount > 0 {
		tone = "bad"
	}
	d.KPIs = []kpi{
		{Label: "En retard", Value: t.Late.String(), Sub: num(t.LateCount) + " facture" + plural(t.LateCount), Tone: tone, Icon: "alert"},
		{Label: "À payer", Value: t.Owed.String(), Sub: num(t.OwedCount) + " facture" + plural(t.OwedCount), Icon: "clock"},
		{Label: "Payé ce mois", Value: t.PaidMonth.String(), Sub: num(t.PaidCount) + " facture" + plural(t.PaidCount), Icon: "check"},
		{Label: "Remboursé cette année", Value: t.RefundedYear.String(), Sub: "d'après le livre des recettes", Icon: "refresh"},
	}
	kept := keepInvoices(list, state, year, d.Q)
	p, lo, hi := paginate(r, len(kept), 50)
	d.Rows, d.Pager = kept[lo:hi], p
	s.render(w, r, http.StatusOK, "invoices", view{Title: "Factures", Nav: "invoices", Snapshot: snap, Data: d})
}

// billingLinks gives the address of each connected billing system. Its
// admin path is not known: it can be renamed.
func (s *Server) billingLinks() []extLink {
	if s.Settings == nil {
		return nil
	}
	var out []extLink
	for _, src := range s.Settings.State().Sources {
		if !slices.Contains([]string{"clientxcms", "whmcs", "paymenter", "fossbilling"}, src.Type) || src.Paused || src.Err != nil || !strings.HasPrefix(src.URL, "https://") {
			continue
		}
		info, _ := sourceInfoOf(src.Type)
		out = append(out, extLink{info.Label + " (" + src.Name + ")", src.URL})
	}
	return out
}

func (s *Server) apiInvoices(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	list, _, _, err := s.invoiceList(r.Context())
	if err != nil {
		s.Logf("api: invoices: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "factures indisponibles")
		return
	}
	pageOf(w, r, keepInvoices(list, r.URL.Query().Get("state"), 0, strings.TrimSpace(r.URL.Query().Get("q"))))
}
