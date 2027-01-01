// Package automate runs the rules the team writes in the console: when
// this happens, if this is true, tell these channels.
//
// A rule sends messages, may open a runbook for a person to follow, and may
// run steps one after the other (flow.go). A step that acts asks a person,
// unless an administrator allowed it in advance (docs/AUTOMATIONS.md).
//
// Two families of triggers. An event happened once (a backup failed): it
// comes from the bus of the extensions. A state lasts (memory above 90 %):
// it is watched from the readings, for a duration, until it ends.
package automate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Mode is what a rule does when it matches.
type Mode string

const (
	On      Mode = "on"
	Observe Mode = "observe" // writes its history, sends nothing
	Off     Mode = "off"
)

// Rule is one automation.
type Rule struct {
	ID      string `json:"id" bson:"_id"`
	Name    string `json:"name" bson:"name"`
	Trigger string `json:"trigger" bson:"trigger"`
	Mode    Mode   `json:"mode" bson:"mode"`

	// States.
	Threshold float64 `json:"threshold,omitempty" bson:"threshold,omitempty"`
	Minutes   int     `json:"minutes,omitempty" bson:"minutes,omitempty"` // how long it must last; 0: at once
	Target    string  `json:"target,omitempty" bson:"target,omitempty"`   // reference of one object; empty: all
	Resolved  bool    `json:"resolved,omitempty" bson:"resolved,omitempty"`
	Repeat    int     `json:"repeat,omitempty" bson:"repeat,omitempty"` // hours between two reminders; 0: none

	// Events.
	NameHas  string `json:"name_has,omitempty" bson:"name_has,omitempty"`
	Severity string `json:"severity,omitempty" bson:"severity,omitempty"` // least severity of an anomaly; empty: any

	// More conditions, all of them or any one. See holds.
	Conds []Cond `json:"conds,omitempty" bson:"conds,omitempty"`
	Any   bool   `json:"any,omitempty" bson:"any,omitempty"`

	// When it may send, in the console's time zone. Equal or empty: always.
	From string `json:"from,omitempty" bson:"from,omitempty"` // HH:MM
	To   string `json:"to,omitempty" bson:"to,omitempty"`
	Days []int  `json:"days,omitempty" bson:"days,omitempty"` // 0 is Sunday; empty: every day

	Channels []string `json:"channels,omitempty" bson:"channels,omitempty"` // names; empty: every channel
	Note     string   `json:"note,omitempty" bson:"note,omitempty"`         // added to the message
	Runbook  string   `json:"runbook,omitempty" bson:"runbook,omitempty"`   // opened for the team to follow

	// Steps done after the message, for each object. Else: when the
	// conditions are not met, instead of doing nothing.
	Then []Step `json:"then,omitempty" bson:"then,omitempty"`
	Else []Step `json:"else,omitempty" bson:"else,omitempty"`
	// Limits of the steps that act, on one target: minutes between two of
	// them, and how many in a day.
	Pause  int `json:"pause,omitempty" bson:"pause,omitempty"`
	PerDay int `json:"per_day,omitempty" bson:"per_day,omitempty"`

	// Tried: these very steps were shown by a trial before being saved. The
	// console asks for it before a rule may act without a person.
	Tried bool `json:"tried,omitempty" bson:"tried,omitempty"`

	Version   int       `json:"version" bson:"version"` // see Store.SaveRule
	UpdatedAt time.Time `json:"updated_at" bson:"updated_at"`
	UpdatedBy string    `json:"updated_by" bson:"updated_by"`
}

// Trigger is one thing Cairn can notice.
type Trigger struct {
	ID    string
	Group string
	Label string // completes "Quand…"
	Desc  string
	Perm  string // area it talks about: only who reads it may use the trigger
	Event bool

	// States with a threshold.
	Metric   string // reading of a machine
	What     string // name of the value in messages; empty: no threshold
	Unit     string
	Default  float64
	Max      float64
	Minutes  int // default duration
	Severity bool
}

// Threshold reports whether the rule compares a value.
func (t Trigger) Threshold() bool { return t.What != "" }

// anyMetric: the trigger only needs that machines are measured.
const anyMetric = "*"

// stopped tells that a metric is a count of stops, not a reading.
func stopped(metric string) bool { return metric == "machine_stops" || metric == "server_stops" }

// Counts reports whether the value is a number of times, not a measure.
func (t Trigger) Counts() bool { return stopped(t.Metric) }

const (
	groupMachine = "Machines"
	groupRoom    = "Place vendue"
	groupClients = "Serveurs et services des clients"
	groupCairn   = "Systèmes et contrôles"
)

// Triggers lists them all, in the order of the console.
var Triggers = []Trigger{
	{ID: "machine_memory", Group: groupMachine, Label: "La mémoire d'une machine est trop utilisée", Desc: "La mémoire occupée d'un hôte ou d'un conteneur.", Perm: store.PermInfra, Metric: "memory_percent", What: "mémoire", Unit: "%", Default: 90, Max: 100, Minutes: 10},
	{ID: "machine_cpu", Group: groupMachine, Label: "Le processeur d'une machine est trop utilisé", Desc: "L'activité du processeur, mesurée sur la machine.", Perm: store.PermInfra, Metric: "cpu_percent", What: "processeur", Unit: "%", Default: 90, Max: 100, Minutes: 15},
	{ID: "machine_disk", Group: groupMachine, Label: "Un disque d'une machine est presque plein", Desc: "Le disque d'un hôte ou d'un conteneur, ou un stockage.", Perm: store.PermInfra, Metric: "disk_percent", What: "disque", Unit: "%", Default: 85, Max: 100, Minutes: 10},
	{ID: "machine_temperature", Group: groupMachine, Label: "Le processeur d'une machine chauffe trop", Desc: "Sa sonde la plus chaude. Demande l'agent de Cairn sur la machine.", Perm: store.PermInfra, Metric: "temperature_c", What: "processeur", Unit: "°C", Default: 85, Max: 150, Minutes: 10},
	{ID: "machine_disk_temperature", Group: groupMachine, Label: "Un disque d'une machine chauffe trop", Desc: "Le disque le plus chaud. Demande l'agent de Cairn sur la machine.", Perm: store.PermInfra, Metric: "disk_temperature_c", What: "disque", Unit: "°C", Default: 65, Max: 150, Minutes: 10},
	{ID: "machine_power", Group: groupMachine, Label: "Une machine consomme trop d'électricité", Desc: "Ses watts, donnés par sa carte iLO, IPMI ou Redfish, ou par un onduleur ou une prise en SNMP.", Perm: store.PermInfra, Metric: "power_w", What: "consommation", Unit: "W", Default: 500, Max: 100000, Minutes: 15},
	{ID: "machine_silent", Group: groupMachine, Label: "Une machine ne donne plus de mesures", Desc: "Rien depuis 15 minutes : elle est éteinte, coupée du réseau, ou sa surveillance est arrêtée.", Perm: store.PermInfra, Metric: anyMetric, Minutes: 5},
	{ID: "node_down", Group: groupMachine, Label: "Une machine est arrêtée", Desc: "Ton hyperviseur la déclare hors ligne.", Perm: store.PermInfra, Minutes: 0},
	{ID: "vm_stopped", Group: groupMachine, Label: "Une machine virtuelle est arrêtée", Desc: "Une VM ou un conteneur ne tourne plus.", Perm: store.PermInfra, Minutes: 0},

	{ID: "machine_stops", Group: groupMachine, Label: "Une machine s'arrête souvent sans demande", Desc: "Arrêts et redémarrages des dernières 24 heures que personne n'a demandés ni planifiés.", Perm: store.PermInfra, Metric: "machine_stops", What: "arrêtée sans demande", Unit: "fois en 24 h", Default: 3, Max: 100},
	{ID: "sold_memory", Group: groupRoom, Label: "La mémoire vendue approche de la limite", Desc: "Ce que tu as promis à tes clients, comparé à la limite de la machine dans le panel.", Perm: store.PermInfra, What: "mémoire vendue", Unit: "%", Default: 90, Max: 1000},
	{ID: "sold_disk", Group: groupRoom, Label: "Le disque vendu approche de la limite", Desc: "Ce que tu as promis à tes clients, comparé à la limite de la machine dans le panel.", Perm: store.PermInfra, What: "disque vendu", Unit: "%", Default: 90, Max: 1000},
	{ID: "ports_used", Group: groupRoom, Label: "Il reste peu de ports libres", Desc: "Les ports déjà attribués sur une machine du panel.", Perm: store.PermInfra, What: "ports attribués", Unit: "%", Default: 90, Max: 100},

	{ID: "server_memory", Group: groupClients, Label: "Un serveur de client utilise trop de mémoire", Desc: "Comparé à ce que le client a acheté. Un client qui utilise tout n'est pas une panne : choisis un serveur, ou une longue durée.", Perm: store.PermInfra, Metric: "server_memory_percent", What: "mémoire", Unit: "%", Default: 95, Max: 100, Minutes: 30},
	{ID: "server_cpu", Group: groupClients, Label: "Un serveur de client utilise trop de processeur", Desc: "Comparé à ce que le client a acheté.", Perm: store.PermInfra, Metric: "server_cpu_percent", What: "processeur", Unit: "%", Default: 95, Max: 100, Minutes: 30},
	{ID: "server_stops", Group: groupClients, Label: "Un serveur de client s'arrête souvent sans demande", Desc: "Arrêts et redémarrages des dernières 24 heures que personne n'a demandés ni planifiés. Demande la clé client du panel.", Perm: store.PermInfra, Metric: "server_stops", What: "arrêté sans demande", Unit: "fois en 24 h", Default: 3, Max: 100},
	{ID: protocol.EventBackupFailed, Group: groupClients, Label: "Une sauvegarde échoue", Desc: "Dans un des systèmes de sauvegarde que Cairn lit.", Perm: store.PermInfra, Event: true},
	{ID: protocol.EventServerCreated, Group: groupClients, Label: "Un serveur est créé", Desc: "Un nouveau serveur apparaît dans un panel.", Perm: store.PermInfra, Event: true},
	{ID: protocol.EventServerDeleted, Group: groupClients, Label: "Un serveur est supprimé", Desc: "Un serveur disparaît d'un panel.", Perm: store.PermInfra, Event: true},
	{ID: protocol.EventServiceSuspended, Group: groupClients, Label: "Un service est suspendu", Desc: "Dans la facturation.", Perm: store.PermCustomers, Event: true},
	{ID: protocol.EventServiceReactivated, Group: groupClients, Label: "Un service est réactivé", Desc: "Dans la facturation.", Perm: store.PermCustomers, Event: true},

	{ID: "source_down", Group: groupCairn, Label: "Un système ne répond plus", Desc: "Un panel, la facturation ou un autre outil que Cairn lit.", Perm: store.PermSources, Minutes: 30},
	{ID: "tunnel_down", Group: groupCairn, Label: "Un tunnel est coupé", Desc: "Cloudflare ne voit plus le tunnel.", Perm: store.PermNetwork, Minutes: 0},
	{ID: protocol.EventDriftDetected, Group: groupCairn, Label: "Une anomalie apparaît", Desc: "Quelque chose ne colle plus entre la facturation, les serveurs et le réseau.", Perm: store.PermIssues, Event: true, Severity: true},
	{ID: protocol.EventExtensionFailed, Group: groupCairn, Label: "Une extension s'arrête sur une erreur", Desc: "Une extension installée dans Cairn ne marche plus.", Perm: store.PermExtensions, Event: true},
}

// TriggerByID finds a trigger.
func TriggerByID(id string) (Trigger, bool) {
	i := slices.IndexFunc(Triggers, func(t Trigger) bool { return t.ID == id })
	if i < 0 {
		return Trigger{}, false
	}
	return Triggers[i], true
}

// Severities, from the most to the least serious.
var Severities = []string{"high", "medium", "low", "info"}

// UserError is a sentence for the person who fills the form.
type UserError string

func (e UserError) Error() string { return string(e) }

const (
	ErrName      = UserError("Donne un nom à cette automatisation (80 caractères au plus).")
	ErrTrigger   = UserError("Ce déclencheur n'existe pas.")
	ErrMode      = UserError("Choisis si l'automatisation est active.")
	ErrThreshold = UserError("Seuil invalide : écris un nombre plus grand que zéro, dans la limite indiquée.")
	ErrMinutes   = UserError("Durée invalide : entre 0 et 1440 minutes.")
	ErrRepeat    = UserError("Rythme de rappel invalide.")
	ErrHours     = UserError("Heures invalides : remplis les deux, ou aucune.")
	ErrDays      = UserError("Jour invalide.")
	ErrSeverity  = UserError("Gravité invalide.")
	ErrText      = UserError("Texte trop long : 500 caractères au plus.")
	ErrTooMany   = UserError("Il y a déjà 100 automatisations : retires-en une avant d'en ajouter.")
)

// MaxRules bounds the work of each pass.
const MaxRules = 100

var hourRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Check cleans a rule and drops what its trigger does not use.
func (r *Rule) Check() error {
	t, ok := TriggerByID(r.Trigger)
	if !ok {
		return ErrTrigger
	}
	r.Name, r.Note, r.NameHas = strings.TrimSpace(r.Name), strings.TrimSpace(r.Note), strings.TrimSpace(r.NameHas)
	switch {
	case r.Name == "" || len([]rune(r.Name)) > 80:
		return ErrName
	case len([]rune(r.Note)) > 500 || len([]rune(r.NameHas)) > 100 || len(r.Target) > 300 || len(r.Runbook) > 100 || len(r.Channels) > 50:
		return ErrText
	case r.Mode != On && r.Mode != Observe && r.Mode != Off:
		return ErrMode
	}
	if t.Event {
		r.Threshold, r.Minutes, r.Target, r.Resolved, r.Repeat = 0, 0, "", false, 0
	} else {
		r.NameHas = ""
	}
	if !t.Severity {
		r.Severity = ""
	}
	if !t.Threshold() {
		r.Threshold = 0
	} else if !(r.Threshold > 0 && r.Threshold <= t.Max) {
		return ErrThreshold
	}
	if err := r.checkConds(t); err != nil {
		return err
	}
	if err := r.checkSteps(t); err != nil {
		return err
	}
	if r.Minutes < 0 || r.Minutes > 1440 {
		return ErrMinutes
	}
	if r.Repeat < 0 || r.Repeat > 168 {
		return ErrRepeat
	}
	if r.Severity != "" && !slices.Contains(Severities, r.Severity) {
		return ErrSeverity
	}
	if (r.From == "") != (r.To == "") || r.From != "" && !(hourRe.MatchString(r.From) && hourRe.MatchString(r.To)) {
		return ErrHours
	}
	if r.From == r.To {
		r.From, r.To = "", ""
	}
	slices.Sort(r.Days)
	r.Days = slices.Compact(r.Days)
	if slices.ContainsFunc(r.Days, func(d int) bool { return d < 0 || d > 6 }) {
		return ErrDays
	}
	if len(r.Days) == 7 {
		r.Days = nil
	}
	return nil
}

// allowed reports whether the rule may send at this time. A range that
// passes midnight belongs to the day it starts.
func (r *Rule) allowed(at time.Time) bool {
	day, now := int(at.Weekday()), at.Format("15:04")
	if r.From != "" {
		if r.From < r.To {
			if now < r.From || now >= r.To {
				return false
			}
		} else if now < r.To {
			day = (day + 6) % 7
		} else if now < r.From {
			return false
		}
	}
	return len(r.Days) == 0 || slices.Contains(r.Days, day)
}

// watchKey changes when what the rule watches changes: what it had noticed
// is then forgotten. Another name or channel changes nothing.
func (r *Rule) watchKey() string {
	raw, _ := json.Marshal([]any{r.Trigger, r.Threshold, r.Minutes, r.Target, r.Mode})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// matches reports whether an event concerns the rule, and describes it.
// ref is its object, "" when it has none. name gives the name of a reference, or the reference itself; issue the
// plain words for the code of an anomaly, or "".
func (r *Rule) matches(e protocol.Event, name, issue func(string) string) (line, ref string, ok bool) {
	if e.Type != r.Trigger {
		return "", "", false
	}
	var d struct {
		Name      string `json:"name"`
		Ref       string `json:"ref"`
		Target    string `json:"target"`
		Product   string `json:"product"`
		Extension string `json:"extension"`
		Code      string `json:"code"`
		Severity  string `json:"severity"`
		Message   string `json:"message"`
	}
	if json.Unmarshal(e.Data, &d) != nil {
		return "", "", false
	}
	if r.Severity != "" && slices.Index(Severities, d.Severity) > slices.Index(Severities, r.Severity) {
		return "", "", false
	}
	ref = d.Ref
	switch e.Type {
	case protocol.EventDriftDetected:
		ref = d.Target
		line = strings.TrimSpace(d.Code + " " + d.Message)
		if text := issue(d.Code); text != "" {
			line = text
			if d.Target != "" {
				line = name(d.Target) + " : " + text
			}
		}
	case protocol.EventBackupFailed:
		line, ref = name(d.Ref), d.Target
		if d.Target != "" {
			line = name(d.Target) + " : " + line
		}
	case protocol.EventExtensionFailed:
		line, ref = d.Extension, d.Extension
	default:
		line = d.Name
		if d.Product != "" {
			line += " (" + d.Product + ")"
		}
		if line = strings.TrimSpace(line); line == "" {
			line = d.Ref
		}
	}
	if r.NameHas != "" && !strings.Contains(strings.ToLower(line), strings.ToLower(r.NameHas)) {
		return "", "", false
	}
	return line, ref, true
}

// number writes 92 or 92,4.
func number(v float64) string {
	return strings.Replace(strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0"), ".", ",", 1)
}
