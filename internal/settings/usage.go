package settings

import (
	"context"
	"encoding/json"

	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
)

// KeyUsageLimits holds when a machine is to be watched (metrics.Limits).
const KeyUsageLimits = "usage_limits"

var ErrLimits = UserError("Seuil invalide : entre 50 et 100 % pour le processeur, la mémoire et le disque, entre 1 et 180 jours pour un disque bientôt plein, entre 30 et 110 °C pour les températures. Laisse vide pour ne pas surveiller.")

func (st *State) usageLimits(set map[string]store.Setting, bad func(string, error)) {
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
