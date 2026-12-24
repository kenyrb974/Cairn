package status

import (
	"context"
	"slices"
	"sync"
	"time"
)

// MemoryStatus is an in-memory Store for tests.
type MemoryStatus struct {
	mu         sync.Mutex
	page       *Page
	components []Component
	notices    []Notice
	periods    []Period
}

func (m *MemoryStatus) StatusPage(context.Context) (Page, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.page == nil {
		return Page{Title: DefaultTitle}, nil
	}
	return *m.page, nil
}

func (m *MemoryStatus) SaveStatusPage(_ context.Context, p Page) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.page = &p
	return nil
}

func (m *MemoryStatus) StatusComponents(context.Context) ([]Component, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.components), nil
}

func (m *MemoryStatus) SaveStatusComponent(_ context.Context, c Component) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := slices.IndexFunc(m.components, func(x Component) bool { return x.ID == c.ID }); i >= 0 {
		m.components[i] = c
		return nil
	}
	m.components = append(m.components, c)
	return nil
}

func (m *MemoryStatus) InsertNotice(_ context.Context, n Notice) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notices = append(m.notices, n)
	return nil
}

func (m *MemoryStatus) Notices(context.Context) ([]Notice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(m.notices)
	slices.SortStableFunc(out, func(a, b Notice) int { return b.StartsAt.Compare(a.StartsAt) })
	return out, nil
}

func (m *MemoryStatus) ChangeNotice(_ context.Context, id string, c NoticeChange) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.notices {
		if m.notices[i].ID == id && m.notices[i].ClosedAt == nil {
			m.notices[i].apply(c)
			return nil
		}
	}
	return ErrClosed
}

func (m *MemoryStatus) LastPeriod(_ context.Context, component string) (*Period, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var last *Period
	for _, p := range m.periods {
		if p.Component == component && (last == nil || p.From.After(last.From)) {
			last = &p
		}
	}
	return last, nil
}

func (m *MemoryStatus) InsertPeriod(_ context.Context, p Period) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.periods = append(m.periods, p)
	return nil
}

func (m *MemoryStatus) ExtendPeriod(_ context.Context, p Period, to time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.periods {
		x := &m.periods[i]
		if x.Component == p.Component && x.From.Equal(p.From) && to.After(x.To) {
			x.To = to
		}
	}
	return nil
}

func (m *MemoryStatus) Periods(_ context.Context, since time.Time) ([]Period, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Period
	for _, p := range m.periods {
		if p.To.After(since) {
			out = append(out, p)
		}
	}
	return out, nil
}
