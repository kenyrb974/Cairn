package settings

import (
	"context"
	"encoding/json"

	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/selfbackup"
	"github.com/kenyrb974/cairn/internal/store"
)

// KeySelfBackup holds for whom the backups of Cairn are encrypted, and how
// many are kept. The password itself is stored nowhere.
const KeySelfBackup = "self_backup"

var ErrKeep = UserError("Garde entre 3 et 365 sauvegardes.")

var ErrGoals = UserError("Perte acceptée : entre 1 et 744 heures. Durée de restauration : entre 1 et 1440 minutes, ou vide.")

func (st *State) selfBackup(set map[string]store.Setting, bad func(string, error)) {
	v, ok := set[KeySelfBackup]
	if !ok {
		return
	}
	st.SelfBackupMeta = v
	var b selfbackup.Setting
	if err := json.Unmarshal([]byte(v.Value), &b); err != nil {
		bad(KeySelfBackup, err)
		return
	}
	st.SelfBackup = &b
}

// SaveSelfBackup replaces the setting.
func (m *Manager) SaveSelfBackup(ctx context.Context, b selfbackup.Setting, version int, by string) error {
	if b.Keep < selfbackup.MinKeep || b.Keep > selfbackup.MaxKeep {
		return ErrKeep
	}
	if b.RPOHours < 0 || b.RPOHours > selfbackup.MaxRPOHours || b.RTOMinutes < 0 || b.RTOMinutes > selfbackup.MaxRTOMinutes {
		return ErrGoals
	}
	return m.save(ctx, KeySelfBackup, b, nil, version, by)
}

// Unreadable counts the settings whose secret does not open with box.
func Unreadable(list []store.Setting, box *secret.Box) (n int) {
	m := Manager{Box: box}
	for _, v := range list {
		if _, err := m.open(v); err != nil {
			n++
		}
	}
	return n
}
