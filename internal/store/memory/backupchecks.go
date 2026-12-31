package memory

import (
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/kenyrb974/cairn/internal/store"
)

type backupChecks struct {
	checkMu sync.Mutex
	checks  map[string]store.BackupCheck
}

func (s *backupChecks) BackupChecks(context.Context) ([]store.BackupCheck, error) {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	return slices.Collect(maps.Values(s.checks)), nil
}

func (s *backupChecks) SaveBackupCheck(_ context.Context, c store.BackupCheck) error {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	if s.checks == nil {
		s.checks = map[string]store.BackupCheck{}
	}
	s.checks[c.Target] = c
	return nil
}

func (s *backupChecks) DeleteBackupCheck(_ context.Context, target string) error {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	delete(s.checks, target)
	return nil
}
