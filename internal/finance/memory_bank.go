package finance

import (
	"context"
	"slices"
	"sync"
)

// MemoryBank is an in-memory BankStore for tests.
type MemoryBank struct {
	mu  sync.Mutex
	txs []BankTx
}

func (m *MemoryBank) SaveBankTxs(_ context.Context, txs []BankTx) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, t := range txs {
		if !slices.ContainsFunc(m.txs, func(x BankTx) bool { return x.Key == t.Key }) {
			m.txs = append(m.txs, t)
			n++
		}
	}
	return n, nil
}

func (m *MemoryBank) BankTxs(context.Context) ([]BankTx, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.txs), nil
}

func (m *MemoryBank) IgnoreBankTx(_ context.Context, key, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.txs {
		if m.txs[i].Key == key {
			m.txs[i].Ignored = reason
			return nil
		}
	}
	return ErrBankTxNotFound
}

func (m *MemoryBank) DeleteBankImport(_ context.Context, id string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.txs)
	m.txs = slices.DeleteFunc(m.txs, func(t BankTx) bool { return t.Import == id })
	return n - len(m.txs), nil
}
