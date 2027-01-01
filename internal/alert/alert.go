// Package alert sends Cairn's alerts to Discord, Telegram, ntfy, e-mail or any
// webhook: a high severity anomaly appears, an action fails, a source
// stops answering, and when each goes back to normal.
//
// A Monitor remembers what it already reported, so a problem that lasts
// is sent once, then again every Repeat, not at each inventory refresh.
// Secrets (webhook addresses, bot token, SMTP password) come from
// environment variables named in cairn.json, like the sources' tokens.
package alert

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
)

// Kind is what an alert is about; channels can subscribe to some only.
type Kind string

const (
	KindDrift  Kind = "drift"  // high severity anomaly between billing and panels
	KindAction Kind = "action" // a suspension, import or refresh that failed
	KindSource Kind = "source" // a source that does not answer
	KindDue    Kind = "due"    // a bill of yours to pay soon, or late
	// KindExtension: sent by an extension, or about one that stopped working.
	KindExtension Kind = "extension"
	KindExpiry    Kind = "expiry" // a domain name or a certificate that ends soon
	// KindCapacity: a machine short of processor, memory or disk, or a disk
	// full soon.
	KindCapacity Kind = "capacity"
	// KindCheck: an address looked at every minute that stopped answering.
	KindCheck Kind = "check"
	// KindTransfer: the copy of a server waits for a decision.
	KindTransfer Kind = "transfer"
	// KindProgress: how far a copy goes. Optional: a channel must ask for it.
	KindProgress Kind = "progress"
	// KindStops: a machine or a server that keeps stopping on its own.
	KindStops Kind = "stops"
	// KindIncident: an incident declared or updated, or a measured outage
	// nobody declared.
	KindIncident Kind = "incident"
	// KindRequest: a customer asked for something that a person must answer.
	KindRequest Kind = "request"
	// KindRule: written by an automation, which chooses its channels itself.
	// Not in Kinds: no channel subscribes to it.
	KindRule Kind = "rule"
	KindTest Kind = "test" // `cairn alert test`, sent to every channel
)

var Kinds = []Kind{KindDrift, KindAction, KindSource, KindDue, KindExpiry, KindCapacity, KindCheck, KindTransfer, KindProgress, KindExtension, KindIncident, KindStops, KindRequest}

// Usual are the kinds of a channel that names none.
var Usual = slices.DeleteFunc(slices.Clone(Kinds), func(k Kind) bool { return k == KindProgress })

// Event is one message.
type Event struct {
	Kind     Kind      `json:"kind"`
	Title    string    `json:"title"`
	Lines    []string  `json:"lines,omitempty"`
	Resolved bool      `json:"resolved"` // back to normal
	Time     time.Time `json:"time"`
	// App is the name the console was given, "Cairn" when empty.
	App string `json:"-"`
}

func (e Event) app() string { return cmp.Or(e.App, "Cairn") }

// maxLines keeps messages under the channels' limits (Discord: 2000
// characters).
const maxLines = 15

// Text is the message as plain text, for every channel.
func (e Event) Text() string {
	var sb strings.Builder
	mark := "⚠️"
	if e.Resolved {
		mark = "✅"
	} else if e.Kind == KindTest {
		mark = "🔔"
	} else if e.Kind == KindProgress {
		mark = "⏳"
	}
	oneLine := strings.NewReplacer("\r", " ", "\n", " ")
	sb.WriteString(mark + " " + e.app() + " : " + oneLine.Replace(e.Title))
	for i, l := range e.Lines {
		if i == maxLines {
			fmt.Fprintf(&sb, "\n… et %d autre(s)", len(e.Lines)-maxLines)
			break
		}
		sb.WriteString("\n• " + oneLine.Replace(l))
	}
	return sb.String()
}

// Notifier delivers events to one channel.
type Notifier interface {
	Name() string
	Wants(Kind) bool
	Send(ctx context.Context, e Event) error
}

// Monitor turns inventories and failures into events, without repeating
// itself. A nil Monitor does nothing, so callers need no checks.
type Monitor struct {
	Notifiers []Notifier
	// Repeat sends a reminder for a problem still there after this long;
	// zero only reports a problem when it appears and when it ends.
	Repeat time.Duration
	Now    func() time.Time
	Logf   func(format string, args ...any)
	// App names the sender in the messages (nil: Cairn).
	App func() string
	// Line says an anomaly to a person (nil: its code and its message).
	Line func(*core.Inventory, drift.Finding) string
	// Words says an action in words: who, what, and on what ("" for nothing
	// in particular). Nil: the codes of the audit log.
	Words func(ctx context.Context, actor, action, target string) (by, what, on string)
	// Memory keeps what was reported across restarts (nil: forgotten).
	Memory Memory

	mu     sync.Mutex
	active map[string]*problem // nil until the first report

	failed map[string]Failure // by channel, until it takes a message again

	saving sync.Mutex // keeps the saves in order; taken before mu
}

// Memory is implemented by the stores that keep the open problems.
type Memory interface {
	OpenProblems(ctx context.Context) ([]OpenProblem, error)
	// SaveOpenProblems replaces the whole list.
	SaveOpenProblems(ctx context.Context, list []OpenProblem) error
}

// OpenProblem is a problem already reported and not over.
type OpenProblem struct {
	Key   string    `bson:"key"`
	Kind  Kind      `bson:"kind"`
	Code  string    `bson:"code,omitempty"`
	Text  string    `bson:"text"`
	Since time.Time `bson:"since"`
	Sent  time.Time `bson:"sent"`
}

type problem struct {
	kind  Kind
	code  string // drift rule
	text  string
	since time.Time
	sent  time.Time
}

func (m *Monitor) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Monitor) app() string {
	if m.App == nil {
		return ""
	}
	return m.App()
}

func (m *Monitor) logf(format string, args ...any) {
	if m.Logf != nil {
		m.Logf(format, args...)
	}
}

// Enabled reports whether at least one channel is configured.
func (m *Monitor) Enabled() bool { return m != nil && len(m.channels()) > 0 }

// Configure replaces the channels of a running monitor. What was already
// reported is kept, so a change of settings does not send it all again.
func (m *Monitor) Configure(list []Notifier, repeat time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Notifiers, m.Repeat = list, repeat
}

func (m *Monitor) channels() []Notifier {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Notifiers
}

// Inventory compares the sources in error and the high severity
// anomalies with what was reported before, and sends what is new, what
// lasts past Repeat, and what is resolved.
func (m *Monitor) Inventory(ctx context.Context, inv *core.Inventory) {
	if !m.Enabled() || inv == nil {
		return
	}
	current := map[string]*problem{}
	for _, e := range inv.Errors {
		current["source:"+e.Source] = &problem{kind: KindSource, text: e.Source + " : " + e.Err}
	}
	analysis := drift.Analyze(inv)
	for _, f := range analysis.Findings {
		if f.Severity != drift.High {
			continue
		}
		key := "drift:" + f.Code + f.Address + f.Disk
		for _, r := range []*core.SourceRef{f.Service, f.Server, f.Node} {
			if r != nil {
				key += ":" + r.String()
			}
		}
		text := f.Code + " " + f.Message
		if m.Line != nil {
			text = m.Line(inv, f)
		}
		current[key] = &problem{kind: KindDrift, code: f.Code, text: text}
	}
	m.report(ctx, current, []Kind{KindSource, KindDrift}, func(_ string, p *problem) (ended, tell bool) {
		if p.code == "D16" && slices.ContainsFunc(analysis.NotEvaluated, func(s drift.Skipped) bool { return s.Code == p.code }) {
			return false, true // the disks of a machine were not read this time
		}
		return !unchecked(inv, p.code), true
	})
}

// Capacity compares the machines short of something with what was reported
// before, like Inventory. The keys of current are up to the caller. ended
// is asked about a problem that is not there any more: whether it is over,
// and whether to tell so.
func (m *Monitor) Capacity(ctx context.Context, current map[string]string, ended func(key string) (over, tell bool)) {
	if !m.Enabled() {
		return
	}
	m.compare(ctx, KindCapacity, current, ended)
}

// Stops is Capacity for what keeps stopping on its own.
func (m *Monitor) Stops(ctx context.Context, current map[string]string, ended func(ref string) (over, tell bool)) {
	if m.Enabled() {
		m.compare(ctx, KindStops, current, ended)
	}
}

// Requests is Capacity for what customers wait for. Nothing is said once one
// is answered: whoever did it knows.
func (m *Monitor) Requests(ctx context.Context, current map[string]string) {
	if m.Enabled() {
		m.compare(ctx, KindRequest, current, func(string) (over, tell bool) { return true, false })
	}
}

// Checks is Capacity for the addresses that do not answer.
func (m *Monitor) Checks(ctx context.Context, current map[string]string, ended func(id string) (over, tell bool)) {
	if m.Enabled() {
		m.compare(ctx, KindCheck, current, ended)
	}
}

func (m *Monitor) compare(ctx context.Context, kind Kind, current map[string]string, ended func(key string) (over, tell bool)) {
	prefix := string(kind) + ":"
	list := map[string]*problem{}
	for key, text := range current {
		list[prefix+key] = &problem{kind: kind, text: text}
	}
	m.report(ctx, list, []Kind{kind}, func(key string, _ *problem) (bool, bool) {
		return ended(strings.TrimPrefix(key, prefix))
	})
}

// report sends what is new, what lasts and what ended among some kinds.
func (m *Monitor) report(ctx context.Context, current map[string]*problem, kinds []Kind, ended func(key string, p *problem) (over, tell bool)) {
	now := m.now()
	m.mu.Lock()
	m.load(ctx)
	changed := false
	// undo puts back what was noted of a message nobody got: the next pass
	// says it again.
	type part struct {
		lines []string
		undo  []func()
	}
	type batch struct{ fresh, still, gone part }
	add := func(p *part, line string, undo func()) {
		p.lines, p.undo = append(p.lines, line), append(p.undo, undo)
	}
	out := map[Kind]*batch{}
	for _, k := range kinds {
		out[k] = &batch{}
	}
	for key, p := range current {
		old, ok := m.active[key]
		switch {
		case !ok:
			changed = true
			p.since, p.sent = now, now
			m.active[key] = p
			add(&out[p.kind].fresh, p.text, func() {
				if m.active[key] == p {
					delete(m.active, key)
				}
			})
		case m.Repeat > 0 && now.Sub(old.sent) >= m.Repeat:
			changed = true
			before := old.sent
			old.sent, old.text = now, p.text
			add(&out[p.kind].still, p.text+" (depuis "+humanSince(now.Sub(old.since))+")", func() { old.sent = before })
		}
	}
	for key, p := range m.active {
		if _, ok := current[key]; ok || !slices.Contains(kinds, p.kind) {
			continue
		}
		over, tell := ended(key, p)
		if over {
			changed = true
			delete(m.active, key)
		}
		if over && tell {
			add(&out[p.kind].gone, p.text, func() {
				if m.active[key] == nil {
					m.active[key] = p
				}
			})
		}
	}
	m.mu.Unlock()

	for _, kind := range kinds {
		for which, p := range []part{out[kind].fresh, out[kind].still, out[kind].gone} {
			n := len(p.lines)
			if n == 0 {
				continue
			}
			sort.Strings(p.lines)
			if m.send(ctx, Event{Kind: kind, Title: titles[kind].pick(n, which), Lines: p.lines, Resolved: which == 2, Time: now}) || !m.wanted(kind) {
				continue
			}
			m.mu.Lock()
			for _, undo := range p.undo {
				undo()
			}
			m.mu.Unlock()
		}
	}
	if changed { // after sending: a stop in between repeats a message, it does not lose one
		m.save(ctx)
	}
}

// load reads, once, what an earlier run reported. m.mu is held.
func (m *Monitor) load(ctx context.Context) {
	if m.active != nil {
		return
	}
	m.active = map[string]*problem{}
	if m.Memory == nil {
		return
	}
	list, err := m.Memory.OpenProblems(ctx)
	if err != nil {
		m.logf("alertes déjà envoyées illisibles, elles peuvent partir une seconde fois : %v", err)
		return
	}
	for _, p := range list {
		m.active[p.Key] = &problem{kind: p.Kind, code: p.Code, text: p.Text, since: p.Since, sent: p.Sent}
	}
}

func (m *Monitor) save(ctx context.Context) {
	if m.Memory == nil {
		return
	}
	m.saving.Lock()
	defer m.saving.Unlock()
	m.mu.Lock()
	list := make([]OpenProblem, 0, len(m.active))
	for key, p := range m.active {
		list = append(list, OpenProblem{Key: key, Kind: p.kind, Code: p.code, Text: p.text, Since: p.since, Sent: p.sent})
	}
	m.mu.Unlock()
	if err := m.Memory.SaveOpenProblems(ctx, list); err != nil {
		m.logf("alertes envoyées non retenues, elles peuvent repartir au redémarrage : %v", err)
	}
}

// ruleSources are the kinds of source each high severity rule compares.
var ruleSources = map[string][]core.Kind{
	"D01": {core.KindBilling, core.KindPanel},
	"D02": {core.KindBilling, core.KindPanel},
	"D09": {core.KindBilling, core.KindPanel},
	"D10": {core.KindPanel, core.KindHypervisor},
	"D12": {core.KindPanel, core.KindHypervisor, core.KindBackup},
	"D14": {core.KindBilling, core.KindPanel, core.KindNetwork},
	"D16": {core.KindHypervisor},
}

// unchecked reports whether a rule lacked a source this time: an anomaly
// that disappears during an outage is not resolved.
func unchecked(inv *core.Inventory, code string) bool {
	return slices.ContainsFunc(inv.Sources, func(s core.SourceInfo) bool {
		return !s.OK && slices.Contains(ruleSources[code], s.Kind)
	})
}

// titles: new, still there, resolved; singular then plural.
type titleSet [3][2]string

func (t titleSet) pick(n, which int) string {
	if n == 1 {
		return t[which][0]
	}
	return fmt.Sprintf(t[which][1], n)
}

var titles = map[Kind]titleSet{
	KindSource: {
		{"source injoignable", "%d sources injoignables"},
		{"source toujours injoignable", "%d sources toujours injoignables"},
		{"source rétablie", "%d sources rétablies"},
	},
	KindDrift: {
		{"nouvelle anomalie grave", "%d nouvelles anomalies graves"},
		{"anomalie grave toujours présente", "%d anomalies graves toujours présentes"},
		{"anomalie grave résolue", "%d anomalies graves résolues"},
	},
	KindCapacity: {
		{"une machine ou un disque à surveiller", "%d machines ou disques à surveiller"},
		{"une machine ou un disque toujours à surveiller", "%d machines ou disques toujours à surveiller"},
		{"alerte terminée, tout est revenu à la normale", "%d alertes terminées, tout est revenu à la normale"},
	},
	KindCheck: {
		{"une adresse ne répond plus", "%d adresses ne répondent plus"},
		{"une adresse ne répond toujours pas", "%d adresses ne répondent toujours pas"},
		{"une adresse répond de nouveau", "%d adresses répondent de nouveau"},
	},
	KindRequest: {
		{"une demande de client attend une réponse", "%d demandes de clients attendent une réponse"},
		{"une demande de client attend toujours une réponse", "%d demandes de clients attendent toujours une réponse"},
		{"une demande de client a sa réponse", "%d demandes de clients ont leur réponse"},
	},
	KindStops: {
		{"un serveur ou une machine s'arrête souvent sans demande", "%d serveurs ou machines s'arrêtent souvent sans demande"},
		{"un serveur ou une machine s'arrête toujours souvent", "%d serveurs ou machines s'arrêtent toujours souvent"},
		{"un serveur ou une machine ne s'arrête plus sans demande", "%d serveurs ou machines ne s'arrêtent plus sans demande"},
	},
}

func humanSince(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	default:
		return fmt.Sprintf("%d jours", int(d.Hours()/24))
	}
}

// ActionFailed reports an action that did not end as asked. Every
// failure is sent: they are rare and each needs a look.
func (m *Monitor) ActionFailed(ctx context.Context, actor, action, target, detail string) {
	if !m.Enabled() {
		return
	}
	if m.Words != nil {
		actor, action, target = m.Words(ctx, actor, action, target)
	}
	title := "action échouée : " + action
	lines := []string{"Action : " + action}
	if target != "" {
		title += " " + target
		lines = append(lines, "Cible : "+target)
	}
	if actor != "" {
		lines = append(lines, "Par : "+actor)
	}
	if detail != "" {
		lines = append(lines, detail)
	}
	m.send(ctx, Event{Kind: KindAction, Title: title, Lines: lines, Time: m.now()})
}

// Takeover: the background work moved to another machine. When nobody
// stopped the first one, something is wrong with it.
func (m *Monitor) Takeover(ctx context.Context, from, to string) {
	if !m.Enabled() {
		return
	}
	m.send(ctx, Event{Kind: KindAction, Title: "le Cairn de " + to + " a pris le relais de " + from, Lines: []string{
		"Les tâches, les alertes et les automatisations tournent maintenant sur " + to + ".",
		"Si tu n'as pas arrêté Cairn sur " + from + ", regarde cette machine."}, Time: m.now()})
}

// TransferReady: a person must now keep the copy or go back.
func (m *Monitor) TransferReady(ctx context.Context, from, to, by string, did []string, left int) {
	if !m.Enabled() {
		return
	}
	lines := append([]string{"De : " + from, "Vers : " + to, "Par : " + by}, did...)
	if left > 0 {
		lines = append(lines, fmt.Sprintf("À refaire à la main : %d réglage(s)", left))
	}
	m.send(ctx, Event{Kind: KindTransfer, Title: "copie de serveur prête, à valider", Lines: lines, Time: m.now()})
}

// Progress tells the channels that asked for it how far a copy goes.
func (m *Monitor) Progress(ctx context.Context, title string, lines []string, over bool) {
	if m.Listening(KindProgress) {
		m.send(ctx, Event{Kind: KindProgress, Title: title, Lines: lines, Resolved: over, Time: m.now()})
	}
}

// Due reminds of bills to pay. The caller decides when to repeat.
func (m *Monitor) Due(ctx context.Context, lines []string) {
	if !m.Enabled() || len(lines) == 0 {
		return
	}
	title := "une échéance à payer"
	if len(lines) > 1 {
		title = fmt.Sprintf("%d échéances à payer", len(lines))
	}
	m.send(ctx, Event{Kind: KindDue, Title: title, Lines: lines, Time: m.now()})
}

// MonthlyFile says that the file of a month can be fetched: no figure.
func (m *Monitor) MonthlyFile(ctx context.Context, month string) {
	if !m.Enabled() {
		return
	}
	m.send(ctx, Event{Kind: KindDue, Title: "le dossier de " + month + " est prêt",
		Lines: []string{"À télécharger dans Comptabilité, Dossier du mois."}, Time: m.now()})
}

// Expiry reports dates that are near, unreadable or renewed. It returns
// false when no channel took the message: the caller then tries again.
func (m *Monitor) Expiry(ctx context.Context, title string, lines []string, resolved bool) bool {
	return m.Enabled() && m.send(ctx, Event{Kind: KindExpiry, Title: title, Lines: lines, Resolved: resolved, Time: m.now()})
}

// Extension sends a message written by an extension, or about it. It returns
// false when no channel took it.
func (m *Monitor) Extension(ctx context.Context, name, title string, lines []string, resolved bool) bool {
	return m.Enabled() && m.send(ctx, Event{Kind: KindExtension, Title: "extension " + name + " : " + title, Lines: lines, Resolved: resolved, Time: m.now()})
}

// ErrNoChannel: the channel was removed, or does not work any more.
var ErrNoChannel = errors.New("this channel is no longer set")

// Names lists the channels.
func (m *Monitor) Names() []string {
	if m == nil {
		return nil
	}
	var out []string
	for _, n := range m.channels() {
		out = append(out, n.Name())
	}
	return out
}

// SendTo writes to one channel by name, whatever it subscribes to.
func (m *Monitor) SendTo(ctx context.Context, channel string, e Event) error {
	if m == nil {
		return ErrNoChannel
	}
	for _, n := range m.channels() {
		if n.Name() == channel {
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			e.App = m.app()
			if e.Time.IsZero() {
				e.Time = m.now()
			}
			return n.Send(c, e)
		}
	}
	return ErrNoChannel
}

// Incident tells the team about an incident. The text may be internal:
// it only goes to the team's channels.
func (m *Monitor) Incident(ctx context.Context, title string, lines []string, resolved bool) {
	if !m.Enabled() {
		return
	}
	m.send(ctx, Event{Kind: KindIncident, Title: title, Lines: lines, Resolved: resolved, Time: m.now()})
}

// Listening reports whether a channel wants a kind.
func (m *Monitor) Listening(k Kind) bool {
	return m != nil && slices.ContainsFunc(m.channels(), func(n Notifier) bool { return n.Wants(k) })
}

// send delivers to every channel that wants the kind. A channel that
// fails is logged and does not stop the others. It returns whether at
// least one took the message.
// wanted tells whether a channel takes these messages.
func (m *Monitor) wanted(kind Kind) bool {
	return slices.ContainsFunc(m.channels(), func(n Notifier) bool { return n.Wants(kind) })
}

func (m *Monitor) send(ctx context.Context, e Event) (sent bool) {
	e.App = m.app()
	for _, n := range m.channels() {
		if !n.Wants(e.Kind) {
			continue
		}
		c, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := n.Send(c, e)
		m.note(n.Name(), err)
		if err != nil {
			m.logf("alerte non envoyée sur %s : %v", n.Name(), err)
		} else {
			sent = true
		}
		cancel()
	}
	return sent
}

// Failure is the last message a channel did not take.
type Failure struct {
	Channel string
	At      time.Time
	Err     string
}

func (m *Monitor) note(channel string, err error) {
	at := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		delete(m.failed, channel)
		return
	}
	if m.failed == nil {
		m.failed = map[string]Failure{}
	}
	m.failed[channel] = Failure{Channel: channel, At: at, Err: err.Error()}
}

// Failures lists the channels whose last message was not sent, since this
// Cairn started.
func (m *Monitor) Failures() []Failure {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Failure
	for _, n := range m.Notifiers { // a channel removed since no longer counts
		if f, ok := m.failed[n.Name()]; ok {
			out = append(out, f)
		}
	}
	return out
}

// Test sends a test message to every channel and returns each result.
func (m *Monitor) Test(ctx context.Context) map[string]error {
	out := map[string]error{}
	if m == nil {
		return out
	}
	e := Event{Kind: KindTest, Title: "message de test", Lines: []string{"Les alertes de Cairn arrivent bien sur ce canal."}, Time: m.now(), App: m.app()}
	for _, n := range m.channels() {
		c, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := n.Send(c, e)
		m.note(n.Name(), err)
		out[n.Name()] = err
		cancel()
	}
	return out
}

// wants is shared by the notifiers: an empty list means the usual kinds.
type wants []Kind

func (w wants) Wants(k Kind) bool {
	return k == KindTest || slices.Contains(w, k) || len(w) == 0 && k != KindProgress
}
