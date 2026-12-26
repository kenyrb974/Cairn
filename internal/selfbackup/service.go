package selfbackup

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

// Setting is what an administrator chose in the console.
type Setting struct {
	Recipient
	Keep  int       `json:"keep"` // backups kept in the folder
	Since time.Time `json:"since"`
}

// Limits of Setting.Keep.
const (
	MinKeep     = 3
	MaxKeep     = 365
	DefaultKeep = 14
)

// ErrNoPassword: nothing says yet for whom to encrypt.
var ErrNoPassword = errors.New("choisis d'abord le mot de passe des sauvegardes, dans la console, page Sauvegarde de Cairn")

// Service makes the backups of a running Cairn.
type Service struct {
	Folder  *Folder
	Setting func() *Setting // nil when none was chosen
	Content func() (Content, error)

	running atomic.Bool
}

// Running: one is being made in this process.
func (s *Service) Running() bool { return s.running.Load() }

// Run makes a backup, checks it, then deletes the ones in excess. An old
// one is never deleted when the new one failed.
func (s *Service) Run(ctx context.Context) (string, error) { return s.RunWith(ctx, nil) }

// RunWith is Run, and tells progress how many parts are done.
func (s *Service) RunWith(ctx context.Context, progress func(done, total int)) (string, error) {
	set := s.Setting()
	if set == nil {
		return "", ErrNoPassword
	}
	if !s.running.CompareAndSwap(false, true) {
		return "", ErrBusy
	}
	defer s.running.Store(false)
	c, err := s.Content()
	if err != nil {
		return "", err
	}
	c.Progress = progress
	b, sum, err := s.Folder.Create(ctx, set.Recipient, c)
	if err != nil {
		return "", err
	}
	done := fmt.Sprintf("%s, relue et complète : %d documents, %d fichier(s)", b.Name, sum.Total(), len(sum.Files)+sum.Extensions)
	n, err := s.Folder.Prune(set.Keep)
	if n > 0 {
		done += fmt.Sprintf(" ; %d ancienne(s) supprimée(s)", n)
	}
	if err != nil {
		return done, fmt.Errorf("anciennes sauvegardes non supprimées : %w", err)
	}
	return done, nil
}
