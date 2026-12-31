package automate

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

// Status is what became of a message.
type Status string

const (
	Pending  Status = "pending"  // being sent
	Sent     Status = "sent"     // every channel took it
	Partial  Status = "partial"  // some channels did
	Failed   Status = "failed"   // none did
	Observed Status = "observed" // the rule only observes
	Held     Status = "held"     // too many messages in an hour
)

// Run is one line of the history: what a rule noticed and what it sent.
type Run struct {
	ID       string    `json:"id" bson:"_id"`
	Rule     string    `json:"rule" bson:"rule"`
	RuleName string    `json:"rule_name" bson:"rule_name"` // a removed rule keeps its history
	Trigger  string    `json:"trigger" bson:"trigger"`
	At       time.Time `json:"at" bson:"at"`
	Lines    []string  `json:"lines" bson:"lines"`
	Over     bool      `json:"over,omitempty" bson:"over,omitempty"`         // back to normal
	Reminder bool      `json:"reminder,omitempty" bson:"reminder,omitempty"` // it still lasts
	Step     bool      `json:"step,omitempty" bson:"step,omitempty"`         // sent by a step
	Said     []string  `json:"said,omitempty" bson:"said,omitempty"`         // about the steps
	Note     string    `json:"note,omitempty" bson:"note,omitempty"`
	Runbook  string    `json:"runbook,omitempty" bson:"runbook,omitempty"` // title of the one opened, empty when none was
	Use      string    `json:"use,omitempty" bson:"use,omitempty"`         // where it is followed
	Status   Status    `json:"status" bson:"status"`
	SentTo   []string  `json:"sent_to,omitempty" bson:"sent_to,omitempty"`
	Left     []string  `json:"left,omitempty" bson:"left,omitempty"` // channels that did not take it
	Tries    int       `json:"tries,omitempty" bson:"tries,omitempty"`
	NextTry  time.Time `json:"next_try,omitzero" bson:"next_try,omitempty"`
}

// Watch is what a rule knows of one object.
type Watch struct {
	Name  string    `json:"name" bson:"name"`
	Since time.Time `json:"since,omitzero" bson:"since,omitempty"` // true since; zero: false
	Clear time.Time `json:"clear,omitzero" bson:"clear,omitempty"` // false again since, after a message
	Last  time.Time `json:"last" bson:"last"`                      // last reading used
	Told  time.Time `json:"told,omitzero" bson:"told,omitempty"`   // last message; zero: none
	Else  bool      `json:"else,omitempty" bson:"else,omitempty"`  // Told is when the "else" steps began
}

// Memory is what a rule knows, kept across restarts.
type Memory struct {
	Rule string `json:"rule" bson:"_id"`
	Key  string `json:"key" bson:"key"` // see Rule.watchKey
	// Watches is a list, not a map: references hold characters that
	// MongoDB does not want in field names.
	Watches []Watched `json:"watches" bson:"watches"`
}

type Watched struct {
	Ref   string `json:"ref" bson:"ref"`
	Watch `bson:",inline"`
}

// HistoryAge is how long runs are kept.
const HistoryAge = 90 * 24 * time.Hour

// Store keeps the rules, their memory and their history.
type Store interface {
	AutomationRules(ctx context.Context) ([]Rule, error) // by name
	// SaveAutomationRule writes r if the stored version is still r.Version
	// (0: it must not exist), as r.Version+1. store.ErrSettingChanged otherwise.
	SaveAutomationRule(ctx context.Context, r Rule) error
	DeleteAutomationRule(ctx context.Context, id string) error // with its memory; store.ErrNotFound
	AutomationMemory(ctx context.Context) ([]Memory, error)
	SaveAutomationMemory(ctx context.Context, m Memory) error
	SaveAutomationRun(ctx context.Context, r Run) error // replaces the run of the same ID
	// AutomationRuns lists the newest first; rule and status may be empty.
	AutomationRuns(ctx context.Context, rule string, status Status, limit int) ([]Run, error)
	// SaveAutomationFlow writes f if the stored version is still f.Version
	// (0: it must not exist), as f.Version+1. store.ErrConflict otherwise.
	SaveAutomationFlow(ctx context.Context, f Flow) error
	// AutomationFlows lists the newest first; rule and state may be empty,
	// since zero.
	AutomationFlows(ctx context.Context, rule, state string, since time.Time, limit int) ([]Flow, error)
	AutomationFlow(ctx context.Context, id string) (Flow, error) // store.ErrNotFound
}

// MemoryRules is a Store for tests; the zero value is ready.
type MemoryRules struct {
	mu     sync.Mutex
	rules  []Rule
	memory []Memory
	runs   []Run
	flows  []Flow
}

func (s *MemoryRules) AutomationRules(context.Context) ([]Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.rules), nil
}

func (s *MemoryRules) SaveAutomationRule(_ context.Context, r Rule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, stored := slices.IndexFunc(s.rules, func(x Rule) bool { return x.ID == r.ID }), 0
	if i >= 0 {
		stored = s.rules[i].Version
	}
	if stored != r.Version {
		return store.ErrSettingChanged
	}
	r.Version++
	if i < 0 {
		s.rules = append(s.rules, r)
	} else {
		s.rules[i] = r
	}
	return nil
}

func (s *MemoryRules) DeleteAutomationRule(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.rules)
	s.rules = slices.DeleteFunc(s.rules, func(x Rule) bool { return x.ID == id })
	s.memory = slices.DeleteFunc(s.memory, func(x Memory) bool { return x.Rule == id })
	if len(s.rules) == n {
		return store.ErrNotFound
	}
	return nil
}

func (s *MemoryRules) AutomationMemory(context.Context) ([]Memory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.memory), nil
}

func (s *MemoryRules) SaveAutomationMemory(_ context.Context, m Memory) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.memory = append(slices.DeleteFunc(s.memory, func(x Memory) bool { return x.Rule == m.Rule }), m)
	return nil
}

func (s *MemoryRules) SaveAutomationRun(_ context.Context, r Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.runs, func(x Run) bool { return x.ID == r.ID }); i >= 0 {
		s.runs[i] = r
	} else {
		s.runs = append(s.runs, r)
	}
	return nil
}

func (s *MemoryRules) AutomationRuns(_ context.Context, rule string, status Status, limit int) ([]Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Run
	for i := len(s.runs) - 1; i >= 0 && len(out) < limit; i-- {
		if r := s.runs[i]; (rule == "" || r.Rule == rule) && (status == "" || r.Status == status) {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b Run) int { return b.At.Compare(a.At) })
	return out, nil
}

func (s *MemoryRules) SaveAutomationFlow(_ context.Context, f Flow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, stored := slices.IndexFunc(s.flows, func(x Flow) bool { return x.ID == f.ID }), 0
	if i >= 0 {
		stored = s.flows[i].Version
	}
	if stored != f.Version {
		return store.ErrConflict
	}
	f.Version++
	f.Steps = slices.Clone(f.Steps)
	if i < 0 {
		s.flows = append(s.flows, f)
	} else {
		s.flows[i] = f
	}
	return nil
}

func (s *MemoryRules) AutomationFlows(_ context.Context, rule, state string, since time.Time, limit int) ([]Flow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Flow
	for i := len(s.flows) - 1; i >= 0 && len(out) < limit; i-- {
		if f := s.flows[i]; (rule == "" || f.Rule == rule) && (state == "" || f.State == state) && !f.At.Before(since) {
			f.Steps = slices.Clone(f.Steps)
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, func(a, b Flow) int { return b.At.Compare(a.At) })
	return out, nil
}

func (s *MemoryRules) AutomationFlow(_ context.Context, id string) (Flow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.flows {
		if f.ID == id {
			f.Steps = slices.Clone(f.Steps)
			return f, nil
		}
	}
	return Flow{}, store.ErrNotFound
}
