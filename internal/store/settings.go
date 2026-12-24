package store

import (
	"context"
	"errors"
	"time"
)

// Setting is one setting entered in the console: a source, an alert
// channel, the tasks or the finance settings (see package settings).
type Setting struct {
	Key   string `json:"key" bson:"key"`     // unique, e.g. "source:eu"
	Value string `json:"value" bson:"value"` // JSON, never a secret
	// Sealed holds the secrets, encrypted (package secret) before they get
	// here: the store never sees them in clear.
	Sealed string `json:"-" bson:"sealed,omitempty"`
	// Version grows at each change, so that two administrators do not
	// overwrite each other.
	Version   int       `json:"version" bson:"version"`
	UpdatedAt time.Time `json:"updated_at" bson:"updated_at"`
	UpdatedBy string    `json:"updated_by" bson:"updated_by"`
}

// TaskRun is the last run of a scheduled task, and its last report.
type TaskRun struct {
	Task    string    `json:"task" bson:"task"` // unique
	Start   time.Time `json:"start" bson:"start"`
	End     time.Time `json:"end" bson:"end"`
	OK      bool      `json:"ok" bson:"ok"`
	Summary string    `json:"summary" bson:"summary"`
}

type TaskReport struct {
	Task string    `json:"task" bson:"task"` // unique
	At   time.Time `json:"at" bson:"at"`
	Text string    `json:"text" bson:"text"`
}

// SettingsStore keeps what administrators set in the console.
type SettingsStore interface {
	Settings(ctx context.Context) ([]Setting, error)
	// SaveSetting writes s if the stored version is still s.Version (0: it
	// must not exist yet), and stores it as s.Version+1. ErrSettingChanged
	// otherwise.
	SaveSetting(ctx context.Context, s Setting) error
	DeleteSetting(ctx context.Context, key string) error // ErrNotFound
}

// TaskRunStore remembers the runs across restarts.
type TaskRunStore interface {
	TaskRuns(ctx context.Context) ([]TaskRun, error)
	SaveTaskRun(ctx context.Context, r TaskRun) error
	TaskReport(ctx context.Context, task string) (TaskReport, error) // ErrNotFound
	SaveTaskReport(ctx context.Context, r TaskReport) error
}

var ErrSettingChanged = errors.New("this setting was changed in the meantime")
