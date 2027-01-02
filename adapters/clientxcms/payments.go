package clientxcms

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
)

type invoiceItem struct {
	Type       string  `json:"type"`
	RelatedID  *int    `json:"related_id"`
	RefundedAt *string `json:"refunded_at"`
}

type invoice struct {
	ID            int            `json:"id"`
	InvoiceNumber string         `json:"invoice_number"`
	Status        string         `json:"status"`
	Total         finance.Cents  `json:"total"`
	Fees          *finance.Cents `json:"fees"`
	Paymethod     string         `json:"paymethod"`
	Currency      string         `json:"currency"`
	PaidAt        *string        `json:"paid_at"`
	UpdatedAt     *string        `json:"updated_at"`
	DueDate       *string        `json:"due_date"`
	CustomerID    int            `json:"customer_id"`
	Customer      *customer      `json:"customer"`
	Items         []invoiceItem  `json:"items"`
}

// Payments returns paid invoices (and refunds) paid since the given time.
// GET /api/application/invoices?filter[status]=paid|refunded&include=customer,items
// Key ability needed: invoices:index.
//
// The total is what is left once the instalments paid with the credit of the
// customer are taken off ("balance"), checked with ClientXCMS 2.17.3.
func (a *Adapter) Payments(ctx context.Context, since time.Time) ([]finance.Payment, error) {
	src := "clientxcms:" + a.name
	var out []finance.Payment
	for _, status := range []string{"paid", "refunded"} {
		invs, err := fetchAll[invoice](ctx, a, "/api/application/invoices", url.Values{
			"filter[status]": {status}, "include": {"customer,items"}, "sort": {"id"},
		})
		if err != nil {
			return nil, fmt.Errorf("invoices %s: %w", status, err)
		}
		for _, inv := range invs {
			if inv.PaidAt == nil || *inv.PaidAt == "" {
				continue
			}
			paid, err := parseTime(*inv.PaidAt)
			if err != nil {
				return nil, fmt.Errorf("invoice %d paid_at: %w", inv.ID, err)
			}
			ref := inv.InvoiceNumber
			if ref == "" {
				ref = "ClientXCMS #" + strconv.Itoa(inv.ID)
			}
			p := finance.Payment{
				Source: src, ExternalID: strconv.Itoa(inv.ID), Date: paid, Amount: inv.Total, Currency: inv.Currency,
				Party: a.party(inv), Method: orDash(inv.Paymethod), Reference: ref, Services: a.services(inv),
				Credit: inv.Paymethod == "balance",
			}
			if !paid.Before(since) {
				out = append(out, p)
			}
			if status == "refunded" {
				when := paid
				for _, it := range inv.Items {
					if it.RefundedAt != nil {
						if t, err := parseTime(*it.RefundedAt); err == nil && t.After(when) {
							when = t
						}
					}
				}
				if when.Equal(paid) && inv.UpdatedAt != nil {
					if t, err := parseTime(*inv.UpdatedAt); err == nil {
						when = t
					}
				}
				r := p
				r.ExternalID += "-refund"
				r.Date, r.Amount = when, -inv.Total
				r.Reference = "Remboursement " + ref
				if !when.Before(since) {
					out = append(out, r)
				}
			}
		}
	}
	return out, nil
}

// Unpaid returns the invoices waiting for a payment: pending, and failed
// (a payment was tried and refused). Same key ability as Payments.
func (a *Adapter) Unpaid(ctx context.Context, loc *time.Location) ([]finance.OpenInvoice, error) {
	var out []finance.OpenInvoice
	for _, status := range []string{"pending", "failed"} {
		invs, err := fetchAll[invoice](ctx, a, "/api/application/invoices", url.Values{
			"filter[status]": {status}, "include": {"customer,items"}, "sort": {"id"},
		})
		if err != nil {
			return nil, fmt.Errorf("invoices %s: %w", status, err)
		}
		for _, inv := range invs {
			o := finance.OpenInvoice{Source: "clientxcms:" + a.name, ExternalID: strconv.Itoa(inv.ID), Party: a.party(inv),
				Reference: inv.InvoiceNumber, Amount: inv.Total /* left to pay */, Currency: inv.Currency, Services: a.services(inv)}
			if o.Reference == "" {
				o.Reference = "ClientXCMS #" + strconv.Itoa(inv.ID)
			}
			if inv.DueDate != nil && *inv.DueDate != "" {
				due, err := parseTime(*inv.DueDate)
				if err != nil {
					return nil, fmt.Errorf("invoice %d due_date: %w", inv.ID, err)
				}
				o.Due = finance.DayIn(due, loc)
			}
			out = append(out, o)
		}
	}
	return out, nil
}

func (a *Adapter) party(inv invoice) string {
	if c := inv.Customer; c != nil {
		name := strings.TrimSpace(c.Firstname + " " + c.Lastname)
		if name != "" && c.Email != "" {
			return name + " <" + c.Email + ">"
		}
		if c.Email != "" {
			return c.Email
		}
	}
	return "Client ClientXCMS #" + strconv.Itoa(inv.CustomerID)
}

// services lists the services an invoice pays for (item types service and
// renewal carry the service id in related_id).
func (a *Adapter) services(inv invoice) []string {
	var out []string
	seen := map[int]bool{}
	for _, it := range inv.Items {
		if it.RelatedID == nil || seen[*it.RelatedID] {
			continue
		}
		if it.Type == "service" || it.Type == "renewal" {
			seen[*it.RelatedID] = true
			out = append(out, a.ref(*it.RelatedID).String())
		}
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "non précisé"
	}
	return s
}
