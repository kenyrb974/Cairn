package fossbilling

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
)

// invoicePage: an invoice is long, and costs FOSSBilling several queries.
const invoicePage = "100"

type invoice struct {
	ID       num    `json:"id"`
	Number   string `json:"serie_nr"`
	ClientID num    `json:"client_id"`
	Currency string `json:"currency"`
	Rate     amount `json:"currency_rate"` // only true once paid: 1 until then
	Total    amount `json:"total"`
	Status   string `json:"status"`
	Approved bool   `json:"approved"`
	Notes    string `json:"notes"`
	DueAt    stamp  `json:"due_at"`
	PaidAt   stamp  `json:"paid_at"`
	Lines    []struct {
		OrderID num `json:"order_id"`
	} `json:"lines"`
	Buyer client `json:"buyer"`
}

// transaction is what a payment gateway said, or a payment written by hand.
type transaction struct {
	ID        num    `json:"id"`
	InvoiceID num    `json:"invoice_id"`
	Gateway   string `json:"gateway"`
	Amount    amount `json:"amount"`
	Currency  string `json:"currency"`
	Type      string `json:"type"`
	CreatedAt stamp  `json:"created_at"`
	UpdatedAt stamp  `json:"updated_at"`
}

// received: money came in. A payment with the customer's balance also makes
// a transaction, without an amount: that money came in before.
func (t transaction) received() bool {
	return t.Amount > 0 && t.InvoiceID > 0 && (t.Type == "" || t.Type == "payment" || t.Type == "unknown")
}

func (a *Adapter) invoices(ctx context.Context, status string) ([]invoice, error) {
	out, err := every(ctx, a, "invoice/get_list", url.Values{"status": {status}, "per_page": {invoicePage}}, func(i invoice) num { return i.ID })
	if err != nil {
		return nil, fmt.Errorf("invoices: %w", err)
	}
	return out, nil
}

// processed lists the transactions FOSSBilling took into account.
func (a *Adapter) processed(ctx context.Context) ([]transaction, error) {
	out, err := every(ctx, a, "invoice/transaction_get_list", url.Values{"status": {"processed"}}, func(t transaction) num { return t.ID })
	if err != nil {
		return nil, fmt.Errorf("transactions: %w", err)
	}
	return out, nil
}

// refundOf is the note FOSSBilling writes on a credit note.
var refundOf = regexp.MustCompile(`Refund for #(\d+) invoice\.`)

// Payments returns the money that came in, and the refunds, since a date.
//
// A paid invoice does not mean money: FOSSBilling also pays invoices with
// the balance of the customer, filled earlier by a deposit that was itself
// an invoice. So only the transactions count. An invoice marked as paid by
// hand through an online gateway has none, and looks the same as one paid
// with the balance: it is left out rather than counted twice.
func (a *Adapter) Payments(ctx context.Context, since time.Time) ([]finance.Payment, error) {
	return a.NewPayments(ctx, since, func(_, _ string) bool { return false })
}

// NewPayments is Payments, which keeps the ids of what the ledger holds.
//
// The payment that settles an invoice has the id of the invoice: that is how
// Cairn knows it is no longer due. The parts paid before have their own.
func (a *Adapter) NewPayments(ctx context.Context, since time.Time, recorded func(source, externalID string) bool) ([]finance.Payment, error) {
	source := "fossbilling:" + a.name
	paid, err := a.invoices(ctx, "paid")
	if err != nil {
		return nil, err
	}
	refunded, err := a.invoices(ctx, "refunded")
	if err != nil {
		return nil, err
	}
	txs, err := a.processed(ctx)
	if err != nil {
		return nil, err
	}
	// As they were processed, so that a late one does not take the place of
	// one already in the ledger.
	slices.SortFunc(txs, func(x, y transaction) int {
		return cmp.Or(x.UpdatedAt.Compare(y.UpdatedAt.Time), cmp.Compare(x.ID, y.ID))
	})

	money := rates{a, map[string]float64{}}
	known := map[num]invoice{}
	for _, i := range slices.Concat(paid, refunded) {
		known[i.ID] = i
	}
	var out []finance.Payment
	add := func(i invoice, id string, at time.Time, sum amount, currency, method string) error {
		if at.IsZero() || at.Before(since) {
			return nil
		}
		cents, err := money.cents(ctx, i, sum, currency)
		if err != nil {
			return err
		}
		out = append(out, finance.Payment{Source: source, ExternalID: id, Date: at, WallClock: true, Amount: cents,
			Party: i.party(), Method: cmp.Or(method, "non précisé"), Reference: i.reference(), Services: a.services(i)})
		return nil
	}
	took := map[num]bool{}
	for _, t := range txs {
		if !t.received() {
			continue
		}
		i, ok := known[t.InvoiceID]
		if !ok { // too little to pay it, or cancelled since
			if t.CreatedAt.Before(since) {
				took[t.InvoiceID] = true // it may be in the ledger as the invoice
				continue
			}
			if i, err = get[invoice](ctx, a, "invoice/get", url.Values{"id": {t.InvoiceID.String()}}); err != nil {
				return nil, fmt.Errorf("invoice %d: %w", t.InvoiceID, err)
			}
			known[i.ID] = i
		}
		id, at := i.ID.String(), t.CreatedAt.Time
		part := id + "-" + t.ID.String()
		settled := i.Status == "paid" || i.Status == "refunded"
		if took[i.ID] || recorded(source, part) || !settled && !recorded(source, id) {
			id = part
		} else {
			took[i.ID] = true
			if i.Status == "paid" && !i.PaidAt.IsZero() {
				at = i.PaidAt.Time
			}
		}
		if err := add(i, id, at, t.Amount, t.Currency, t.Gateway); err != nil {
			return nil, err
		}
	}
	for _, i := range refunded {
		if i.Total >= 0 {
			continue // an invoice somebody changed by hand: when and how is unknown
		}
		id := i.ID.String()
		if m := refundOf.FindStringSubmatch(i.Notes); m != nil {
			id = m[1] + "-refund"
			if n, _ := strconv.Atoi(m[1]); known[num(n)].Status == "paid" {
				i.Status, i.Rate = "paid", known[num(n)].Rate // the rate it came in at
			}
		}
		if err := add(i, id, i.PaidAt.Time, i.Total, i.Currency, "remboursement"); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Unpaid returns the invoices sent and not paid. Drafts are left out.
func (a *Adapter) Unpaid(ctx context.Context, _ *time.Location) ([]finance.OpenInvoice, error) {
	list, err := a.invoices(ctx, "unpaid")
	if err != nil {
		return nil, err
	}
	// FOSSBilling gives the whole amount of an invoice paid in part.
	received := map[num]amount{}
	if len(list) > 0 {
		txs, err := a.processed(ctx)
		if err != nil {
			return nil, err
		}
		for _, t := range txs {
			if t.received() {
				received[t.InvoiceID] += t.Amount
			}
		}
	}
	money := rates{a, map[string]float64{}}
	var out []finance.OpenInvoice
	for _, i := range list {
		i.Total -= received[i.ID]
		if !i.Approved || i.Total <= 0 {
			continue
		}
		o := finance.OpenInvoice{Source: "fossbilling:" + a.name, ExternalID: i.ID.String(), Party: i.party(), Reference: i.reference(), Services: a.services(i)}
		if o.Amount, err = money.cents(ctx, i, i.Total, i.Currency); err != nil {
			return nil, err
		}
		if !i.DueAt.IsZero() {
			o.Due = finance.Date{Time: i.DueAt.day()}
		}
		out = append(out, o)
	}
	return out, nil
}

// rates turns amounts into the main currency of FOSSBilling.
type rates struct {
	a     *Adapter
	today map[string]float64
}

// of gives how much of the invoice's currency the main one is worth: when it
// was paid if FOSSBilling wrote it, else today.
func (r rates) of(ctx context.Context, i invoice) (float64, error) {
	if i.Status == "paid" && i.Rate > 0 {
		return float64(i.Rate), nil
	}
	rate, ok := r.today[i.Currency]
	if !ok {
		var err error
		if rate, err = r.a.rate(ctx, i.Currency); err != nil {
			return 0, fmt.Errorf("exchange rate: %w", err)
		}
		if rate <= 0 {
			return 0, fmt.Errorf("no exchange rate for %q", i.Currency)
		}
		r.today[i.Currency] = rate
	}
	return rate, nil
}

// rate reads the rate of today. This address is public in FOSSBilling: it
// asks for no right.
func (a *Adapter) rate(ctx context.Context, currency string) (float64, error) {
	var got answer[struct {
		Rate amount `json:"conversion_rate"`
	}]
	u := a.baseURL + "/api/guest/currency/get?" + url.Values{"code": {currency}}.Encode()
	if err := a.http.GetJSON(ctx, u, &got); err != nil {
		return 0, err
	}
	return float64(got.Result.Rate), got.failure("GET " + u)
}

func (r rates) cents(ctx context.Context, i invoice, sum amount, currency string) (finance.Cents, error) {
	if currency != "" && currency != i.Currency {
		return 0, fmt.Errorf("invoice %d: paid in %s, not in %s", i.ID, currency, i.Currency)
	}
	rate, err := r.of(ctx, i)
	if err != nil {
		return 0, fmt.Errorf("invoice %d: %w", i.ID, err)
	}
	return finance.Cents(math.Round(float64(sum) / rate * 100)), nil
}

func (i invoice) party() string {
	return cmp.Or(i.Buyer.name(), "Client FOSSBilling #"+i.ClientID.String())
}

func (i invoice) reference() string { return cmp.Or(i.Number, "FOSSBilling #"+i.ID.String()) }

func (a *Adapter) services(i invoice) []string {
	var out []string
	for _, l := range i.Lines {
		if ref := a.ref(l.OrderID).String(); l.OrderID > 0 && !slices.Contains(out, ref) {
			out = append(out, ref)
		}
	}
	return out
}
