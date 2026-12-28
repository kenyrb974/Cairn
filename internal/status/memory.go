package status

import (
	"context"
	"maps"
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
	times      []Times
	files      []IncidentFile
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

func (m *MemoryStatus) AddTimes(_ context.Context, took map[string]time.Duration, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	day, hour := HourOf(at)
	for id, d := range took {
		i := slices.IndexFunc(m.times, func(t Times) bool { return t.Component == id && t.Day.Equal(day) })
		if i < 0 {
			i = len(m.times)
			m.times = append(m.times, Times{Component: id, Day: day, Hours: map[string]Took{}})
		}
		v := m.times[i].Hours[hour]
		m.times[i].Hours[hour] = Took{v.Count + 1, v.Micros + d.Microseconds()}
	}
	return nil
}

func (m *MemoryStatus) Times(_ context.Context, since time.Time) ([]Times, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Times
	for _, t := range m.times {
		if t.Day.Add(24 * time.Hour).After(since) {
			t.Hours = maps.Clone(t.Hours)
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *MemoryStatus) IncidentFiles(context.Context) ([]IncidentFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.files), nil
}

func (m *MemoryStatus) IncidentFile(_ context.Context, id string) (IncidentFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.files {
		if f.ID == id {
			return f, nil
		}
	}
	return IncidentFile{ID: id}, nil
}

func (m *MemoryStatus) SaveIncidentFile(_ context.Context, f IncidentFile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.files, func(x IncidentFile) bool { return x.ID == f.ID })
	if i < 0 && f.Version != 0 || i >= 0 && m.files[i].Version != f.Version {
		return ErrFileChanged
	}
	f.Version++
	if i < 0 {
		m.files = append(m.files, f)
	} else {
		m.files[i] = f
	}
	return nil
}

func (m *MemoryStatus) SetNoticeMachine(_ context.Context, id, ref string, hit bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.notices {
		if n := &m.notices[i]; n.ID == id {
			n.Machines = slices.DeleteFunc(slices.Clone(n.Machines), func(x string) bool { return x == ref })
			if hit {
				n.Machines = append(n.Machines, ref)
			}
			return nil
		}
	}
	return ErrNoNotice
}
