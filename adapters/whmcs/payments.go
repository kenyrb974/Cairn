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
			Total         finance.Cents `json:"total"`
			PaymentMethod string        `json:"paymentmethod"`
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
	Items struct {
		Item []struct {
			Type  string  `json:"type"`
			RelID flexInt `json:"relid"`
		} `json:"item"`
	} `json:"items"`
}

// Payments returns invoices with status Paid and a payment date on or
// after since. Refunds are not read from WHMCS yet: record them with
// `cairn finance cancel`. Needs API role actions GetInvoices, GetInvoice.
func (a *Adapter) Payments(ctx context.Context, since time.Time) ([]finance.Payment, error) {
	var out []finance.Payment
	for start := 0; ; start += pageSize {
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
			var detail invoiceResp
			if err := a.read(ctx, "GetInvoice", url.Values{"invoiceid": {strconv.Itoa(int(inv.ID))}}, &detail); err != nil {
				return nil, fmt.Errorf("invoice %d: %w", inv.ID, err)
			}
			var services []string
			for _, it := range detail.Items.Item {
				if it.Type == "Hosting" && it.RelID > 0 {
					services = append(services, a.ref(int(it.RelID)).String())
				}
			}
			ref := inv.InvoiceNum
			if ref == "" {
				ref = "WHMCS #" + strconv.Itoa(int(inv.ID))
			}
			party := strings.TrimSpace(inv.Firstname + " " + inv.Lastname)
			if party == "" {
				party = inv.Company
			}
			if party == "" {
				party = "Client WHMCS #" + strconv.Itoa(int(inv.UserID))
			}
			method := inv.PaymentMethod
			if method == "" {
				method = "non précisé"
			}
			out = append(out, finance.Payment{
				Source: "whmcs:" + a.name, ExternalID: strconv.Itoa(int(inv.ID)), Date: paid, WallClock: true, Amount: inv.Total,
				Party: party, Method: method, Reference: ref, Services: services,
			})
		}
		if len(r.Invoices.Invoice) == 0 || start+len(r.Invoices.Invoice) >= int(r.TotalResults) {
			break
		}
	}
	return out, nil
}
