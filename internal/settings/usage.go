package settings

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
)

// KeyUsageLimits holds when a machine is to be watched (metrics.Limits).
const KeyUsageLimits = "usage_limits"

// limitsPrefix starts the key of the limits of one machine; its reference
// follows.
const limitsPrefix = KeyUsageLimits + ":"

// OwnLimits are the limits of one machine, whatever those of the others.
type OwnLimits struct {
	Name   string         `json:"name"` // when they were saved
	Limits metrics.Limits `json:"limits"`

	Meta store.Setting `json:"-"`
}

var ErrLimits = UserError("Seuil invalide : entre 50 et 100 % pour le processeur, la mémoire et le disque, entre 1 et 180 jours pour les prévisions, entre 30 et 110 °C pour les températures. Laisse vide pour ne pas surveiller.")

func (st *State) usageLimits(list []store.Setting, set map[string]store.Setting, bad func(string, error)) {
	st.sharedLimits(set, bad)
	st.OwnLimits = map[string]OwnLimits{}
	for _, v := range list {
		ref, ok := strings.CutPrefix(v.Key, limitsPrefix)
		if !ok {
			continue
		}
		o := OwnLimits{Limits: st.UsageLimits, Meta: v}
		err := json.Unmarshal([]byte(v.Value), &o)
		if err == nil && !o.Limits.Valid() {
			err = ErrLimits
		}
		if err != nil {
			bad(v.Key, err)
			continue
		}
		st.OwnLimits[ref] = o
	}
}

// LimitSet gives the limits of every machine.
func (st *State) LimitSet() metrics.LimitSet {
	set := metrics.LimitSet{All: st.UsageLimits, Own: map[string]metrics.Limits{}}
	for ref, o := range st.OwnLimits {
		set.Own[ref] = o.Limits
	}
	return set
}

func (st *State) sharedLimits(set map[string]store.Setting, bad func(string, error)) {
	st.UsageLimits = metrics.DefaultLimits
	v, ok := set[KeyUsageLimits]
	if !ok {
		return
	}
	st.UsageLimitsMeta = v
	// A limit that did not exist when they were saved keeps its default.
	l := metrics.DefaultLimits
	err := json.Unmarshal([]byte(v.Value), &l)
	if err == nil && !l.Valid() {
		err = ErrLimits
	}
	if err != nil {
		bad(KeyUsageLimits, err)
		return
	}
	st.UsageLimits = l
}

// SaveUsageLimits replaces the limits.
func (m *Manager) SaveUsageLimits(ctx context.Context, l metrics.Limits, version int, by string) error {
	if !l.Valid() {
		return ErrLimits
	}
	return m.save(ctx, KeyUsageLimits, l, nil, version, by)
}

// SaveOwnLimits gives a machine its own limits.
func (m *Manager) SaveOwnLimits(ctx context.Context, ref, name string, l metrics.Limits, version int, by string) error {
	if !l.Valid() {
		return ErrLimits
	}
	return m.save(ctx, limitsPrefix+ref, OwnLimits{Name: name, Limits: l}, nil, version, by)
}

// RemoveOwnLimits gives a machine the limits of the others again.
func (m *Manager) RemoveOwnLimits(ctx context.Context, ref string) error {
	return m.Remove(ctx, limitsPrefix+ref)
}
