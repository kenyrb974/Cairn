package memory

import (
	"context"
	"slices"

	"github.com/kenyrb974/cairn/internal/store"
)

func (s *Store) Settings(context.Context) ([]store.Setting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.settings), nil
}

func (s *Store) SaveSetting(_ context.Context, v store.Setting) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.settings, func(x store.Setting) bool { return x.Key == v.Key })
	stored := 0
	if i >= 0 {
		stored = s.settings[i].Version
	}
	if stored != v.Version {
		return store.ErrSettingChanged
	}
	v.Version++
	if i < 0 {
		s.settings = append(s.settings, v)
	} else {
		s.settings[i] = v
	}
	return nil
}

func (s *Store) DeleteSetting(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.settings)
	s.settings = slices.DeleteFunc(s.settings, func(x store.Setting) bool { return x.Key == key })
	if len(s.settings) == n {
		return store.ErrNotFound
	}
	return nil
}

func (s *Store) TaskRuns(context.Context) ([]store.TaskRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.taskRuns), nil
}

func (s *Store) SaveTaskRun(_ context.Context, r store.TaskRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taskRuns = slices.DeleteFunc(s.taskRuns, func(x store.TaskRun) bool { return x.Task == r.Task })
	s.taskRuns = append(s.taskRuns, r)
	return nil
}

func (s *Store) TaskReport(_ context.Context, task string) (store.TaskReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.taskReports {
		if r.Task == task {
			return r, nil
		}
	}
	return store.TaskReport{}, store.ErrNotFound
}

func (s *Store) SaveTaskReport(_ context.Context, r store.TaskReport) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taskReports = slices.DeleteFunc(s.taskReports, func(x store.TaskReport) bool { return x.Task == r.Task })
	s.taskReports = append(s.taskReports, r)
	return nil
}
