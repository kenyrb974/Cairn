// Package sla compares the measured availability with what a hoster
// promised. It works on the periods of the status page (package status):
// only what was measured or declared counts, and the rest is shown as
// "not measured", never as available.
package sla

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/status"
)

// Full is a target of 100 %. Targets are in thousandths of a percent, so
// that 99.95 % is exact: 99950.
const Full = 100_000

// Commitment is an availability promised each calendar month, on each of
// its components.
type Commitment struct {
	ID         string   `json:"id" bson:"id"`
	Version    int      `json:"version" bson:"version"`
	Name       string   `json:"name" bson:"name"`
	Target     int      `json:"target" bson:"target"`
	Components []string `json:"components" bson:"components"`
	// Products it is promised to, as named by the billing; empty: all.
	Products []string `json:"products,omitempty" bson:"products,omitempty"`
	// Maintenance leaves planned maintenance out of the count, when it was
	// announced publicly NoticeHours ahead (0: any planned maintenance).
	// Otherwise it counts as an outage: Cairn does not measure during it.
	Maintenance bool `json:"maintenance_excluded" bson:"maintenance_excluded"`
	NoticeHours int  `json:"notice_hours" bson:"notice_hours"`
	// Degraded counts a degraded service as an outage.
	Degraded bool `json:"degraded_counts" bson:"degraded_counts"`
	// Declared counts an incident from the start written in it, even when
	// Cairn measured something else before it was declared.
	Declared bool `json:"declared_counts" bson:"declared_counts"`
	// Public shows the name, the target and the result of the month on the
	// status page.
	Public    bool       `json:"public,omitempty" bson:"public,omitempty"`
	Since     time.Time  `json:"since" bson:"since"`
	Until     *time.Time `json:"until,omitempty" bson:"until,omitempty"`
	CreatedAt time.Time  `json:"created_at" bson:"created_at"`
	CreatedBy string     `json:"created_by" bson:"created_by"`
}

// Exclusion is a span left out of the count, with its reason. It is never
// deleted: a removed one no longer counts but stays on record.
type Exclusion struct {
	ID         string     `json:"id" bson:"id"`
	Commitment string     `json:"commitment" bson:"commitment"`
	Components []string   `json:"components,omitempty" bson:"components,omitempty"` // empty: all
	From       time.Time  `json:"from" bson:"from"`
	To         time.Time  `json:"to" bson:"to"`
	Reason     string     `json:"reason" bson:"reason"`
	CreatedAt  time.Time  `json:"created_at" bson:"created_at"`
	CreatedBy  string     `json:"created_by" bson:"created_by"`
	RemovedAt  *time.Time `json:"removed_at,omitempty" bson:"removed_at,omitempty"`
	RemovedBy  string     `json:"removed_by,omitempty" bson:"removed_by,omitempty"`
}

// Store keeps the commitments and their exclusions.
type Store interface {
	SLACommitments(ctx context.Context) ([]Commitment, error) // oldest first
	// SaveSLACommitment writes c if the stored version is still c.Version
	// (0: none yet) and stores it as c.Version+1; ErrChanged otherwise.
	SaveSLACommitment(ctx context.Context, c Commitment) error
	SLAExclusions(ctx context.Context) ([]Exclusion, error) // oldest first
	InsertSLAExclusion(ctx context.Context, e Exclusion) error
	// RemoveSLAExclusion marks it removed; ErrNoExclusion when it is unknown
	// or already removed.
	RemoveSLAExclusion(ctx context.Context, id, by string, at time.Time) error
}

// The errors below are shown as they are in the console, in French.
var (
	ErrChanged     = errors.New("cet engagement a été modifié entre-temps : recharge la page")
	ErrNoExclusion = errors.New("cette exclusion est inconnue ou déjà retirée")
)

const (
	maxName   = 120
	maxReason = 500
	maxNotice = 24 * 60
)

// ParseTarget reads "99,9" or "99.95 %".
func ParseTarget(s string) (int, error) {
	bad := errors.New("Disponibilité promise : un pourcentage entre 50 et 100, trois décimales au plus")
	s = strings.ReplaceAll(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%")), ",", ".")
	whole, dec, _ := strings.Cut(s, ".")
	if whole == "" || len(whole) > 3 || len(dec) > 3 || strings.Trim(whole+dec, "0123456789") != "" {
		return 0, bad
	}
	n, err := strconv.Atoi(whole + dec + strings.Repeat("0", 3-len(dec)))
	if err != nil || n < Full/2 || n > Full {
		return 0, bad
	}
	return n, nil
}

// Percent writes thousandths of a percent, at least with two decimals.
func Percent(n int) string {
	s := fmt.Sprintf("%d,%03d", n/1000, n%1000)
	return strings.TrimSuffix(s, "0") + " %"
}

func (c Commitment) Validate(known []status.Component) error {
	switch {
	case c.Name == "" || strings.ContainsAny(c.Name, "\r\n"):
		return errors.New("Nom : à remplir, sur une ligne")
	case utf8.RuneCountInString(c.Name) > maxName:
		return fmt.Errorf("Nom : %d caractères au plus", maxName)
	case c.Target < Full/2 || c.Target > Full:
		return errors.New("Disponibilité promise : un pourcentage entre 50 et 100, trois décimales au plus")
	case len(c.Components) == 0:
		return errors.New("Ce qui est couvert : choisis au moins un composant")
	case c.NoticeHours < 0 || c.NoticeHours > maxNotice:
		return fmt.Errorf("Délai d'annonce : entre 0 et %d heures", maxNotice)
	case c.Since.IsZero():
		return errors.New("Depuis le : à remplir")
	}
	for _, id := range c.Components {
		if !slices.ContainsFunc(known, func(k status.Component) bool { return k.ID == id }) {
			return errors.New("Ce qui est couvert : un composant n'existe plus")
		}
	}
	return nil
}

func (e Exclusion) Validate(c Commitment, now time.Time) error {
	switch {
	case e.Reason == "":
		return errors.New("Raison : à remplir, elle apparaît dans le rapport")
	case utf8.RuneCountInString(e.Reason) > maxReason:
		return fmt.Errorf("Raison : %d caractères au plus", maxReason)
	case e.From.IsZero() || e.To.IsZero():
		return errors.New("Début et fin : à remplir")
	case !e.To.After(e.From):
		return errors.New("Fin : elle doit être après le début")
	case e.To.After(now):
		return errors.New("Fin : pas dans le futur. Pour des travaux à venir, planifie une maintenance")
	}
	for _, id := range e.Components {
		if !slices.Contains(c.Components, id) {
			return errors.New("Composant : il n'est pas couvert par cet engagement")
		}
	}
	return nil
}

// Class of a span of time in a report.
type Class string

const (
	Up          Class = "up"
	Down        Class = "down"
	Degraded    Class = "degraded" // counted as available
	Maintenance Class = "maintenance"
	Excluded    Class = "excluded"
	Unmeasured  Class = "unmeasured"
)

// Span is a part of the window in one class.
type Span struct {
	Class    Class
	From, To time.Time
	Notice   string // the incident or maintenance behind it, if any
	Reason   string // of an exclusion
	// Late: a maintenance that counts as an outage.
	Late bool
	// Declared: an outage known from an incident only, not measured.
	Declared bool
}

func (s Span) Length() time.Duration { return s.To.Sub(s.From) }

// Verdict on one component and one month.
type Verdict string

const (
	Kept       Verdict = "kept"       // even if all that was not measured was an outage
	Missed     Verdict = "missed"     // certain, whatever was not measured
	Incomplete Verdict = "incomplete" // not enough was measured to tell
	Nothing    Verdict = "nothing"    // no time to count
)

// Result is the count of one component over one window.
type Result struct {
	From, To time.Time // the part of the month under the commitment
	Ongoing  bool      // the window is not over

	Up, Down, Unmeasured, Excluded, Maintenance time.Duration
	Degraded, Declared                          time.Duration // parts of Up and of Down

	Allowed time.Duration // outage time the target leaves for the window
	Verdict Verdict
	Spans   []Span // everything but Up, oldest first
}

// Measured is the time the availability is computed on.
func (r Result) Measured() time.Duration { return r.Up + r.Down }

// Availability is the share of measured time without an outage, in
// thousandths of a percent, rounded down. False when nothing was measured.
func (r Result) Availability() (int, bool) { return share(r.Up, r.Measured()) }

// Worst is the availability if all that was not measured was an outage.
func (r Result) Worst() (int, bool) { return share(r.Up, r.Measured()+r.Unmeasured) }

// Coverage is the share of the time to count that was measured.
func (r Result) Coverage() (int, bool) { return share(r.Measured(), r.Measured()+r.Unmeasured) }

// Left is the outage time still allowed; negative when exceeded.
func (r Result) Left() time.Duration { return r.Allowed - r.Down }

func share(part, all time.Duration) (int, bool) {
	if all <= 0 {
		return 0, false
	}
	return int(math.Floor(float64(part) / float64(all) * Full)), true
}

// Month is the window of a calendar month.
func Month(t time.Time, loc *time.Location) (from, to time.Time) {
	y, m, _ := t.In(loc).Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, loc), time.Date(y, m+1, 1, 0, 0, 0, 0, loc)
}

// overlay is a notice or an exclusion that applies to a component.
type overlay struct {
	from, to time.Time
	kind     Class // Excluded, Maintenance, Down, Degraded
	late     bool
	id, why  string
}

func (o overlay) covers(t time.Time) bool { return !t.Before(o.from) && t.Before(o.to) }

// Compute counts one component over [from, to). periods may hold other
// components. A component without a measure (target "manual") is only known
// when an incident says so: the rest of its time is not measured.
func Compute(c Commitment, comp status.Component, periods []status.Period, notices []status.Notice, exclusions []Exclusion, from, to, now time.Time) Result {
	if c.Since.After(from) {
		from = c.Since
	}
	for _, end := range []*time.Time{c.Until, comp.RemovedAt} {
		if end != nil && end.Before(to) {
			to = *end
		}
	}
	r := Result{From: from, To: to}
	if !to.After(from) {
		r.To, r.Verdict = from, Nothing
		return r
	}
	end := to
	if now.Before(to) {
		r.Ongoing, end = true, now
	}

	var overlays []overlay
	for _, e := range exclusions {
		if e.RemovedAt == nil && e.Commitment == c.ID && (len(e.Components) == 0 || slices.Contains(e.Components, comp.ID)) {
			overlays = append(overlays, overlay{from: e.From, to: e.To, kind: Excluded, why: e.Reason})
		}
	}
	for _, n := range notices {
		if !slices.Contains(n.Components, comp.ID) {
			continue
		}
		o := overlay{from: n.StartsAt, to: end, id: n.ID}
		if e := n.End(); e != nil {
			o.to = *e
		}
		switch {
		case n.Kind == status.KindMaintenance:
			o.kind = Maintenance
			notice := n.StartsAt.Sub(n.CreatedAt)
			o.late = !c.Maintenance || c.NoticeHours > 0 && (!n.Public || notice < time.Duration(c.NoticeHours)*time.Hour)
			if n.CreatedAt.After(o.from) { // nothing planned before it was written
				o.from = n.CreatedAt
			}
		case n.Kind == status.KindIncident && c.Declared && n.Impact == status.Down:
			o.kind = Down
		case n.Kind == status.KindIncident && c.Declared && n.Impact == status.Degraded:
			o.kind = Degraded
		default:
			continue
		}
		overlays = append(overlays, o)
	}

	var own []status.Period
	for _, p := range periods {
		if p.Component == comp.ID && p.To.After(from) && p.From.Before(end) {
			own = append(own, p)
		}
	}
	slices.SortFunc(own, func(a, b status.Period) int { return a.From.Compare(b.From) })
	// The time since the last measure goes to its state, as status.Record
	// will note at the next one.
	if n := len(own); r.Ongoing && n > 0 && own[n-1].To.Before(end) && end.Sub(own[n-1].To) <= status.MaxGap {
		own[n-1].To = end
	}

	cuts := []time.Time{from, end}
	cut := func(ts ...time.Time) {
		for _, t := range ts {
			if t.After(from) && t.Before(end) {
				cuts = append(cuts, t)
			}
		}
	}
	for _, p := range own {
		cut(p.From, p.To)
	}
	for _, o := range overlays {
		cut(o.from, o.to)
	}
	slices.SortFunc(cuts, time.Time.Compare)

	next := 0 // first period that starts after the current moment
	for i := 0; i+1 < len(cuts); i++ {
		at, until := cuts[i], cuts[i+1]
		if !until.After(at) {
			continue
		}
		for next < len(own) && !own[next].From.After(at) {
			next++
		}
		measured := status.Unknown
		if next > 0 && own[next-1].To.After(at) {
			measured = own[next-1].State // the most recent measure wins
		}
		if comp.Target == status.TargetManual && measured == status.Operational {
			measured = status.Unknown // nobody looked
		}
		r.add(classify(c, measured, overlays, at, until))
	}

	r.Allowed = time.Duration(float64(to.Sub(from)-r.Excluded-r.Maintenance) * float64(Full-c.Target) / Full).Truncate(time.Second)
	switch {
	case to.Sub(from)-r.Excluded-r.Maintenance <= 0:
		r.Verdict = Nothing
	case r.Down > r.Allowed:
		r.Verdict = Missed
	case r.Down+r.Unmeasured <= r.Allowed:
		r.Verdict = Kept
	default:
		r.Verdict = Incomplete
	}
	return r
}

// classify gives the class of [at, until), during which nothing changes.
// An exclusion wins, then a maintenance, then what an incident declares,
// then the measure.
func classify(c Commitment, measured status.State, overlays []overlay, at, until time.Time) Span {
	s := Span{From: at, To: until}
	find := func(kind Class) *overlay {
		for i := range overlays {
			if overlays[i].kind == kind && overlays[i].covers(at) {
				return &overlays[i]
			}
		}
		return nil
	}
	maintenance := func(o *overlay) Span {
		s.Class, s.Notice, s.Late = Maintenance, o.id, o.late
		if o.late {
			s.Class = Down
		}
		return s
	}
	if o := find(Excluded); o != nil {
		s.Class, s.Reason = Excluded, o.why
		return s
	}
	// Among several maintenances, one that does not count is enough.
	var hit *overlay
	for i := range overlays {
		if o := &overlays[i]; o.kind == Maintenance && o.covers(at) && (hit == nil || hit.late && !o.late) {
			hit = o
		}
	}
	if hit != nil {
		return maintenance(hit)
	}
	if o := find(Down); o != nil {
		s.Class, s.Notice, s.Declared = Down, o.id, measured != status.Down
		return s
	}
	degraded := func(id string, declared bool) Span {
		s.Class, s.Notice, s.Declared = Degraded, id, declared
		if c.Degraded {
			s.Class = Down
		}
		return s
	}
	if o := find(Degraded); o != nil && measured != status.Down {
		return degraded(o.id, measured != status.Degraded)
	}
	switch measured {
	case status.Operational:
		s.Class = Up
	case status.Down:
		s.Class = Down
	case status.Degraded:
		return degraded("", false)
	case status.Maintenance:
		// States are noted each minute: the measure outlives the notice by
		// up to a minute. That tail follows its maintenance.
		for i := range overlays {
			if o := &overlays[i]; o.kind == Maintenance && !at.Before(o.to) && at.Sub(o.to) <= status.MaxGap && (hit == nil || o.to.After(hit.to)) {
				hit = o
			}
		}
		if hit != nil {
			return maintenance(hit)
		}
		s.Class = Unmeasured
	default:
		s.Class = Unmeasured
	}
	return s
}

func (r *Result) add(s Span) {
	d := s.Length()
	switch s.Class {
	case Up:
		r.Up += d
		return // not listed
	case Degraded:
		r.Up += d
		r.Degraded += d
	case Down:
		r.Down += d
	case Maintenance:
		r.Maintenance += d
	case Excluded:
		r.Excluded += d
	case Unmeasured:
		r.Unmeasured += d
	}
	if s.Declared && s.Class == Down {
		r.Declared += d
	}
	if n := len(r.Spans); n > 0 {
		last := &r.Spans[n-1]
		same := *last
		same.From, same.To = s.From, s.To
		if same == s && last.To.Equal(s.From) {
			last.To = s.To
			return
		}
	}
	r.Spans = append(r.Spans, s)
}

// Overall is the verdict on several components: one missed is a miss.
func Overall(results []Result) Verdict {
	order := []Verdict{Nothing, Kept, Incomplete, Missed}
	worst := Nothing
	for _, r := range results {
		if slices.Index(order, r.Verdict) > slices.Index(order, worst) {
			worst = r.Verdict
		}
	}
	return worst
}
