package core

import (
	"context"
	"slices"
)

// Setup is what a panel knows of a server besides its files. A variable may
// hold a password: values are never shown nor logged.
type Setup struct {
	Variables []Variable
	Schedules []Schedule
}

// Variable is a startup variable.
type Variable struct {
	Key      string
	Value    string
	Editable bool // by the key Cairn uses
}

// Schedule is a planned task of the panel.
type Schedule struct {
	ID         string
	Name       string
	Cron       Cron
	Active     bool
	OnlyOnline bool // skipped while the server is stopped
	Tasks      []ScheduleTask
}

type Cron struct{ Minute, Hour, DayOfMonth, Month, DayOfWeek string }

type ScheduleTask struct {
	Action   string // command, power, backup
	Payload  string
	Offset   int  // seconds after the previous one
	Continue bool // even if it failed
}

// Same compares what schedules do, not whether they are paused.
func (s Schedule) Same(o Schedule) bool {
	return s.Name == o.Name && s.Cron == o.Cron && s.OnlyOnline == o.OnlyOnline && slices.Equal(s.Tasks, o.Tasks)
}

// Tuned is a Source that also gives the setup of its server.
type Tuned interface {
	Setup(ctx context.Context) (Setup, error)
}

// Tuner is a Place whose setup can be changed.
type Tuner interface {
	Tuned
	SetVariable(ctx context.Context, key, value string) error
	// AddSchedule creates a paused one. When it fails halfway, it removes
	// what it had made.
	AddSchedule(ctx context.Context, s Schedule) (id string, err error)
	// StartSchedule ends the pause of the one s.ID names.
	StartSchedule(ctx context.Context, s Schedule) error
	// DeleteSchedule is not an error when it is already gone.
	DeleteSchedule(ctx context.Context, id string) error
}
