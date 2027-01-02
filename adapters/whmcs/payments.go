package whmcs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
)

type invoicesResp struct {
	status
	TotalResults flexInt `json:"totalresults"`
	Invoices     struct {
		Invoice []struct {
			ID            flexInt       `json:"id"`
			InvoiceNum    string        `json:"invoicenum"`
			UserID        flexInt       `json:"userid"`
			Firstname     string        `json:"firstname"`
			Lastname      string        `json:"lastname"`
			Company       string        `json:"companyname"`
			DatePaid      string        `json:"datepaid"`
			DueDate       string        `json:"duedate"`
			Total         finance.Cents `json:"total"`
			PaymentMethod string        `json:"paymentmethod"`
			Currency      string        `json:"currencycode"`
		} `json:"invoice"`
	} `json:"invoices"`
}

func (r *invoicesResp) UnmarshalJSON(b []byte) error {
	type alias invoicesResp
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if v, ok := raw["invoices"]; ok && len(v) > 0 && v[0] != '{' {
		delete(raw, "invoices")
		b, _ = json.Marshal(raw)
	}
	return json.Unmarshal(b, (*alias)(r))
}

type invoiceResp struct {
	status
	Balance *finance.Cents `json:"balance"`
	Items   struct {
		Item []struct {
			Type  string  `json:"type"`
			RelID flexInt `json:"relid"`
		} `json:"item"`
	} `json:"items"`
}

// Like the lists above, "items" is "" when there is none.
func (r *invoiceResp) UnmarshalJSON(b []byte) error {
	type alias invoiceResp
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if v, ok := raw["items"]; ok && len(v) > 0 && v[0] != '{' {
		delete(raw, "items")
		b, _ = json.Marshal(raw)
	}
	return json.Unmarshal(b, (*alias)(r))
}

// Payments returns invoices with status Paid and a payment date on or
// after since. Refunds are not read from WHMCS yet: record them with
// `cairn finance cancel`. Needs API role actions GetInvoices, GetInvoice.
func (a *Adapter) Payments(ctx context.Context, since time.Time) ([]finance.Payment, error) {
	return a.NewPayments(ctx, since, func(_, _ string) bool { return false })
}

// NewPayments is Payments without the services of the invoices recorded
// already, nor of the free ones: they cost one call each.
func (a *Adapter) NewPayments(ctx context.Context, since time.Time, recorded func(source, externalID string) bool) ([]finance.Payment, error) {
	var out []finance.Payment
	for start := 0; ; {
		var r invoicesResp
		if err := a.read(ctx, "GetInvoices", url.Values{
			"status": {"Paid"}, "limitstart": {strconv.Itoa(start)}, "limitnum": {strconv.Itoa(pageSize)},
			"orderby": {"id"}, "order": {"asc"},
		}, &r); err != nil {
			return nil, fmt.Errorf("invoices: %w", err)
		}
		for _, inv := range r.Invoices.Invoice {
			if inv.DatePaid == "" || strings.HasPrefix(inv.DatePaid, "0000") {
				continue
			}
			paid, err := time.Parse("2006-01-02 15:04:05", inv.DatePaid)
			if err != nil {
				return nil, fmt.Errorf("invoice %d datepaid: %w", inv.ID, err)
			}
			if paid.Before(since) {
				continue
			}
			source, id := "whmcs:"+a.name, strconv.Itoa(int(inv.ID))
			var services []string
			if inv.Total != 0 && !recorded(source, id) {
				var detail invoiceResp
				if err := a.read(ctx, "GetInvoice", url.Values{"invoiceid": {id}}, &detail); err != nil {
					return nil, fmt.Errorf("invoice %d: %w", inv.ID, err)
				}
				services = a.hosting(detail)
			}
			ref, party := invoiceRef(inv.InvoiceNum, inv.ID), invoiceParty(inv.Firstname, inv.Lastname, inv.Company, inv.UserID)
			method := inv.PaymentMethod
			if method == "" {
				method = "non précisé"
			}
			out = append(out, finance.Payment{
				Source: source, ExternalID: id, Date: paid, WallClock: true, Amount: inv.Total, Currency: inv.Currency,
				Party: party, Method: method, Reference: ref, Services: services,
			})
		}
		// Some installations give fewer of them than asked.
		start += len(r.Invoices.Invoice)
		if len(r.Invoices.Invoice) == 0 || start >= int(r.TotalResults) {
			break
		}
	}
	return out, nil
}

// Unpaid returns the invoices with status Unpaid (WHMCS files the overdue
// ones under it), with what is left to pay after partial payments.
func (a *Adapter) Unpaid(ctx context.Context, _ *time.Location) ([]finance.OpenInvoice, error) {
	var out []finance.OpenInvoice
	for start := 0; ; {
		var r invoicesResp
		if err := a.read(ctx, "GetInvoices", url.Values{
			"status": {"Unpaid"}, "limitstart": {strconv.Itoa(start)}, "limitnum": {strconv.Itoa(pageSize)},
			"orderby": {"id"}, "order": {"asc"},
		}, &r); err != nil {
			return nil, fmt.Errorf("unpaid invoices: %w", err)
		}
		for _, inv := range r.Invoices.Invoice {
			var detail invoiceResp
			if err := a.read(ctx, "GetInvoice", url.Values{"invoiceid": {strconv.Itoa(int(inv.ID))}}, &detail); err != nil {
				return nil, fmt.Errorf("invoice %d: %w", inv.ID, err)
			}
			o := finance.OpenInvoice{Source: "whmcs:" + a.name, ExternalID: strconv.Itoa(int(inv.ID)), Amount: inv.Total, Currency: inv.Currency,
				Reference: invoiceRef(inv.InvoiceNum, inv.ID), Party: invoiceParty(inv.Firstname, inv.Lastname, inv.Company, inv.UserID), Services: a.hosting(detail)}
			if detail.Balance != nil {
				o.Amount = *detail.Balance
			}
			if inv.DueDate != "" && !strings.HasPrefix(inv.DueDate, "0000") {
				due, err := time.Parse("2006-01-02", inv.DueDate[:min(10, len(inv.DueDate))])
				if err != nil {
					return nil, fmt.Errorf("invoice %d duedate: %w", inv.ID, err)
				}
				o.Due = finance.Date{Time: due}
			}
			out = append(out, o)
		}
		// Some installations give fewer of them than asked.
		start += len(r.Invoices.Invoice)
		if len(r.Invoices.Invoice) == 0 || start >= int(r.TotalResults) {
			break
		}
	}
	return out, nil
}

// hosting lists the services an invoice pays for.
func (a *Adapter) hosting(d invoiceResp) []string {
	var out []string
	for _, it := range d.Items.Item {
		if it.Type == "Hosting" && it.RelID > 0 {
			out = append(out, a.ref(int(it.RelID)).String())
		}
	}
	return out
}

func invoiceRef(num string, id flexInt) string {
	if num == "" {
		return "WHMCS #" + strconv.Itoa(int(id))
	}
	return num
}

func invoiceParty(first, last, company string, user flexInt) string {
	if name := strings.TrimSpace(first + " " + last); name != "" {
		return name
	}
	if company != "" {
		return company
	}
	return "Client WHMCS #" + strconv.Itoa(int(user))
}
