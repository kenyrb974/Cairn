package extension

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// An extension that brings a billing system may also give its invoices, as
// the adapters do: the paid ones go to the receipts book, the others to what
// customers owe. It gives and never reads. They are asked for each time the
// billing is read, and one wrong invoice refuses them all: the book is
// append-only, so nothing doubtful may enter it.

const (
	maxInvoices     = 20000 // of one kind
	maxInvoicePages = 500
	maxPaidServices = 100
	maxInvoiceCents = 100_000_000 // a million euros
	invoicesTimeout = time.Minute // for one page
	refundSuffix    = "-refund"   // as the adapters: see finance.Payment
)

// books are the invoices of one extension, as a source of payments.
type books struct{ connector }

// Books are the extensions allowed to give invoices, running or not: one that
// does not answer must be seen, not forgotten.
func (s *Supervisor) Books() []finance.PaymentSource {
	s.init()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	list, err := s.Store.Extensions(ctx)
	if err != nil {
		s.Logf("extensions : factures non lues : %v", err)
	}
	var out []finance.PaymentSource
	for _, e := range list {
		if givesInvoices(e) {
			out = append(out, &books{connector{s, e.ID, PermInvoices, PermBilling}})
		}
	}
	return out
}

func givesInvoices(e store.Extension) bool {
	if !slices.ContainsFunc(provides(e), func(p part) bool { return p.perm == PermBilling }) || !slices.Contains(e.Granted, PermInvoices) {
		return false
	}
	m, err := ManifestOf(e, e.Version)
	return err == nil && slices.Contains(m.Permissions, PermInvoices)
}

// Name is that of the source of its customers and services.
func (b *books) Name() string { return b.id + billingSource }

func (b *books) ref(native string) core.SourceRef {
	return core.SourceRef{System: core.SystemExtension, Instance: b.Name(), ID: native}
}

func (b *books) source() string { return core.SystemExtension + ":" + b.Name() }

// invoices reads every page of one kind, and checks them.
func (b *books) invoices(ctx context.Context, kind string) ([]protocol.Invoice, error) {
	var out []protocol.Invoice
	seen := map[string]bool{}
	for page := 1; ; page++ {
		if page > maxInvoicePages {
			return nil, fmt.Errorf("plus de %d pages de factures", maxInvoicePages)
		}
		var got protocol.Invoices
		c, cancel := context.WithTimeout(ctx, invoicesTimeout)
		err := b.ask(c, protocol.MethodInvoices, protocol.InvoicesParams{Status: kind, Page: page}, &got)
		cancel()
		if err != nil {
			return nil, err
		}
		if len(out)+len(got.Invoices) > maxInvoices {
			return nil, fmt.Errorf("plus de %d factures", maxInvoices)
		}
		for _, i := range got.Invoices {
			if !nativeRE.MatchString(i.ID) || seen[i.ID] {
				return nil, fmt.Errorf("facture : identifiant %q invalide ou en double", cut(i.ID, 60))
			}
			seen[i.ID] = true
			if err := checkInvoice(i, kind, b.s.Now()); err != nil {
				return nil, fmt.Errorf("facture %q : %w", i.ID, err)
			}
		}
		out = append(out, got.Invoices...)
		if !got.More {
			return out, nil
		}
		if len(got.Invoices) == 0 {
			return nil, errors.New("page de factures vide alors qu'une autre est annoncée")
		}
	}
}

func checkInvoice(i protocol.Invoice, kind string, now time.Time) error {
	// A date without a value is year 1; a receipt dated later could not be
	// taken back from the book.
	past := func(t time.Time) bool { return t.Year() >= 2000 && !t.After(now.Add(ahead)) }
	paid := i.Status == "paid" || i.Status == "refunded"
	switch {
	case strings.HasSuffix(i.ID, refundSuffix):
		return fmt.Errorf("l'identifiant ne peut pas finir par %s", refundSuffix)
	case kind == protocol.InvoicesPaid && !paid:
		return fmt.Errorf("status %q, attendu paid ou refunded", cut(i.Status, 20))
	case kind == protocol.InvoicesOpen && i.Status != "open":
		return fmt.Errorf("status %q, attendu open", cut(i.Status, 20))
	case i.Currency != "EUR":
		return fmt.Errorf("currency %q : Cairn ne compte qu'en EUR", cut(i.Currency, 10))
	case i.AmountCents < 0 || i.AmountCents > maxInvoiceCents:
		return fmt.Errorf("amount_cents attendu de 0 à %d", maxInvoiceCents)
	case !paid && i.AmountCents == 0:
		return errors.New("rien à payer")
	case !nativeRE.MatchString(i.CustomerID):
		return fmt.Errorf("customer_id %q invalide", cut(i.CustomerID, 60))
	case len(i.Services) > maxPaidServices:
		return fmt.Errorf("plus de %d services", maxPaidServices)
	case paid && !past(i.PaidAt):
		return errors.New("paid_at absent ou dans le futur")
	case i.Status == "refunded" && (!past(i.RefundedAt) || i.RefundedAt.Before(i.PaidAt)):
		return errors.New("refunded_at absent, dans le futur ou avant paid_at")
	case !i.DueAt.IsZero() && (i.DueAt.Year() < 2000 || i.DueAt.Year() > 2100):
		return errors.New("due_at invalide")
	}
	for n, s := range i.Services {
		if !nativeRE.MatchString(s) || slices.Contains(i.Services[:n], s) {
			return fmt.Errorf("service %q invalide ou en double", cut(s, 60))
		}
	}
	return nil
}

// line keeps a text from an extension on one line.
func line(s string, n int) string { return cut(strings.Join(strings.Fields(s), " "), n) }

// parties names the customers, as the adapters do.
func (b *books) parties(ctx context.Context) (func(protocol.Invoice) string, error) {
	p, err := b.brought(ctx)
	if err != nil {
		return nil, fmt.Errorf("clients non lus : %w", err)
	}
	names := map[string]string{}
	for _, c := range p.Customers {
		name := line(c.Name, 120)
		switch {
		case name == "":
			name = c.Email
		case c.Email != "":
			name += " <" + c.Email + ">"
		}
		names[c.Ref.ID] = name
	}
	return func(i protocol.Invoice) string {
		if n := names[i.CustomerID]; n != "" {
			return n
		}
		if n := line(i.Customer, 200); n != "" {
			return n
		}
		return "Client #" + i.CustomerID
	}, nil
}

func (b *books) services(i protocol.Invoice) []string {
	var out []string
	for _, s := range i.Services {
		out = append(out, b.ref(s).String())
	}
	return out
}

func reference(i protocol.Invoice) string {
	if r := line(i.Reference, 100); r != "" {
		return r
	}
	return "#" + i.ID
}

// Payments are the paid invoices, and their refunds, since a time.
func (b *books) Payments(ctx context.Context, since time.Time) ([]finance.Payment, error) {
	list, err := b.invoices(ctx, protocol.InvoicesPaid)
	if err != nil {
		return nil, err
	}
	party, err := b.parties(ctx)
	if err != nil {
		return nil, err
	}
	var out []finance.Payment
	for _, i := range list {
		p := finance.Payment{Source: b.source(), ExternalID: i.ID, Date: i.PaidAt, Amount: finance.Cents(i.AmountCents),
			Party: party(i), Method: line(i.Method, 60), Reference: reference(i), Services: b.services(i)}
		if p.Method == "" {
			p.Method = "non précisé"
		}
		if !i.PaidAt.Before(since) {
			out = append(out, p)
		}
		if i.Status == "refunded" && !i.RefundedAt.Before(since) {
			p.ExternalID += refundSuffix
			p.Date, p.Amount, p.Reference = i.RefundedAt, -p.Amount, "Remboursement "+p.Reference
			out = append(out, p)
		}
	}
	return out, nil
}

// Unpaid are the invoices waiting for a payment.
func (b *books) Unpaid(ctx context.Context, loc *time.Location) ([]finance.OpenInvoice, error) {
	list, err := b.invoices(ctx, protocol.InvoicesOpen)
	if err != nil {
		return nil, err
	}
	party, err := b.parties(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]finance.OpenInvoice, 0, len(list))
	for _, i := range list {
		o := finance.OpenInvoice{Source: b.source(), ExternalID: i.ID, Party: party(i), Reference: reference(i),
			Amount: finance.Cents(i.AmountCents), Services: b.services(i)}
		if !i.DueAt.IsZero() {
			o.Due = finance.DayIn(i.DueAt, loc)
		}
		out = append(out, o)
	}
	return out, nil
}
