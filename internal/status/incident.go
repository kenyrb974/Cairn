package status

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// IncidentFile is what the team keeps about an incident, next to its notice:
// internal notes, review and follow-up. It lives apart from the
// notice so that nothing in it can reach the public page.
type IncidentFile struct {
	ID      string     `json:"id" bson:"id"` // of the notice
	Version int        `json:"version" bson:"version"`
	Notes   []Note     `json:"notes,omitempty" bson:"notes,omitempty"`
	Review  Review     `json:"review" bson:"review"`
	Actions []FollowUp `json:"actions,omitempty" bson:"actions,omitempty"`
}

// NoteAlert marks a note written by Cairn when the team's alert channels
// were told; its Body is empty.
const NoteAlert = "alert"

// Note is a dated internal remark. Notes are only added.
type Note struct {
	At   time.Time `json:"at" bson:"at"`
	By   string    `json:"by" bson:"by"`
	Kind string    `json:"kind,omitempty" bson:"kind,omitempty"`
	Body string    `json:"body,omitempty" bson:"body,omitempty"`
}

// Review is the postmortem. DoneAt is set once the team calls it finished.
type Review struct {
	Cause     string     `json:"cause,omitempty" bson:"cause,omitempty"`
	Detection string     `json:"detection,omitempty" bson:"detection,omitempty"`
	Fix       string     `json:"fix,omitempty" bson:"fix,omitempty"`
	Lessons   string     `json:"lessons,omitempty" bson:"lessons,omitempty"`
	By        string     `json:"by,omitempty" bson:"by,omitempty"`
	At        *time.Time `json:"at,omitempty" bson:"at,omitempty"`
	DoneAt    *time.Time `json:"done_at,omitempty" bson:"done_at,omitempty"`
}

// FollowUp is something to do so that it does not happen again.
type FollowUp struct {
	ID     string     `json:"id" bson:"id"`
	Text   string     `json:"text" bson:"text"`
	By     string     `json:"by" bson:"by"`
	At     time.Time  `json:"at" bson:"at"`
	DoneAt *time.Time `json:"done_at,omitempty" bson:"done_at,omitempty"`
	DoneBy string     `json:"done_by,omitempty" bson:"done_by,omitempty"`
}

// IncidentStore keeps the incident files.
type IncidentStore interface {
	IncidentFiles(ctx context.Context) ([]IncidentFile, error)
	// IncidentFile returns an empty file (Version 0) when none is saved.
	IncidentFile(ctx context.Context, id string) (IncidentFile, error)
	// SaveIncidentFile writes f if the stored version is still f.Version (0:
	// none yet) and stores it as f.Version+1; ErrFileChanged otherwise.
	SaveIncidentFile(ctx context.Context, f IncidentFile) error
	// SetNoticeMachine adds a machine to what a notice is about, or takes it
	// away, also once it is closed: who was hit is often known afterwards.
	SetNoticeMachine(ctx context.Context, id, ref string, hit bool) error
}

var ErrNoNotice = errors.New("cette annonce n'existe plus")

var ErrFileChanged = errors.New("ce dossier a été modifié entre-temps : recharge la page")

// Limits of an incident file, so that its document stays small.
const (
	maxNotes   = 500
	maxActions = 100
)

// EditFile changes the file of an incident, starting again when somebody
// else saved it in between: for changes that add up, such as a note.
func EditFile(ctx context.Context, st IncidentStore, id string, change func(*IncidentFile) error) error {
	for range 5 {
		f, err := st.IncidentFile(ctx, id)
		if err != nil {
			return err
		}
		if err := change(&f); err != nil {
			return err
		}
		if err := st.SaveIncidentFile(ctx, f); !errors.Is(err, ErrFileChanged) {
			return err
		}
	}
	return ErrFileChanged
}

func (f *IncidentFile) AddNote(n Note) error {
	if n.Kind == "" {
		if err := text("Note", n.Body, true); err != nil {
			return err
		}
	}
	if len(f.Notes) >= maxNotes {
		return fmt.Errorf("Note : %d au plus par incident", maxNotes)
	}
	f.Notes = append(slices.Clone(f.Notes), n)
	return nil
}

func (f *IncidentFile) AddAction(a FollowUp) error {
	if err := line("Action", a.Text, true); err != nil {
		return err
	}
	if len(f.Actions) >= maxActions {
		return fmt.Errorf("Action : %d au plus par incident", maxActions)
	}
	f.Actions = append(slices.Clone(f.Actions), a)
	return nil
}

var errNoAction = errors.New("Action : introuvable")

// SetAction ticks an action, or opens it again.
func (f *IncidentFile) SetAction(id string, done bool, by string, at time.Time) error {
	i := slices.IndexFunc(f.Actions, func(a FollowUp) bool { return a.ID == id })
	if i < 0 {
		return errNoAction
	}
	f.Actions = slices.Clone(f.Actions)
	f.Actions[i].DoneAt, f.Actions[i].DoneBy = nil, ""
	if done {
		f.Actions[i].DoneAt, f.Actions[i].DoneBy = &at, by
	}
	return nil
}

// Validate checks a review; done asks for at least a cause.
func (r Review) Validate() error {
	if err := first(text("Cause", r.Cause, false), text("Comment on l'a su", r.Detection, false), text("Ce qui a réglé le problème", r.Fix, false),
		text("Ce qu'on change", r.Lessons, false)); err != nil {
		return err
	}
	if r.DoneAt != nil && r.Cause == "" {
		return errors.New("Cause : à remplir pour terminer le bilan")
	}
	return nil
}

// Started reports whether something was written in the review.
func (r Review) Started() bool { return r.Cause+r.Detection+r.Fix+r.Lessons != "" }

// StateChange is a moment when what Cairn measured became something else.
type StateChange struct {
	At        time.Time
	Component string
	State     State
}

// StateChanges lists, oldest first, the changes measured on some components
// between two moments. A silence longer than MaxGap shows as Unknown: what
// happened then is not known.
func StateChanges(periods []Period, components []string, from, to, now time.Time) []StateChange {
	var out []StateChange
	for _, id := range components {
		list := of(periods, id)
		for i, p := range list {
			if i == 0 || list[i-1].State != p.State || p.From.Sub(list[i-1].To) > MaxGap {
				if i > 0 {
					out = append(out, StateChange{p.From, id, p.State})
				}
			}
			next := now
			if i+1 < len(list) {
				next = list[i+1].From
			}
			if next.Sub(p.To) > MaxGap && p.State != Unknown {
				out = append(out, StateChange{p.To, id, Unknown})
			}
		}
	}
	out = slices.DeleteFunc(out, func(c StateChange) bool { return c.At.Before(from) || c.At.After(to) })
	slices.SortStableFunc(out, func(a, b StateChange) int { return a.At.Compare(b.At) })
	return out
}

// of keeps the periods of one component, oldest first.
func of(periods []Period, component string) []Period {
	var out []Period
	for _, p := range periods {
		if p.Component == component {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b Period) int { return a.From.Compare(b.From) })
	return out
}

// Outage is a measured outage that no incident tells about. Components
// down at the same time are one outage.
type Outage struct {
	Components []string
	From, To   time.Time
	Ongoing    bool
}

// Undeclared finds the outages of at least min that ended after since and
// that no incident covers.
func Undeclared(periods []Period, components []Component, notices []Notice, since, now time.Time, min time.Duration) []Outage {
	var all []Outage
	for _, c := range components {
		if c.Target == TargetManual { // down only when declared
			continue
		}
		var runs []Outage
		for _, p := range of(periods, c.ID) {
			if p.State != Down {
				continue
			}
			if n := len(runs); n > 0 && p.From.Sub(runs[n-1].To) <= MaxGap {
				runs[n-1].To = p.To
				continue
			}
			runs = append(runs, Outage{Components: []string{c.ID}, From: p.From, To: p.To})
		}
		for _, o := range runs {
			o.Ongoing = now.Sub(o.To) <= MaxGap
			if o.To.Sub(o.From) >= min && o.To.After(since) && !told(notices, c.ID, o.From, o.To, now) {
				all = append(all, o)
			}
		}
	}
	slices.SortStableFunc(all, func(a, b Outage) int { return a.From.Compare(b.From) })
	var out []Outage
	for _, o := range all {
		if n := len(out); n > 0 && !o.From.After(out[n-1].To) {
			last := &out[n-1]
			if !slices.Contains(last.Components, o.Components[0]) {
				last.Components = append(last.Components, o.Components...)
			}
			if o.To.After(last.To) {
				last.To = o.To
			}
			last.Ongoing = last.Ongoing || o.Ongoing
			continue
		}
		out = append(out, o)
	}
	slices.Reverse(out) // newest first
	return out
}

// told reports whether an incident on the component overlaps the span.
func told(notices []Notice, component string, from, to, now time.Time) bool {
	return slices.ContainsFunc(notices, func(n Notice) bool {
		if n.Kind != KindIncident || !slices.Contains(n.Components, component) {
			return false
		}
		end := now
		if e := n.End(); e != nil {
			end = *e
		}
		return n.StartsAt.Before(to) && end.After(from)
	})
}
