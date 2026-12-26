package settings

import (
	"context"
	"encoding/json"

	"github.com/kenyrb974/cairn/internal/store"
)

// KeyJobLimits holds how many long operations run at once (JobLimits).
const KeyJobLimits = "job_limits"

// JobLimits bounds the operations that weigh on the machines.
type JobLimits struct {
	Copies int `json:"copies"` // of servers: transfers, exports, ways back
}

// MaxCopies is what the console accepts. Each copy fills a disk of a node
// and crosses the network of Cairn twice.
const MaxCopies = 5

var DefaultJobLimits = JobLimits{Copies: 2}

func (l JobLimits) Valid() bool { return l.Copies >= 1 && l.Copies <= MaxCopies }

var ErrJobLimits = UserError("Nombre invalide : entre 1 et 5 copies en même temps.")

func (st *State) jobLimits(set map[string]store.Setting, bad func(string, error)) {
	st.JobLimits = DefaultJobLimits
	v, ok := set[KeyJobLimits]
	if !ok {
		return
	}
	st.JobLimitsMeta = v
	var l JobLimits
	err := json.Unmarshal([]byte(v.Value), &l)
	if err == nil && !l.Valid() {
		err = ErrJobLimits
	}
	if err != nil {
		bad(KeyJobLimits, err)
		return
	}
	st.JobLimits = l
}

// SaveJobLimits replaces the limits.
func (m *Manager) SaveJobLimits(ctx context.Context, l JobLimits, version int, by string) error {
	if !l.Valid() {
		return ErrJobLimits
	}
	return m.save(ctx, KeyJobLimits, l, nil, version, by)
}
