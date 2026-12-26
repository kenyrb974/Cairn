package tenant

import (
	"errors"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Entry is what a customer asks of the console, which the portal cannot
// reach: a form of an extension, or an action of Cairn when Extension is "".
// The portal writes it, the console takes it once and writes the answer.
// What was typed is erased then.
type Entry struct {
	ID        string            `bson:"id"`
	Extension string            `bson:"extension"`
	Customer  string            `bson:"customer"`
	Form      string            `bson:"form"` // or the action
	Lang      string            `bson:"lang"`
	Values    map[string]string `bson:"values,omitempty"`
	State     string            `bson:"state"`

	// Of an action: who asks, by which access, and for which service.
	Account string `bson:"account,omitempty"`
	Access  string `bson:"access,omitempty"`
	Service string `bson:"service,omitempty"` // Service.ID

	Message string            `bson:"message,omitempty"`
	Tone    string            `bson:"tone,omitempty"`
	Errors  map[string]string `bson:"errors,omitempty"`  // by field
	Written bool              `bson:"written,omitempty"` // Message comes from the extension: not to translate

	CreatedAt time.Time  `bson:"created_at"`
	EndedAt   *time.Time `bson:"ended_at,omitempty"`
	ExpiresAt time.Time  `bson:"expires_at"` // then it is deleted
}

const (
	EntryWaiting = "waiting"
	EntryRunning = "running"
	EntryDone    = "done"
	EntryFailed  = "failed"

	// EntryPatience: a form nobody took by then is not handled any more. The
	// customer was told so.
	EntryPatience  = 10 * time.Minute
	EntryTTL       = 24 * time.Hour
	MaxEntriesOpen = 3 // per customer
)

// Over says whether an answer is still to come.
func (e Entry) Over(now time.Time) bool {
	return e.State == EntryDone || e.State == EntryFailed || now.Sub(e.CreatedAt) > EntryPatience+time.Minute
}

// ActionRestart restarts the server of a service. The hoster allows it
// (Settings.Restart), and the owner of the account to each collaborator
// (SecRestart).
const (
	ActionRestart = "server.restart"

	restartPause   = 5 * time.Minute // for one service
	restartsAnHour = 10              // for one customer
)

var (
	ErrTooSoon  = errors.New("Ce serveur vient d'être redémarré, ou va l'être. Attendez cinq minutes")
	ErrTooOften = errors.New("Trop de redémarrages en une heure. Attendez un peu, puis recommencez")
)

// What the customer reads of an action, translated by the portal.
const (
	RestartSeen    = "Votre serveur a redémarré."
	RestartNotSeen = "Redémarrage demandé. Votre serveur peut mettre quelques minutes à revenir."
	RestartStopped = "Votre serveur a redémarré, puis s'est arrêté. Regardez sa console dans le panneau, ou contactez-nous."
	RestartFailed  = "Le redémarrage n'a pas pu être fait. Contactez-nous si cela continue."
	RestartRefused = "Ce serveur ne peut pas être redémarré pour le moment."
)

// CanRestart: what is suspended or ended is not started again by its customer.
func (s Service) CanRestart() bool {
	return s.Status == core.StatusActive && s.Server != nil && !s.Server.Suspended
}

// MayRestart checks a new restart against the actions of the last day. The
// console gives its own entry, and counts only what it took before.
func MayRestart(day []Entry, own, service string, now time.Time) error {
	n := 0
	for _, e := range day {
		if e.ID == own || own != "" && e.State == EntryWaiting || e.Form != ActionRestart || e.Message == RestartRefused {
			continue
		}
		if age := now.Sub(e.CreatedAt); age < time.Hour {
			if n++; e.Service == service && age < restartPause {
				return ErrTooSoon
			}
		}
	}
	if n >= restartsAnHour {
		return ErrTooOften
	}
	return nil
}
