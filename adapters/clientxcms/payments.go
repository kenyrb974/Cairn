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
	PaidAt        *string        `json:"paid_at"`
	UpdatedAt     *string        `json:"updated_at"`
	CustomerID    int            `json:"customer_id"`
	Customer      *customer      `json:"customer"`
	Items         []invoiceItem  `json:"items"`
}

// Payments returns paid invoices (and refunds) paid since the given time.
// GET /api/application/invoices?filter[status]=paid|refunded&include=customer,items
// Key ability needed: invoices:index.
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
				Source: src, ExternalID: strconv.Itoa(inv.ID), Date: paid, Amount: inv.Total,
				Party: a.party(inv), Method: orDash(inv.Paymethod), Reference: ref, Services: a.services(inv),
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
