package automate

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Preview is what a rule would do. Nothing is sent nor written.
type Preview struct {
	Event bool
	// Objects are what a state trigger watches, now.
	Objects []PreviewObject
	// Lines are what an event trigger would have noticed, day by day.
	Lines []PreviewLine
	Days  int       // of history compared
	At    time.Time // of the inventory used; zero when it was not needed
	Match int
	// Message is an example of what would be sent, nil when nothing matches.
	Message  *Message
	Channels []string
	// Plans are the steps that would be done, for a few objects.
	Plans []PreviewPlan
}

// PreviewPlan is what the steps would do for one object.
type PreviewPlan struct {
	For   string
	Ref   string
	Else  bool
	Steps []Step
}

func (p *Preview) plan(steps []Step, n noticed, other bool) {
	if len(steps) > 0 && len(p.Plans) < maxAtOnce {
		p.Plans = append(p.Plans, PreviewPlan{n.line, n.ref, other, steps})
	}
}

type PreviewObject struct {
	Name, Value string
	Match       bool
	Unmet       bool // in this state, but the other conditions are not met
	Old         bool // the reading is too old to count
}

type PreviewLine struct {
	At   time.Time
	Text string
}

const previewDays = 7

// Preview tries a rule on what Cairn knows. history and diff find the
// events of the past days: comparing one inventory a day misses what
// appeared and ended the same day, which the console says.
func (e *Engine) Preview(ctx context.Context, r Rule, history store.InventoryHistory, diff func(old, now *core.Inventory) []protocol.Event) (Preview, error) {
	e.init()
	t, ok := TriggerByID(r.Trigger)
	if !ok {
		return Preview{}, ErrTrigger
	}
	p := Preview{Event: t.Event, Channels: r.Channels}
	if len(p.Channels) == 0 {
		p.Channels = e.Channels()
	}
	now := e.Now()
	inv, err := e.Inventory(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return p, err
	}
	run := Run{RuleName: r.Name, Note: r.Note}
	if t.Event {
		if inv == nil || history == nil {
			return p, nil
		}
		p.At = inv.CollectedAt
		newer := inv
		for day := 1; day <= previewDays; day++ {
			older, err := history.InventoryAt(ctx, inv.CollectedAt.AddDate(0, 0, -day))
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return p, err
			}
			if older == nil || !older.CollectedAt.Before(newer.CollectedAt) {
				break
			}
			p.Days = day
			name, w := Names(newer), world{inv: newer, now: newer.CollectedAt, local: newer.CollectedAt.In(e.Loc)}
			var seen []noticed
			for _, ev := range diff(older, newer) {
				if l, ref, ok := r.matches(ev, name, e.issue); ok {
					seen = append(seen, noticed{ref, l})
				}
			}
			for _, n := range seen {
				if r.holds(w, "", n.line, len(seen)) {
					p.Lines = append(p.Lines, PreviewLine{newer.CollectedAt, n.line})
					p.plan(r.Then, n, false)
				} else {
					p.plan(r.Else, n, true)
				}
			}
			newer = older
		}
		p.Match = len(p.Lines)
		for _, l := range p.Lines {
			if l.At.Equal(p.Lines[0].At) { // one message per reading
				run.Lines = append(run.Lines, l.Text)
			}
		}
	} else {
		var samples []Sample
		if t.Metric != "" && e.Samples != nil {
			if samples, err = e.Samples(ctx); err != nil {
				return p, err
			}
		} else if inv != nil {
			p.At = inv.CollectedAt
		}
		list, _ := facts(&r, t, inv, samples, now)
		w, many := world{inv, samples, now, now.In(e.Loc)}, concerned(list)
		for _, f := range list {
			o := PreviewObject{Name: f.name, Value: f.value, Match: f.on && !f.old, Old: f.old}
			if o.Match && !r.holds(w, f.ref, f.name, many) {
				o.Match, o.Unmet = false, true
				p.plan(r.Else, noticed{f.ref, f.name}, true)
			}
			if o.Match {
				p.Match++
				p.plan(r.Then, noticed{f.ref, f.name}, false)
				run.Lines = append(run.Lines, f.name+" : "+f.value)
			}
			p.Objects = append(p.Objects, o)
		}
		slices.SortStableFunc(p.Objects, func(a, b PreviewObject) int { return btoi(b.Match) - btoi(a.Match) })
	}
	if p.Match > 0 {
		m := run.Message()
		p.Message = &m
	}
	return p, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Object is something a rule can be limited to.
type Object struct{ Ref, Name string }

// Objects lists what a state trigger watches.
func (e *Engine) Objects(ctx context.Context, t Trigger) ([]Object, error) {
	e.init()
	inv, err := e.Inventory(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	var samples []Sample
	if t.Metric != "" && e.Samples != nil {
		if samples, err = e.Samples(ctx); err != nil {
			return nil, err
		}
	}
	list, _ := facts(&Rule{Threshold: 1}, t, inv, samples, e.Now())
	var out []Object
	for _, f := range list {
		out = append(out, Object{f.ref, f.name})
	}
	return out, nil
}
