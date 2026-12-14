package finance

import (
	"context"
	"sort"
	"sync"
)

// MemoryLedger is an in-memory LedgerStore for tests.
type MemoryLedger struct {
	mu      sync.Mutex
	entries []Entry
}

func (m *MemoryLedger) LastEntry(context.Context) (*Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.entries) == 0 {
		return nil, nil
	}
	e := m.entries[len(m.entries)-1]
	return &e, nil
}

func (m *MemoryLedger) InsertEntry(_ context.Context, e Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.entries {
		if x.Seq == e.Seq {
			return ErrSeqTaken
		}
		if e.ExternalID != "" && x.Kind == e.Kind && x.Source == e.Source && x.ExternalID == e.ExternalID {
			return ErrDuplicate
		}
	}
	m.entries = append(m.entries, e)
	return nil
}

func (m *MemoryLedger) Entries(_ context.Context, f EntryFilter) ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Entry
	for _, e := range m.entries {
		if f.Kind != "" && e.Kind != f.Kind {
			continue
		}
		if !f.From.IsZero() && e.Date.Before(f.From) || !f.To.IsZero() && e.Date.After(f.To) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, nil
}

// Tamper replaces an entry in place. Tests only: real stores cannot do it.
func (m *MemoryLedger) Tamper(seq int64, fn func(*Entry)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.entries {
		if m.entries[i].Seq == seq {
			fn(&m.entries[i])
		}
	}
}
