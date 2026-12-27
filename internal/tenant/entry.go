package tenant

import (
	"errors"
	"slices"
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
	Path      string            `bson:"path,omitempty"` // of the page the form is on
	Form      string            `bson:"form"`           // or the action
	Lang      string            `bson:"lang"`
	Values    map[string]string `bson:"values,omitempty"`
	State     string            `bson:"state"`

	// Who asks, and by which access. A form without them comes from a portal of
	// before, which only let owners send one.
	Account string `bson:"account,omitempty"`
	Access  string `bson:"access,omitempty"`
	// Of an action.
	Service string `bson:"service,omitempty"` // Service.ID
	Backup  string `bson:"backup,omitempty"`  // Backup.ID, unless a new one is made
	// Link opens the files to whoever holds it, until LinkUntil: it is shown
	// to Account only.
	Link      string     `bson:"link,omitempty"`
	LinkUntil *time.Time `bson:"link_until,omitempty"`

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
	limit := EntryPatience + time.Minute
	if e.Extension == "" && e.State == EntryRunning {
		limit += Actions[e.Form].Takes
	}
	return e.State == EntryDone || e.State == EntryFailed || now.Sub(e.CreatedAt) > limit
}

// What a customer does by themselves. The hoster allows each action
// (Settings), and the owner of the account to each collaborator (Section).
const (
	ActionRestart  = "server.restart"
	ActionBackup   = "backup.create"
	ActionRestore  = "backup.restore"
	ActionDownload = "backup.download"
	ActionLock     = "backup.lock" // against deletion
	ActionUnlock   = "backup.unlock"
)

type Action struct {
	Section string
	Allowed func(Settings) bool
	Pause   time.Duration // for one service
	AnHour  int           // for one customer
	Takes   time.Duration // at most, once the console took it
	Refused string        // what the customer reads when nothing was tried
	Again   error         // before Pause is over
	Often   error         // more than AnHour
}

var Actions = map[string]Action{
	ActionRestart:  {SecRestart, func(s Settings) bool { return s.Restart }, 5 * time.Minute, 10, 0, RestartRefused, ErrTooSoon, ErrTooOften},
	ActionBackup:   {SecBackupMake, func(s Settings) bool { return s.BackupMake }, 10 * time.Minute, 5, LongAction, BackupRefused, ErrBackupSoon, ErrBackupOften},
	ActionRestore:  {SecBackupRestore, func(s Settings) bool { return s.BackupRestore }, 5 * time.Minute, 5, LongAction, BackupRefused, ErrBackupSoon, ErrBackupOften},
	ActionDownload: {SecBackupDownload, func(s Settings) bool { return s.BackupDownload }, 0, 20, 0, BackupRefused, ErrBackupSoon, ErrBackupOften},
	// Who makes backups also says which to keep: it is the same room.
	ActionLock:   {SecBackupMake, func(s Settings) bool { return s.BackupMake }, 0, 20, 0, BackupRefused, ErrBackupSoon, ErrBackupOften},
	ActionUnlock: {SecBackupMake, func(s Settings) bool { return s.BackupMake }, 0, 20, 0, BackupRefused, ErrBackupSoon, ErrBackupOften},
}

// LongAction: hundreds of gigabytes take hours.
const LongAction = 12 * time.Hour

var (
	ErrTooSoon     = errors.New("Ce serveur vient d'être redémarré, ou va l'être. Attendez cinq minutes")
	ErrTooOften    = errors.New("Trop de redémarrages en une heure. Attendez un peu, puis recommencez")
	ErrBackupSoon  = errors.New("Une demande sur les sauvegardes de ce serveur est récente ou en cours. Attendez dix minutes")
	ErrBackupOften = errors.New("Trop de demandes sur vos sauvegardes en une heure. Attendez un peu, puis recommencez")
)

// What the customer reads of an action, translated by the portal.
const (
	RestartSeen    = "Votre serveur a redémarré."
	RestartNotSeen = "Redémarrage demandé. Votre serveur peut mettre quelques minutes à revenir."
	RestartDown    = "Votre serveur s'est arrêté et n'est pas reparti pour l'instant. Regardez sa console dans le panneau, ou contactez-nous."
	RestartStopped = "Votre serveur a redémarré, puis s'est arrêté. Regardez sa console dans le panneau, ou contactez-nous."
	RestartFailed  = "Le redémarrage n'a pas pu être fait. Contactez-nous si cela continue."
	RestartRefused = "Ce serveur ne peut pas être redémarré pour le moment."

	BackupMade    = "Sauvegarde terminée. Elle rejoint la liste à sa prochaine mise à jour."
	BackupFull    = "Votre serveur a déjà toutes les sauvegardes permises. Supprimez-en une dans son panneau, puis recommencez."
	BackupFailed  = "La sauvegarde n'a pas pu être faite. Contactez-nous si cela continue."
	BackupUnsure  = "La sauvegarde a été demandée, mais nous n'avons pas vu sa fin. Regardez la liste plus tard avant de recommencer."
	BackupRefused = "Cette action n'est pas possible pour le moment sur ce serveur."
	BackupGone    = "Cette sauvegarde n'existe plus."
	BackupLink    = "Votre téléchargement est prêt. Le lien ne marche que quelques minutes."
	BackupNoLink  = "Le téléchargement n'a pas pu être préparé. Contactez-nous si cela continue."
	BackupLocked  = "Sauvegarde protégée : personne ne peut la supprimer tant que vous ne retirez pas la protection."
	BackupOpen    = "Protection retirée : cette sauvegarde peut de nouveau être supprimée."
	BackupLockNo  = "La protection n'a pas pu être changée. Contactez-nous si cela continue."
	RestoreDone   = "Sauvegarde restaurée : les fichiers du serveur sont ceux de ce jour-là."
	RestoreOff    = "Sauvegarde restaurée. Le serveur était arrêté, et l'est toujours : démarrez-le depuis son panneau."
	RestoreNotUp  = "Sauvegarde restaurée, mais le serveur n'est pas reparti, ou pas encore. Regardez-le dans son panneau, ou contactez-nous."
	RestoreFailed = "La restauration n'a pas été faite : rien n'a changé. Contactez-nous si cela continue."
	RestoreBroken = "La restauration a échoué en route : des fichiers peuvent manquer. Contactez-nous, ou restaurez une autre sauvegarde."
	RestoreUnsure = "La restauration a commencé, mais nous n'avons pas vu sa fin. Contactez-nous avant de recommencer."
)

// CanAct: what is suspended or ended is left to the hoster, and not every
// server can be acted on.
func (s Service) CanAct(action string) bool {
	need := core.DoesBackups
	switch action {
	case ActionRestart:
		need = core.DoesRestart
	case ActionLock, ActionUnlock:
		need = core.DoesLocks
	}
	return s.Status == core.StatusActive && s.Server != nil && !s.Server.Suspended && !slices.Contains(s.Server.Cannot, need)
}

// ShowLocks corrects a list read before the last changes of protection, given
// newest first.
func (b *Backups) ShowLocks(at time.Time, last []Entry) {
	for i, x := range b.List {
		k := slices.IndexFunc(last, func(e Entry) bool {
			return x.ID != "" && e.Backup == x.ID && (e.Form == ActionLock || e.Form == ActionUnlock) && e.State == EntryDone && e.Message != BackupUnsure
		})
		if k >= 0 && last[k].EndedAt != nil && last[k].EndedAt.After(at) {
			b.List[i].Protected = last[k].Form == ActionLock
		}
	}
}

// untried: the panel was asked for nothing.
func (e Entry) untried() bool {
	return e.Message != "" && (e.Message == Actions[e.Form].Refused || e.Message == BackupFull || e.Message == BackupGone)
}

// MayAct checks a new action against those of the last day. The console
// gives own, its own entry, and counts only what it took before.
func MayAct(day []Entry, own, action, service string, now time.Time) error {
	a, n := Actions[action], 0
	for _, e := range day {
		if e.ID == own || own != "" && e.State == EntryWaiting || e.untried() {
			continue
		}
		// One at a time on the backups of a server.
		if e.Service == service && e.Form != action && e.Form != ActionRestart && action != ActionRestart && action != ActionDownload && !e.Over(now) {
			return a.Again
		}
		if e.Form != action {
			continue
		}
		age := now.Sub(e.CreatedAt)
		if e.Service == service && (age < a.Pause || a.Takes > 0 && !e.Over(now)) {
			return a.Again
		}
		if age < time.Hour {
			n++
		}
	}
	if n >= a.AnHour {
		return a.Often
	}
	return nil
}
