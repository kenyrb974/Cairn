// Package cflink links Cloudflare accounts from the console: it checks a
// token, keeps it sealed, and turns the linked accounts into sources.
package cflink

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/adapters/cloudflare"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
)

type Linker struct {
	Store store.NetworkStore
	Box   *secret.Box
	// Reserved are the names of the other sources, at the start.
	Reserved []string
	BaseURL  string // tests and demo; empty: Cloudflare

	mu sync.RWMutex // Reserved
}

// Reserve replaces the names of the other sources.
func (l *Linker) Reserve(names []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Reserved = names
}

func (l *Linker) reserved(name string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return slices.Contains(l.Reserved, name)
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

var (
	ErrName     = errors.New("invalid source name")
	ErrReserved = errors.New("name used by another source")
	ErrNoToken  = errors.New("no token")
)

// Prepare checks a token against Cloudflare and returns the account to
// add, its token sealed. Nothing is stored.
func (l *Linker) Prepare(ctx context.Context, name, token, by string, now time.Time) (store.CloudflareAccount, error) {
	var none store.CloudflareAccount
	name, token = strings.ToLower(strings.TrimSpace(name)), strings.TrimSpace(token)
	if !nameRe.MatchString(name) {
		return none, ErrName
	}
	if l.reserved(name) {
		return none, ErrReserved
	}
	if token == "" {
		return none, ErrNoToken
	}
	// Such a value cannot be a token, nor go in a header.
	if strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return none, cloudflare.ErrToken
	}
	list, err := l.Store.CloudflareAccounts(ctx)
	if err != nil {
		return none, err
	}
	if slices.ContainsFunc(list, func(a store.CloudflareAccount) bool { return a.Name == name }) {
		return none, store.ErrAccountExists
	}
	access, err := cloudflare.New(name, l.BaseURL, token, "").Check(ctx)
	if err != nil {
		return none, err
	}
	sealed, err := l.Box.Seal(token, sealContext(name))
	if err != nil {
		return none, err
	}
	return store.CloudflareAccount{Name: name, SealedToken: sealed, Accounts: access.Accounts, Zones: access.Zones,
		Tunnels: access.Tunnels, CreatedAt: now.UTC(), CreatedBy: by}, nil
}

func sealContext(name string) string { return "cloudflare:" + name }

// Collectors returns one source per linked account. An account that
// cannot be read becomes a source in error, so that it shows.
func (l *Linker) Collectors(ctx context.Context) []core.Collector {
	list, err := l.Store.CloudflareAccounts(ctx)
	if err != nil {
		return []core.Collector{broken{"cloudflare", err}}
	}
	var out []core.Collector
	for _, a := range list {
		if l.reserved(a.Name) {
			out = append(out, broken{a.Name + "-console", ErrReserved})
			continue
		}
		token, err := l.Box.Open(a.SealedToken, sealContext(a.Name))
		if err != nil {
			out = append(out, broken{a.Name, err})
			continue
		}
		out = append(out, cloudflare.New(a.Name, l.BaseURL, token, ""))
	}
	return out
}

type broken struct {
	name string
	err  error
}

func (b broken) Name() string                                   { return b.name }
func (b broken) System() string                                 { return "cloudflare" }
func (b broken) Kind() core.Kind                                { return core.KindNetwork }
func (b broken) Collect(context.Context) (*core.Partial, error) { return nil, b.err }
