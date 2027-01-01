// Package memory is an in-memory Store for tests. Nothing survives the
// process: never use it for real actions.
package memory

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/capacity"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/growth"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/sla"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

type Store struct {
	finance.MemoryLedger
	finance.MemoryBills
	finance.MemoryBank
	status.MemoryStatus
	sla.MemorySLA
	tenant.MemoryStore
	automate.MemoryRules
	growth.Memory
	capacity.MemoryMarks
	extensions
	transfers
	exports
	runbooks
	brands
	agents
	netguards
	restoreTests
	backupChecks
	consoleSessions
	mu     sync.Mutex
	invs   []*core.Inventory
	audit  []store.AuditEvent
	tokens []store.APIToken
	users  []store.User

	cloudflare []store.CloudflareAccount
	hostLinks  []store.HostLink

	settings    []store.Setting
	taskRuns    []store.TaskRun
	taskReports []store.TaskReport
	expiries    []store.Expiry
	usage       []metrics.Sample
	stops       []metrics.Stop
	aiUses      []store.AIUse
	jobs        []store.Job
}

func New() *Store { return &Store{} }

func (s *Store) SaveInventory(_ context.Context, inv *core.Inventory) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invs = append(s.invs, snapshot(inv))
	return nil
}

func (s *Store) LatestInventory(context.Context) (*core.Inventory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.invs) == 0 {
		return nil, store.ErrNotFound
	}
	return s.invs[len(s.invs)-1], nil
}

func (s *Store) InventoryTime(ctx context.Context) (time.Time, error) {
	inv, err := s.LatestInventory(ctx)
	if err != nil {
		return time.Time{}, err
	}
	return inv.CollectedAt, nil
}

func (s *Store) AppendAudit(_ context.Context, e store.AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit = append(s.audit, e)
	return nil
}

func (s *Store) ListAudit(_ context.Context, f store.AuditFilter) ([]store.AuditEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.AuditEvent
	for _, e := range s.audit {
		if f.Actor != "" && e.Actor != f.Actor || f.Target != "" && e.Target != f.Target {
			continue
		}
		if f.Step != "" && e.Step != f.Step {
			continue
		}
		if !f.Since.IsZero() && e.Time.Before(f.Since) || !f.Until.IsZero() && e.Time.After(f.Until) {
			continue
		}
		out = append(out, e)
	}
	slices.Reverse(out) // newest first, also among events of the same instant
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (s *Store) Close(context.Context) error { return nil }

func (s *Store) CreateToken(_ context.Context, t store.APIToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.tokens {
		if x.ID == t.ID {
			return errors.New("token id already used")
		}
	}
	s.tokens = append(s.tokens, t)
	return nil
}

func (s *Store) TokenByID(_ context.Context, id string) (store.APIToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tokens {
		if t.ID == id {
			return t, nil
		}
	}
	return store.APIToken{}, store.ErrNotFound
}

func (s *Store) ListTokens(context.Context) ([]store.APIToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]store.APIToken(nil), s.tokens...), nil
}

func (s *Store) RevokeToken(_ context.Context, id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.tokens {
		if s.tokens[i].ID == id {
			if s.tokens[i].RevokedAt == nil {
				s.tokens[i].RevokedAt = &at
			}
			return nil
		}
	}
	return store.ErrNotFound
}

func (s *Store) CreateUser(_ context.Context, u store.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.users {
		if x.Name == u.Name {
			return store.ErrUserExists
		}
	}
	s.users = append(s.users, u)
	return nil
}

func (s *Store) UserByName(_ context.Context, name string) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if u.Name == name {
			return u, nil
		}
	}
	return store.User{}, store.ErrNotFound
}

func (s *Store) ListUsers(context.Context) ([]store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]store.User(nil), s.users...), nil
}

func (s *Store) SetPassword(_ context.Context, name, hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].Name == name {
			s.users[i].PasswordHash = hash
			return nil
		}
	}
	return store.ErrNotFound
}

func (s *Store) DisableUser(_ context.Context, name string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].Name == name {
			if s.users[i].DisabledAt == nil {
				s.users[i].DisabledAt = &at
			}
			return nil
		}
	}
	return store.ErrNotFound
}

func (s *Store) SetRoles(_ context.Context, name string, roles []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].Name == name {
			s.users[i].Roles = slices.Clone(roles)
			return nil
		}
	}
	return store.ErrNotFound
}

func (s *Store) SetTOTP(_ context.Context, name, secret string, since *time.Time, recovery []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].Name == name {
			u := &s.users[i]
			u.TOTPSecret, u.TOTPSince, u.RecoveryCodes, u.TOTPLastStep = secret, since, slices.Clone(recovery), 0
			return nil
		}
	}
	return store.ErrNotFound
}

func (s *Store) SealTOTP(_ context.Context, name, old, sealed string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].Name == name && s.users[i].TOTPSecret == old {
			s.users[i].TOTPSecret = sealed
		}
	}
	return nil
}

func (s *Store) UseTOTPStep(_ context.Context, name string, step int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].Name == name {
			if s.users[i].TOTPLastStep >= step {
				return false, nil
			}
			s.users[i].TOTPLastStep = step
			return true, nil
		}
	}
	return false, store.ErrNotFound
}

func (s *Store) UseRecoveryCode(_ context.Context, name, hash string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].Name == name {
			u := &s.users[i]
			if j := slices.Index(u.RecoveryCodes, hash); j >= 0 {
				u.RecoveryCodes = slices.Delete(slices.Clone(u.RecoveryCodes), j, j+1)
				return true, nil
			}
			return false, nil
		}
	}
	return false, store.ErrNotFound
}

func (s *Store) UserByIdentity(_ context.Context, issuer, subject string) (store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if i, ok := u.Identity(issuer); ok && i.Subject == subject {
			return u, nil
		}
	}
	return store.User{}, store.ErrNotFound
}

func (s *Store) AddIdentity(_ context.Context, name string, id store.Identity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := -1
	for i, u := range s.users {
		held, ok := u.Identity(id.Issuer)
		if ok && (u.Name == name || held.Subject == id.Subject) {
			return store.ErrIdentityTaken
		}
		if u.Name == name {
			at = i
		}
	}
	if at < 0 {
		return store.ErrNotFound
	}
	s.users[at].Identities = append(slices.Clone(s.users[at].Identities), id)
	return nil
}

func (s *Store) RemoveIdentity(_ context.Context, name, issuer string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.users {
		if s.users[i].Name == name {
			s.users[i].Identities = slices.DeleteFunc(slices.Clone(s.users[i].Identities), func(x store.Identity) bool { return x.Issuer == issuer })
			return nil
		}
	}
	return store.ErrNotFound
}

// snapshot is what a database would keep: its lists are its own.
func snapshot(inv *core.Inventory) *core.Inventory {
	out := *inv
	v := reflect.ValueOf(&out).Elem()
	for i := range v.NumField() {
		if f := v.Field(i); f.Kind() == reflect.Slice && !f.IsNil() && f.CanSet() {
			own := reflect.MakeSlice(f.Type(), f.Len(), f.Len())
			reflect.Copy(own, f)
			f.Set(own)
		}
	}
	return &out
}
