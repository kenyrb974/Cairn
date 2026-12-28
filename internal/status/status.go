// Package status holds the status page (components, measured availability)
// and the notices shown on it: announcements, planned maintenance and
// incidents. It never talks to a system: states come from the saved
// inventory and from what operators declare.
package status

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// State of a component, as shown to visitors.
type State string

const (
	Operational State = "operational"
	Degraded    State = "degraded"
	Down        State = "down"
	Maintenance State = "maintenance"
	Unknown     State = "unknown" // not measured: never counted in the uptime
)

// Page is the status page. It is private (accounts only) until published.
type Page struct {
	Title  string `json:"title" bson:"title"`
	Intro  string `json:"intro,omitempty" bson:"intro,omitempty"`
	Public bool   `json:"public" bson:"public"`
	// Site is the address of the hoster's own site, linked on top.
	Site string `json:"site,omitempty" bson:"site,omitempty"`
	// HideAvailability leaves out the table of the availability since a
	// year. Figures and Machines add numbers about the whole hoster: they are
	// only shown when asked for.
	HideAvailability bool `json:"hide_availability,omitempty" bson:"hide_availability,omitempty"`
	Figures          bool `json:"figures,omitempty" bson:"figures,omitempty"`
	Machines         bool `json:"machines,omitempty" bson:"machines,omitempty"`
}

// DefaultTitle is used until the page is configured.
const DefaultTitle = "État des services"

// Component is one line of the status page. Name and Group are written by
// an operator. Target says what is measured and stays in the console.
type Component struct {
	ID        string     `json:"id" bson:"id"`
	Name      string     `json:"name" bson:"name"`
	Group     string     `json:"group,omitempty" bson:"group,omitempty"`
	Target    string     `json:"target" bson:"target"`
	Position  int        `json:"position" bson:"position"`
	Public    bool       `json:"public" bson:"public"`
	CreatedAt time.Time  `json:"created_at" bson:"created_at"`
	RemovedAt *time.Time `json:"removed_at,omitempty" bson:"removed_at,omitempty"`
}

// Kind of a notice.
type Kind string

const (
	KindAnnouncement Kind = "announcement"
	KindMaintenance  Kind = "maintenance"
	KindIncident     Kind = "incident"
)

// Stage of an incident.
type Stage string

const (
	Investigating Stage = "investigating"
	Identified    Stage = "identified"
	Monitoring    Stage = "monitoring"
	Resolved      Stage = "resolved" // closes the incident
)

var Stages = []Stage{Investigating, Identified, Monitoring, Resolved}

// Update is a dated follow-up. By stays in the console.
type Update struct {
	At    time.Time `json:"at" bson:"at"`
	By    string    `json:"by" bson:"by"`
	Stage Stage     `json:"stage,omitempty" bson:"stage,omitempty"`
	Body  string    `json:"body" bson:"body"`
}

// Notice is an announcement, a maintenance window or an incident. Its text
// is never rewritten: what changes is added as an update.
type Notice struct {
	ID         string   `json:"id" bson:"id"`
	Kind       Kind     `json:"kind" bson:"kind"`
	Title      string   `json:"title" bson:"title"`
	Body       string   `json:"body" bson:"body"`
	Components []string `json:"components,omitempty" bson:"components,omitempty"`
	// Machines are the references of what broke or is worked on: hosts, VMs,
	// panel nodes. They stay in the console, even when the notice is public.
	Machines  []string   `json:"machines,omitempty" bson:"machines,omitempty"`
	Impact    State      `json:"impact,omitempty" bson:"impact,omitempty"` // incident: degraded or down
	Stage     Stage      `json:"stage,omitempty" bson:"stage,omitempty"`   // incident only
	Public    bool       `json:"public" bson:"public"`
	Banner    bool       `json:"banner" bson:"banner"`
	StartsAt  time.Time  `json:"starts_at" bson:"starts_at"`
	EndsAt    *time.Time `json:"ends_at,omitempty" bson:"ends_at,omitempty"`
	ClosedAt  *time.Time `json:"closed_at,omitempty" bson:"closed_at,omitempty"`
	Updates   []Update   `json:"updates,omitempty" bson:"updates,omitempty"`
	CreatedAt time.Time  `json:"created_at" bson:"created_at"`
	CreatedBy string     `json:"created_by" bson:"created_by"`
}

// Phase of a notice at a given time.
type Phase string

const (
	Scheduled Phase = "scheduled"
	Active    Phase = "active"
	Finished  Phase = "finished"
	Cancelled Phase = "cancelled" // closed before it started
)

func (n Notice) Phase(now time.Time) Phase {
	if n.ClosedAt != nil {
		if n.ClosedAt.Before(n.StartsAt) {
			return Cancelled
		}
		return Finished
	}
	if now.Before(n.StartsAt) {
		return Scheduled
	}
	if n.EndsAt != nil && !now.Before(*n.EndsAt) {
		return Finished
	}
	return Active
}

// End is when the notice stopped, or is planned to stop.
func (n Notice) End() *time.Time {
	if n.ClosedAt != nil && (n.EndsAt == nil || n.ClosedAt.Before(*n.EndsAt)) {
		return n.ClosedAt
	}
	return n.EndsAt
}

// Period is a span of time during which a component kept one state.
type Period struct {
	Component string    `json:"component" bson:"component"`
	State     State     `json:"state" bson:"state"`
	From      time.Time `json:"from" bson:"from"`
	To        time.Time `json:"to" bson:"to"`
}

// NoticeChange is what an update does to its notice.
type NoticeChange struct {
	Update   Update
	EndsAt   *time.Time // new planned end (maintenance)
	ClosedAt *time.Time // ends the notice
}

// Store keeps the status page. Components are marked removed and notices
// closed, never deleted.
type Store interface {
	StatusPage(ctx context.Context) (Page, error) // default page when none is saved
	SaveStatusPage(ctx context.Context, p Page) error
	StatusComponents(ctx context.Context) ([]Component, error)
	// SaveStatusComponent inserts, or replaces the component with that ID.
	SaveStatusComponent(ctx context.Context, c Component) error
	InsertNotice(ctx context.Context, n Notice) error
	Notices(ctx context.Context) ([]Notice, error) // newest start first
	// ChangeNotice adds an update to a notice that is not closed, in one
	// atomic write; ErrClosed otherwise.
	ChangeNotice(ctx context.Context, id string, c NoticeChange) error
	LastPeriod(ctx context.Context, component string) (*Period, error) // nil when none
	InsertPeriod(ctx context.Context, p Period) error
	// ExtendPeriod moves the end of p forward, never back.
	ExtendPeriod(ctx context.Context, p Period, to time.Time) error
	Periods(ctx context.Context, since time.Time) ([]Period, error) // those ending after since
	// AddTimes adds an answer to the response times of each component.
	AddTimes(ctx context.Context, took map[string]time.Duration, at time.Time) error
	// Times gives the days that are not over before since.
	Times(ctx context.Context, since time.Time) ([]Times, error)
}

var ErrClosed = errors.New("cette publication est inconnue ou déjà terminée")

// NewID returns a random identifier, so that nothing can be guessed from it.
func NewID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported systems
	}
	return hex.EncodeToString(b)
}

// Field limits.
const (
	MaxTitle = 120
	MaxBody  = 4000
)

// The errors below are shown as they are in the console, in French.

// first returns the first problem.
func first(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func line(label, v string, required bool) error {
	switch {
	case required && v == "":
		return fmt.Errorf("%s : à remplir", label)
	case utf8.RuneCountInString(v) > MaxTitle:
		return fmt.Errorf("%s : %d caractères au plus", label, MaxTitle)
	case strings.ContainsAny(v, "\r\n"):
		return fmt.Errorf("%s : une seule ligne", label)
	}
	return nil
}

func text(label, v string, required bool) error {
	if required && v == "" {
		return fmt.Errorf("%s : à remplir", label)
	}
	if utf8.RuneCountInString(v) > MaxBody {
		return fmt.Errorf("%s : %d caractères au plus", label, MaxBody)
	}
	return nil
}

func site(v string) error {
	if v == "" {
		return nil
	}
	if u, err := url.Parse(v); err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(v) > 200 {
		return errors.New("Adresse du site : écris-la en entier, comme https://exemple.fr")
	}
	return nil
}

func (p Page) Validate() error {
	return first(line("Titre", p.Title, true), text("Introduction", p.Intro, false), site(p.Site))
}

func (c Component) Validate() error {
	if err := first(line("Nom", c.Name, true), line("Groupe", c.Group, false)); err != nil {
		return err
	}
	if !validTarget(c.Target) {
		return errors.New("Ce que Cairn vérifie : choix inconnu")
	}
	return nil
}

// Validate checks a new notice. known are the components in use.
func (n Notice) Validate(known []Component, now time.Time) error {
	if err := first(line("Titre", n.Title, true), text("Message", n.Body, true)); err != nil {
		return err
	}
	for _, id := range n.Components {
		if !slices.ContainsFunc(known, func(c Component) bool { return c.ID == id && c.RemovedAt == nil }) {
			return errors.New("Composants touchés : un composant n'existe plus")
		}
	}
	if n.EndsAt != nil && (!n.EndsAt.After(n.StartsAt) || !n.EndsAt.After(now)) {
		return errors.New("Fin : elle doit être à venir, et après le début")
	}
	switch n.Kind {
	case KindAnnouncement:
	case KindMaintenance:
		if n.EndsAt == nil {
			return errors.New("Fin : une maintenance a une fin prévue")
		}
	case KindIncident:
		if n.Impact != Degraded && n.Impact != Down {
			return errors.New("Effet : perturbation ou panne")
		}
		if n.StartsAt.After(now) {
			return errors.New("Début : un incident a déjà commencé")
		}
		if !slices.Contains(Stages, n.Stage) || n.Stage == Resolved {
			return errors.New("Étape : choix inconnu")
		}
	default:
		return errors.New("Type : choix inconnu")
	}
	return nil
}

// Follow prepares an update of n. closeIt ends the notice; an incident is
// ended by its Resolved stage.
func (n Notice) Follow(u Update, endsAt *time.Time, closeIt bool) (NoticeChange, error) {
	c := NoticeChange{Update: u}
	if p := n.Phase(u.At); p != Active && p != Scheduled {
		return c, ErrClosed
	}
	if err := text("Message", u.Body, true); err != nil {
		return c, err
	}
	if n.Kind == KindIncident {
		if !slices.Contains(Stages, u.Stage) {
			return c, errors.New("Étape : choix inconnu")
		}
		closeIt = u.Stage == Resolved
	} else {
		c.Update.Stage = ""
	}
	if endsAt != nil {
		if n.Kind != KindMaintenance {
			return c, errors.New("Fin : seule une maintenance change de fin")
		}
		if !endsAt.After(u.At) || !endsAt.After(n.StartsAt) {
			return c, errors.New("Fin : elle doit être à venir, et après le début")
		}
		c.EndsAt = endsAt
	}
	if closeIt {
		at := u.At
		c.ClosedAt = &at
	}
	return c, nil
}

// apply is the effect of a change, shared by the in-memory store.
func (n *Notice) apply(c NoticeChange) {
	n.Updates = append(slices.Clone(n.Updates), c.Update)
	if c.Update.Stage != "" {
		n.Stage = c.Update.Stage
	}
	if c.EndsAt != nil {
		n.EndsAt = c.EndsAt
	}
	if c.ClosedAt != nil {
		n.ClosedAt = c.ClosedAt
	}
}
