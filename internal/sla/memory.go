package sla

import (
	"context"
	"slices"
	"sync"
	"time"
)

// MemorySLA is an in-memory Store for tests.
type MemorySLA struct {
	mu          sync.Mutex
	commitments []Commitment
	exclusions  []Exclusion
}

func (m *MemorySLA) SLACommitments(context.Context) ([]Commitment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.commitments), nil
}

func (m *MemorySLA) SaveSLACommitment(_ context.Context, c Commitment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.IndexFunc(m.commitments, func(x Commitment) bool { return x.ID == c.ID })
	if i < 0 && c.Version != 0 || i >= 0 && m.commitments[i].Version != c.Version {
		return ErrChanged
	}
	c.Version++
	if i < 0 {
		m.commitments = append(m.commitments, c)
	} else {
		m.commitments[i] = c
	}
	return nil
}

func (m *MemorySLA) SLAExclusions(context.Context) ([]Exclusion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.exclusions), nil
}

func (m *MemorySLA) InsertSLAExclusion(_ context.Context, e Exclusion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exclusions = append(m.exclusions, e)
	return nil
}

func (m *MemorySLA) RemoveSLAExclusion(_ context.Context, id, by string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.exclusions {
		if e := &m.exclusions[i]; e.ID == id && e.RemovedAt == nil {
			e.RemovedAt, e.RemovedBy = &at, by
			return nil
		}
	}
	return ErrNoExclusion
}
