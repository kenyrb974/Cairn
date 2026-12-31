package tasks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/expiry"
	"github.com/kenyrb974/cairn/internal/overdue"
)

// Config is tasks.json. A task that is absent or disabled does not run.
type Config struct {
	TimeZone     string      `json:"time_zone,omitempty"`   // default Europe/Paris
	ReportsDir   string      `json:"reports_dir,omitempty"` // default "reports"
	Inventory    *Spec       `json:"inventory,omitempty"`
	FinanceSync  *Spec       `json:"finance_sync,omitempty"`
	DriftReport  *Spec       `json:"drift_report,omitempty"`
	WeeklyReport *Spec       `json:"weekly_report,omitempty"`
	MonthlyFile  *Spec       `json:"monthly_file,omitempty"`  // see internal/monthly
	DuesReminder *Spec       `json:"dues_reminder,omitempty"` // bills to pay; schedule it daily
	Expiry       *ExpirySpec `json:"expiry,omitempty"`        // domain names and certificates; schedule it daily
	SelfBackup   *Spec       `json:"self_backup,omitempty"`   // Cairn itself
	RestoreTest  *Spec       `json:"restore_test,omitempty"`  // of a backup of Cairn, next to the real data
	// BackupCheck reads the last backup of each server to its end.
	BackupCheck *BackupCheckSpec `json:"backup_check,omitempty"`
	Overdue     *OverdueSpec     `json:"overdue,omitempty"`

	Loc *time.Location `json:"-"`
	// NoFiles: reports are only kept in the store (tasks set in the console).
	NoFiles bool `json:"-"`
	// QuietInventory keeps successful inventory runs out of the audit log.
	QuietInventory bool `json:"-"`
}

type Spec struct {
	Schedule string `json:"schedule"`
	Disabled bool   `json:"disabled,omitempty"`
}

// ExpirySpec is the expiry task: a schedule, and what to watch.
type ExpirySpec struct {
	Spec
	expiry.Options
}

// BackupCheckSpec: MaxGB is what one run may read, since some storages make
// people pay for it.
type BackupCheckSpec struct {
	Spec
	MaxGB int `json:"max_gb,omitempty"`
}

const (
	DefaultCheckGB = 20
	MaxCheckGB     = 2000
)

// OverdueSpec is the overdue task: a schedule, a mode and a policy.
type OverdueSpec struct {
	Spec
	// Mode is "simulation" (default: report only) or "apply".
	Mode string `json:"mode,omitempty"`
	overdue.Policy
}

const (
	ModeSimulation = "simulation"
	ModeApply      = "apply"
)

// Task names, as used in tasks.json, the audit log ("task.<name>") and
// `cairn tasks run -name`.
const (
	NameInventory    = "inventory"
	NameFinanceSync  = "finance_sync"
	NameDriftReport  = "drift_report"
	NameWeeklyReport = "weekly_report"
	NameMonthlyFile  = "monthly_file"
	NameDuesReminder = "dues_reminder"
	NameExpiry       = "expiry"
	NameSelfBackup   = "self_backup"
	NameRestoreTest  = "restore_test"
	NameBackupCheck  = "backup_check"
	NameOverdue      = "overdue"
)

// DefaultExpiry is when the expiry dates are read, unless set otherwise.
const DefaultExpiry = "daily 07:30"

// LoadConfig reads and validates tasks.json.
func LoadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read tasks: %w", err)
	}
	return ParseConfig(raw, path)
}

// ParseConfig reads and validates a configuration; name is for the errors.
func ParseConfig(raw []byte, name string) (*Config, error) {
	var c Config
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse tasks %s: %w", name, err)
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("tasks %s: %w", name, err)
	}
	return &c, nil
}

func (c *Config) validate() error {
	if c.TimeZone == "" {
		c.TimeZone = "Europe/Paris"
	}
	if c.ReportsDir == "" {
		c.ReportsDir = "reports"
	}
	loc, err := time.LoadLocation(c.TimeZone)
	if err != nil {
		return fmt.Errorf("time_zone %q: %w", c.TimeZone, err)
	}
	c.Loc = loc
	var errs []error
	for name, s := range c.specs() {
		if _, err := ParseSchedule(s.Schedule, loc); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	if e := c.Expiry; e != nil {
		e.Options.Defaults()
		if err := e.Options.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("expiry: %w", err))
		}
	}
	if b := c.BackupCheck; b != nil {
		if b.MaxGB == 0 {
			b.MaxGB = DefaultCheckGB
		}
		if b.MaxGB < 1 || b.MaxGB > MaxCheckGB {
			errs = append(errs, fmt.Errorf("backup_check: max_gb %d: want 1 to %d", b.MaxGB, MaxCheckGB))
		}
	}
	if o := c.Overdue; o != nil {
		switch o.Mode {
		case "", ModeSimulation:
			o.Mode = ModeSimulation
		case ModeApply:
		default:
			errs = append(errs, fmt.Errorf("overdue: mode %q: want %q or %q", o.Mode, ModeSimulation, ModeApply))
		}
		o.Policy.Apply = o.Mode == ModeApply
		o.Policy.Defaults()
		if err := o.Policy.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("overdue: %w", err))
		}
	}
	return errors.Join(errs...)
}

// SavesInventory reports whether an enabled task refreshes the stored
// inventory, which is what the alerts watch.
func (c *Config) SavesInventory() bool {
	m := c.specs()
	for _, name := range []string{NameInventory, NameDriftReport, NameWeeklyReport} {
		if _, ok := m[name]; ok {
			return true
		}
	}
	return false
}

// EnabledTasks lists the names of the tasks that run.
func (c *Config) EnabledTasks() []string { return slices.Sorted(maps.Keys(c.specs())) }

// specs returns the enabled tasks by name.
func (c *Config) specs() map[string]Spec {
	m := map[string]Spec{}
	add := func(name string, s *Spec) {
		if s != nil && !s.Disabled {
			m[name] = *s
		}
	}
	add(NameInventory, c.Inventory)
	add(NameFinanceSync, c.FinanceSync)
	add(NameDriftReport, c.DriftReport)
	add(NameWeeklyReport, c.WeeklyReport)
	add(NameMonthlyFile, c.MonthlyFile)
	add(NameDuesReminder, c.DuesReminder)
	if c.Expiry != nil {
		add(NameExpiry, &c.Expiry.Spec)
	}
	add(NameSelfBackup, c.SelfBackup)
	add(NameRestoreTest, c.RestoreTest)
	if c.BackupCheck != nil {
		add(NameBackupCheck, &c.BackupCheck.Spec)
	}
	if c.Overdue != nil {
		add(NameOverdue, &c.Overdue.Spec)
	}
	return m
}
