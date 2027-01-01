package store

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Runbook is what the team does when something happens, step by step.
// Cairn runs none of it: a person follows it, and Cairn keeps the trace.
type Runbook struct {
	ID    string `bson:"_id"`
	Rev   int    `bson:"rev"`
	Title string `bson:"title"`
	When  string `bson:"when,omitempty"` // in which case, for a person
	// Codes are the rules of the anomalies it answers (package drift).
	Codes     []string      `bson:"codes,omitempty"`
	Steps     []RunbookStep `bson:"steps"`
	By        string        `bson:"by"`
	UpdatedAt time.Time     `bson:"updated_at"`
}

type RunbookStep struct {
	Text string `bson:"text"`
	Link string `bson:"link,omitempty"` // a page of Cairn ("/…") or https
}

// RunbookUse is one time a runbook was followed. It keeps the steps as they
// were on that day.
type RunbookUse struct {
	ID        string     `bson:"_id"`
	Rev       int        `bson:"rev"`
	Runbook   string     `bson:"runbook"`
	Title     string     `bson:"title"`
	About     string     `bson:"about,omitempty"` // what it was for
	Steps     []UseStep  `bson:"steps"`
	By        string     `bson:"by"`
	StartedAt time.Time  `bson:"started_at"`
	EndedAt   *time.Time `bson:"ended_at,omitempty"`
	EndedBy   string     `bson:"ended_by,omitempty"`
	Solved    bool       `bson:"solved,omitempty"` // when ended
	Note      string     `bson:"note,omitempty"`   // what to remember
	// Opened by an automation: its rule, and the area About talks about,
	// which the reader must have too.
	Rule string `bson:"rule,omitempty"`
	Perm string `bson:"perm,omitempty"`
}

// UseOf starts following r.
func UseOf(r Runbook) RunbookUse {
	u := RunbookUse{Runbook: r.ID, Title: r.Title}
	for _, s := range r.Steps {
		u.Steps = append(u.Steps, UseStep{RunbookStep: s})
	}
	return u
}

type UseStep struct {
	RunbookStep `bson:",inline"`
	State       string     `bson:"state,omitempty"` // "", UseDone or UseSkipped
	Note        string     `bson:"note,omitempty"`
	By          string     `bson:"by,omitempty"`
	At          *time.Time `bson:"at,omitempty"`
}

// States of a step a person answered.
const (
	UseDone    = "done"
	UseSkipped = "skipped"
)

// Left counts the steps nobody answered.
func (u RunbookUse) Left() (n int) {
	for _, s := range u.Steps {
		if s.State == "" {
			n++
		}
	}
	return n
}

const maxRunbookSteps = 50

// ParseSteps reads one step per line. A line that ends with an address
// gets it as a link.
func ParseSteps(text string) ([]RunbookStep, error) {
	var out []RunbookStep
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		st := RunbookStep{Text: line}
		if i := strings.LastIndexAny(line, " \t"); i > 0 && safeLink(line[i+1:]) {
			st = RunbookStep{Text: strings.TrimSpace(line[:i]), Link: line[i+1:]}
		}
		if utf8.RuneCountInString(line) > 500 {
			return nil, errors.New("Étapes : 500 caractères au plus par ligne")
		}
		out = append(out, st)
	}
	if len(out) == 0 || len(out) > maxRunbookSteps {
		return nil, errors.New("Étapes : de 1 à 50, une par ligne")
	}
	return out, nil
}

// safeLink: a page of this console, or an https address.
func safeLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || strings.Contains(raw, `\`) {
		return false
	}
	if u.Scheme == "" {
		return strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && len(raw) > 1
	}
	return u.Scheme == "https" && u.Host != ""
}

// Text gives back what ParseSteps read.
func (r Runbook) Text() string {
	var b strings.Builder
	for _, s := range r.Steps {
		b.WriteString(strings.TrimSpace(s.Text+" "+s.Link) + "\n")
	}
	return b.String()
}

// Answers reports whether it is for a rule.
func (r Runbook) Answers(code string) bool { return slices.Contains(r.Codes, code) }

// RunbookStore keeps the runbooks and their uses. A save replaces the one
// that still has the same Rev, a new one having Rev 0; else ErrConflict.
type RunbookStore interface {
	Runbooks(ctx context.Context) ([]Runbook, error) // by title
	RunbookByID(ctx context.Context, id string) (Runbook, error)
	SaveRunbook(ctx context.Context, r Runbook) error
	DeleteRunbook(ctx context.Context, id string) error               // its uses stay
	RunbookUses(ctx context.Context, limit int) ([]RunbookUse, error) // newest first
	RunbookUse(ctx context.Context, id string) (RunbookUse, error)
	// OpenRunbookUse is the one an automation opened that nobody ended.
	OpenRunbookUse(ctx context.Context, rule, runbook string) (RunbookUse, error)
	SaveRunbookUse(ctx context.Context, u RunbookUse) error
}
