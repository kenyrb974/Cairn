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
	// Goals: how many hours of changes may be lost (RPO; 0: DefaultRPO), and
	// how many minutes putting the data back may take (RTO; 0: no goal).
	RPOHours   int `json:"rpo_hours,omitempty"`
	RTOMinutes int `json:"rto_minutes,omitempty"`
}

// RPO is how old the last backup may be.
func (s Setting) RPO() time.Duration {
	if s.RPOHours <= 0 {
		return DefaultRPO
	}
	return time.Duration(s.RPOHours) * time.Hour
}

// RTO is how long a restore may take, 0 without a goal.
func (s Setting) RTO() time.Duration { return time.Duration(s.RTOMinutes) * time.Minute }

// DefaultRPO suits a backup every night, one of which may fail.
const DefaultRPO = 48 * time.Hour

// Limits of the goals.
const (
	MaxRPOHours   = 24 * 31
	MaxRTOMinutes = 24 * 60
)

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
	// Trial starts a restore that is only tried (nil: this Cairn cannot).
	Trial func(ctx context.Context) (Trial, error)
	// Tested keeps the result of a try.
	Tested func(ctx context.Context, r Tested) error

	running atomic.Bool
}

// Running: one is being made in this process.
func (s *Service) Running() bool { return s.running.Load() }

// Run makes a backup, checks it, then deletes the ones in excess. An old
// one is never deleted when the new one failed.
func (s *Service) Run(ctx context.Context) (string, error) { return s.RunWith(ctx, nil) }

// RunWith is Run, and tells progress how many parts are done.
func (s *Service) RunWith(ctx context.Context, progress func(done, total int)) (string, error) {
	return s.run(ctx, progress, nil)
}

// run makes a backup, then hands it and its key to after.
func (s *Service) run(ctx context.Context, progress func(done, total int), after func(Info, []byte) error) (string, error) {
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
	b, sum, key, err := s.Folder.create(ctx, set.Recipient, c, "")
	if err != nil {
		return "", err
	}
	done := fmt.Sprintf("%s, relue et complète : %d documents, %d fichier(s)", b.Name, sum.Total(), len(sum.Files)+sum.Extensions)
	n, err := s.Folder.Prune(set.Keep)
	if n > 0 {
		done += fmt.Sprintf(" ; %d ancienne(s) supprimée(s)", n)
	}
	if err != nil {
		err = fmt.Errorf("anciennes sauvegardes non supprimées : %w", err)
	}
	if err == nil && after != nil {
		err = after(b, key)
	}
	return done, err
}
