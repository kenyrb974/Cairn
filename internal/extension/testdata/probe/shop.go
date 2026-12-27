package main

import (
	"context"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/sdk"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// A small billing system with a DNS. Service "3" and record "r2" refuse every
// order, record "r3" says yes and does nothing.
var books = struct {
	sync.Mutex
	status  map[string]string
	records map[string]string
}{status: map[string]string{"1": "active", "2": "active", "3": "active"}, records: map[string]string{"r1": "203.0.113.9", "r2": "203.0.113.9", "r3": "203.0.113.9"}}

func shop() *protocol.Collected {
	books.Lock()
	defer books.Unlock()
	due := time.Now().AddDate(0, 0, 10)
	c := &protocol.Collected{
		Servers:   []protocol.CollectedServer{{ID: "101", Name: "own"}},
		Customers: []protocol.CollectedCustomer{{ID: "c1", Name: "Alice", Email: "alice@example.net"}},
		Services: []protocol.CollectedService{
			{ID: "1", CustomerID: "c1", Name: "game", Status: books.status["1"], DueDate: due, Server: "pterodactyl:eu:5"},
			{ID: "2", CustomerID: "c1", Name: "bot", Status: books.status["2"], DueDate: due, ServerID: "101"},
			{ID: "3", CustomerID: "c1", Name: "stubborn", Status: books.status["3"], DueDate: due, Server: "pterodactyl:eu:6"},
		},
		Zones: []protocol.CollectedZone{{Name: "example.net"}},
	}
	for _, id := range []string{"r1", "r2", "r3"} {
		c.Zones[0].Records = append(c.Zones[0].Records, protocol.CollectedRecord{ID: id, Type: "A", Name: id + ".example.net", Value: books.records[id]})
	}
	return c
}

// invoices has two pages of paid ones. Bob left, the list no longer has him.
func invoices(_ context.Context, _ *sdk.Cairn, p protocol.InvoicesParams) (*protocol.Invoices, error) {
	at := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	inv := func(id, status string) protocol.Invoice {
		return protocol.Invoice{ID: id, Reference: "F-" + id, CustomerID: "c1", Services: []string{"1"}, AmountCents: 1250, Currency: "EUR", Status: status, Method: "card"}
	}
	switch {
	case p.Status == protocol.InvoicesOpen:
		i := inv("13", "open")
		i.DueAt = at.AddDate(0, 1, 0)
		return &protocol.Invoices{Invoices: []protocol.Invoice{i}}, nil
	case p.Page == 1:
		i := inv("11", "paid")
		i.PaidAt = at
		return &protocol.Invoices{Invoices: []protocol.Invoice{i}, More: true}, nil
	}
	i := inv("12", "refunded")
	i.PaidAt, i.RefundedAt, i.CustomerID, i.Customer, i.Services = at, at.AddDate(0, 0, 2), "c0", "Bob\nOld", nil
	return &protocol.Invoices{Invoices: []protocol.Invoice{i}}, nil
}

func setStatus(to string) func(context.Context, *sdk.Cairn, string) error {
	return func(_ context.Context, _ *sdk.Cairn, service string) error {
		if service == "3" {
			return sdk.Refused("paid by hand")
		}
		books.Lock()
		defer books.Unlock()
		books.status[service] = to
		return nil
	}
}

func init() {
	connector.Invoices = invoices
	connector.Suspend, connector.Unsuspend = setStatus("suspended"), setStatus("active")
	connector.Service = func(_ context.Context, _ *sdk.Cairn, service string) (string, error) {
		books.Lock()
		defer books.Unlock()
		return books.status[service], nil
	}
	connector.SetRecord = func(_ context.Context, _ *sdk.Cairn, p protocol.RecordParams) error {
		if p.Record == "r2" || p.Type != "A" || p.Name != p.Record+".example.net" || p.Zone != "example.net" {
			return sdk.Refused("locked")
		}
		books.Lock()
		defer books.Unlock()
		if p.Record == "r1" {
			books.records[p.Record] = p.To.Value
		}
		return nil
	}
}
