package finance

import (
	"context"
	"errors"
	"slices"
	"sync"
)

// MemoryBills is an in-memory BillStore for tests.
type MemoryBills struct {
	mu    sync.Mutex
	bills []Bill
	skips []Skip
	recv  []Receivables
}

func (m *MemoryBills) InsertBill(_ context.Context, b Bill) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.bills, func(x Bill) bool { return x.ID == b.ID }) {
		return errors.New("bill id already used")
	}
	m.bills = append(m.bills, b)
	return nil
}

func (m *MemoryBills) Bills(context.Context) ([]Bill, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.bills), nil
}

func (m *MemoryBills) CloseBill(_ context.Context, id string, on Date) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.bills {
		if m.bills[i].ID == id && m.bills[i].ClosedOn == nil {
			m.bills[i].ClosedOn = &on
			return nil
		}
	}
	return ErrBillNotFound
}

func (m *MemoryBills) SaveSkip(_ context.Context, s Skip) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.skips = append(slices.DeleteFunc(m.skips, func(x Skip) bool { return x.Key == s.Key }), s)
	return nil
}

func (m *MemoryBills) DeleteSkip(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.skips = slices.DeleteFunc(m.skips, func(x Skip) bool { return x.Key == key })
	return nil
}

func (m *MemoryBills) Skips(context.Context) ([]Skip, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.skips), nil
}

func (m *MemoryBills) SaveReceivables(_ context.Context, r Receivables) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recv = append(slices.DeleteFunc(m.recv, func(x Receivables) bool { return x.Source == r.Source }), r)
	return nil
}

func (m *MemoryBills) DeleteReceivables(_ context.Context, source string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recv = slices.DeleteFunc(m.recv, func(x Receivables) bool { return x.Source == source })
	return nil
}

func (m *MemoryBills) Receivables(context.Context) ([]Receivables, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.recv), nil
}
