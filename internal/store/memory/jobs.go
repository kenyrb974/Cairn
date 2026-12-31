package memory

import (
	"context"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

func cloneJob(j store.Job) store.Job {
	j.Steps = slices.Clone(j.Steps)
	return j
}

func (s *Store) job(id string) (*store.Job, error) {
	i := slices.IndexFunc(s.jobs, func(j store.Job) bool { return j.ID == id })
	if i < 0 {
		return nil, store.ErrNotFound
	}
	return &s.jobs[i], nil
}

func (s *Store) AddJob(_ context.Context, j store.Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = append(s.jobs, cloneJob(j))
	return nil
}

func (s *Store) JobByID(_ context.Context, id string) (store.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.job(id)
	if err != nil {
		return store.Job{}, err
	}
	return cloneJob(*j), nil
}

func (s *Store) Jobs(_ context.Context, limit int) ([]store.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.Job
	for _, j := range slices.Backward(s.jobs) {
		out = append(out, cloneJob(j))
	}
	slices.SortStableFunc(out, func(a, b store.Job) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out[:min(limit, len(out))], nil
}

func (s *Store) OpenJobs(context.Context) ([]store.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.Job
	for _, j := range s.jobs {
		if j.Open() {
			out = append(out, cloneJob(j))
		}
	}
	slices.SortStableFunc(out, func(a, b store.Job) int { return a.QueuedAt.Compare(b.QueuedAt) })
	return out, nil
}

func (s *Store) StartJob(_ context.Context, id string, at time.Time) (store.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.job(id)
	if err != nil || j.State != store.JobQueued {
		return store.Job{}, store.ErrConflict
	}
	j.State, j.StartedAt = store.JobRunning, &at
	return cloneJob(*j), nil
}

func (s *Store) SaveJob(_ context.Context, n store.Job) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.job(n.ID)
	if err != nil || j.State != store.JobRunning || n.StartedAt != nil && j.StartedAt != nil && !n.StartedAt.Equal(*j.StartedAt) {
		return "", store.ErrConflict
	}
	j.Steps, j.State, j.EndedAt, j.Cuts, j.Error = slices.Clone(n.Steps), n.State, n.EndedAt, n.Cuts, n.Error
	return j.CancelBy, nil
}

func (s *Store) CancelJob(_ context.Context, id, by string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.job(id)
	if err != nil {
		return err
	}
	switch {
	case j.State == store.JobQueued:
		j.State, j.EndedAt = store.JobCanceled, &at
	case j.State != store.JobRunning || j.CancelBy != "":
		return store.ErrConflict
	}
	j.CancelBy = by
	return nil
}

func (s *Store) ResumeJob(_ context.Context, id, by string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.job(id)
	if err != nil {
		return err
	}
	if j.Open() || j.State == store.JobDone {
		return store.ErrConflict
	}
	j.State, j.By, j.QueuedAt, j.CancelBy, j.Error, j.Cuts, j.EndedAt = store.JobQueued, by, at, "", "", 0, nil
	return nil
}
