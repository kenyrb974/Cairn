package expiry

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// Limits of one run. What is left out goes first at the next one.
const (
	maxDomains      = 100
	maxCertificates = 500
	parallel        = 8
	runBudget       = 8 * time.Minute

	// A failure is reported once, after this many runs in a row: a site
	// may be down for a night.
	failuresBeforeAlert = 3
	// A name found in the DNS that stopped answering for this long no
	// longer serves HTTPS: its last date must not raise alerts for ever.
	failuresBeforeForgotten = 7
)

// Sender delivers one message, and says whether it reached somebody.
type Sender func(ctx context.Context, title string, lines []string, resolved bool) bool

// Runner does one check of everything.
type Runner struct {
	Store   store.ExpiryStore
	Prober  Prober
	Send    Sender // nil: nobody is told
	Options Options
	Loc     *time.Location
	Now     func() time.Time
}

// Result is what a run found.
type Result struct {
	Items    []store.Expiry
	Counts   map[State]int
	Read     int // dates read
	Failed   int // readings that failed on an item nobody typed a date for
	Later    int // left for the next run
	Messages int // sent
}

// Run reads the dates again and sends the reminders that are due. inv is
// the last inventory; nil when there is none.
func (r *Runner) Run(ctx context.Context, inv *core.Inventory) (*Result, error) {
	o := r.Options
	o.Defaults()
	if err := o.Validate(); err != nil {
		return nil, err
	}
	before, err := r.Store.Expiries(ctx)
	if err != nil {
		return nil, fmt.Errorf("expiry dates: %w", err)
	}
	items := merge(Targets(inv, o), before, inv, o)
	res := &Result{Counts: map[State]int{}}
	r.probe(ctx, items, o, res)
	r.tell(ctx, items, before, o, res)
	for _, e := range items {
		res.Counts[StateOf(e, o, r.Now())]++
	}
	res.Items = items
	// Reached even when the time ran out: what was read, and above all
	// what was sent, must not be forgotten.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := r.Store.SaveExpiries(sctx, items); err != nil {
		return res, fmt.Errorf("expiry dates not saved: %w", err)
	}
	return res, ctx.Err()
}

// merge gives the targets what is already known about them. When a source
// did not answer, its names are missing from the inventory, not gone: they
// stay watched.
func merge(targets, before []store.Expiry, inv *core.Inventory, o Options) []store.Expiry {
	known := map[string]store.Expiry{}
	for _, e := range before {
		known[e.Key] = e
	}
	seen := map[string]bool{}
	out := make([]store.Expiry, 0, len(targets))
	for _, t := range targets {
		if old, ok := known[t.Key]; ok {
			old.Asked, old.Expected, old.Edge, old.Typed = t.Asked, t.Expected, t.Edge, t.Typed
			t = old
		}
		seen[t.Key] = true
		out = append(out, t)
	}
	partial := inv == nil || slices.ContainsFunc(inv.Sources, func(s core.SourceInfo) bool {
		return !s.OK && (s.Kind == core.KindNetwork || s.Kind == core.KindPanel)
	})
	if partial && !o.TypedOnly {
		for _, e := range before {
			if !seen[e.Key] && !e.Asked && !o.ignored(e.Name) {
				out = append(out, e)
			}
		}
	}
	return out
}

// due tells whether an item has to be read now. Certificates change
// without notice and only cost a connection; the registries are asked once
// a week while the end is far.
func due(e store.Expiry, o Options, now time.Time) bool {
	if e.TriedAt.IsZero() {
		return true
	}
	since := now.Sub(e.TriedAt)
	switch {
	case StateOf(e, o, now) == None:
		return since >= 7*24*time.Hour
	case e.Kind == store.ExpiryCertificate:
		return true
	case e.Reason != "" || e.Flag != "" || e.Expires.Sub(now) < window(e, o)+15*24*time.Hour:
		return since >= 20*time.Hour
	}
	return since >= 7*24*time.Hour
}

func (r *Runner) probe(ctx context.Context, items []store.Expiry, o Options, res *Result) {
	ctx, cancel := context.WithTimeout(ctx, runBudget)
	defer cancel()
	now := r.Now()
	queue := map[string][]int{}
	for i, e := range items {
		if due(e, o, now) {
			queue[e.Kind] = append(queue[e.Kind], i)
		}
	}
	urgent := func(e store.Expiry) bool { s := StateOf(e, o, now); return e.Asked || s == Soon || s == Expired }
	take := func(kind string, most int) []int {
		q := queue[kind]
		sort.SliceStable(q, func(a, b int) bool {
			x, y := items[q[a]], items[q[b]]
			if ux, uy := urgent(x), urgent(y); ux != uy {
				return ux
			}
			return x.TriedAt.Before(y.TriedAt)
		})
		if len(q) > most {
			res.Later += len(q) - most
			q = q[:most]
		}
		return q
	}
	var mu sync.Mutex
	read := func(i int) {
		e := items[i] // a copy: written back under the lock
		var got Reading
		err := ctx.Err()
		if err == nil && e.Kind == store.ExpiryDomain {
			got, err = r.Prober.Domain(ctx, e.Name)
		} else if err == nil {
			got, err = r.Prober.Certificate(ctx, e.Name, e.Port, e.Asked)
		}
		mu.Lock()
		defer mu.Unlock()
		if err != nil && ctx.Err() != nil {
			res.Later++ // out of time: it says nothing about the item
			return
		}
		note(&e, got, err, now)
		if err == nil {
			res.Read++
		} else if e.Reason == ReasonLimited {
			res.Later++
		} else if e.Typed.IsZero() && StateOf(e, o, now) != None {
			res.Failed++
		}
		items[i] = e
	}

	var wg sync.WaitGroup
	domains, certs := take(store.ExpiryDomain, maxDomains), take(store.ExpiryCertificate, maxCertificates)
	wg.Go(func() { // one by one: see Net.Pause
		for _, i := range domains {
			read(i)
		}
	})
	jobs := make(chan int)
	for range min(parallel, len(certs)) {
		wg.Go(func() {
			for i := range jobs {
				read(i)
			}
		})
	}
	for _, i := range certs {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
}

// note writes a reading on its item. A failure keeps the last date read.
func note(e *store.Expiry, got Reading, err error, now time.Time) {
	if err != nil {
		e.Reason = reasonOf(err)
		if e.Reason == ReasonLimited {
			return // asked again at the next run
		}
		e.TriedAt = now
		e.Failures++
		if !e.Expected && e.Failures >= failuresBeforeForgotten {
			e.Expires, e.From, e.Flag, e.Warned = time.Time{}, time.Time{}, "", ""
		}
		return
	}
	e.TriedAt, e.ReadAt = now, now
	e.Expires, e.From, e.Flag = got.Expires, got.From, got.Flag
	e.Reason, e.Failures, e.FailWarned = "", 0, false
}

// tell sends the reminders. An item is only marked as sent when a channel
// took the message.
func (r *Runner) tell(ctx context.Context, items, before []store.Expiry, o Options, res *Result) {
	if r.Send == nil {
		return
	}
	now := r.Now()
	ctx = context.WithoutCancel(ctx)
	var warn, renewed, lost []int
	for i, e := range items {
		switch st := StateOf(e, o, now); {
		case st == Soon || st == Expired:
			if e.Warned != level(e, now) {
				warn = append(warn, i)
			}
		case st == OK && e.Warned != "" && e.Reason == "" && e.Flag != FlagAutoRenew:
			at, _ := Date(e)
			if strings.HasPrefix(e.Warned, at.UTC().Format(time.RFC3339)) {
				items[i].Warned = "" // same date: the delay was shortened
				continue
			}
			renewed = append(renewed, i)
		}
		if e.Expected && e.Typed.IsZero() && e.Failures >= failuresBeforeAlert && !e.FailWarned {
			lost = append(lost, i)
		} else if !e.Expected && !e.Expires.IsZero() && e.Failures >= failuresBeforeAlert && !e.FailWarned {
			lost = append(lost, i) // it used to answer
		}
	}
	sort.SliceStable(warn, func(a, b int) bool {
		x, _ := Date(items[warn[a]])
		y, _ := Date(items[warn[b]])
		return x.Before(y)
	})
	send := func(idx []int, one, many string, line func(store.Expiry) string, resolved bool, done func(*store.Expiry)) {
		if len(idx) == 0 {
			return
		}
		title := one
		if len(idx) > 1 {
			title = fmt.Sprintf(many, len(idx))
		}
		lines := make([]string, len(idx))
		for k, i := range idx {
			lines[k] = line(items[i])
		}
		if r.Send(ctx, title, lines, resolved) {
			res.Messages++
			for _, i := range idx {
				done(&items[i])
			}
		}
	}
	send(warn, "une expiration à surveiller", "%d expirations à surveiller", r.line, false, func(e *store.Expiry) { e.Warned = level(*e, now) })
	send(lost, "une date d'expiration illisible", "%d dates d'expiration illisibles", r.line, false, func(e *store.Expiry) { e.FailWarned = true })
	send(renewed, "un renouvellement constaté", "%d renouvellements constatés", r.line, true, func(e *store.Expiry) { e.Warned = "" })
}

// ReasonTexts explain a failed reading, in French like the alerts.
var ReasonTexts = map[string]string{
	ReasonNoHTTPS:    "aucune réponse en HTTPS",
	ReasonNoDNS:      "ce nom ne mène à aucune adresse",
	ReasonPrivate:    "ce nom mène à une adresse privée, que Cairn ne contacte pas de lui-même",
	ReasonOtherName:  "le serveur présente le certificat d'un autre nom",
	ReasonNoRegistry: "le registre de cette extension ne publie pas ses dates",
	ReasonNotFound:   "le registre ne connaît pas ce nom",
	ReasonNoDate:     "le registre répond sans donner de date",
	ReasonIDN:        "ce nom doit s'écrire sous sa forme technique, qui commence par xn--",
	ReasonLimited:    "le registre demande d'attendre avant une nouvelle question",
	ReasonRefused:    "le registre refuse de répondre à cette machine, pour le moment ou pour de bon",
	ReasonRegistry:   "le registre n'a pas répondu correctement",
	ReasonList:       "la liste des registres (IANA) est injoignable",
}

// FlagTexts explain a remark.
var FlagTexts = map[string]string{
	FlagLost:      "nom expiré, en période de récupération : contacte ton registrar tout de suite",
	FlagAutoRenew: "prolongé d'office par le registre : vérifie chez ton registrar que le renouvellement est bien payé",
	FlagOtherName: "ce certificat est établi pour un autre nom",
}

func (r *Runner) line(e store.Expiry) string {
	kind := "Certificat de "
	if e.Kind == store.ExpiryDomain {
		kind = "Domaine "
	}
	name := kind + HostPort(e) + " : "
	at, typed := Date(e)
	if e.Flag == FlagLost {
		return name + FlagTexts[FlagLost]
	}
	if at.IsZero() {
		return name + "date inconnue, " + ReasonTexts[e.Reason]
	}
	day := at.In(r.Loc).Format("02/01/2006")
	if typed {
		day = at.UTC().Format("02/01/2006")
	}
	var text string
	switch days := Days(at, r.Now()); {
	case days < 0:
		text = "expiré depuis le " + day
	case days == 0:
		text = "expire dans moins de 24 h (" + day + ")"
	case days == 1:
		text = "expire dans 1 jour, le " + day
	default:
		text = fmt.Sprintf("expire dans %d jours, le %s", days, day)
	}
	if typed {
		text += " (date saisie à la main)"
	} else if e.Reason != "" {
		text += fmt.Sprintf(" ; date lue le %s, plus lisible depuis : %s", e.ReadAt.In(r.Loc).Format("02/01/2006"), ReasonTexts[e.Reason])
	}
	return name + text
}

// Text is the report of a run.
func (r *Runner) Text(res *Result) string {
	o := r.Options
	o.Defaults()
	now := r.Now()
	groups := map[State][]store.Expiry{}
	for _, e := range res.Items {
		st := StateOf(e, o, now)
		groups[st] = append(groups[st], e)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Expirations au %s\n", now.In(r.Loc).Format("02/01/2006 15:04"))
	for _, g := range []struct {
		state State
		title string
	}{{Expired, "Expirés"}, {Soon, "Bientôt"}, {Unknown, "Date inconnue"}, {OK, "En règle"}} {
		fmt.Fprintf(&b, "\n%s : %d\n", g.title, len(groups[g.state]))
		sort.SliceStable(groups[g.state], func(i, j int) bool {
			x, _ := Date(groups[g.state][i])
			y, _ := Date(groups[g.state][j])
			return x.Before(y)
		})
		for _, e := range groups[g.state] {
			b.WriteString("- " + r.line(e) + "\n")
		}
	}
	fmt.Fprintf(&b, "\nNoms sans certificat à surveiller : %d\n", len(groups[None]))
	if res.Later > 0 {
		fmt.Fprintf(&b, "Reportés au prochain passage : %d\n", res.Later)
	}
	return b.String()
}

// Summary is one line for the audit log.
func (res *Result) Summary() string {
	s := fmt.Sprintf("%d expiré(s), %d bientôt, %d sans date, %d en règle", res.Counts[Expired], res.Counts[Soon], res.Counts[Unknown], res.Counts[OK])
	if res.Failed > 0 {
		s += fmt.Sprintf(" ; %d lecture(s) impossible(s)", res.Failed)
	}
	if res.Later > 0 {
		s += fmt.Sprintf(" ; %d reportée(s)", res.Later)
	}
	return s
}

// ErrStore: this store cannot hold the dates.
var ErrStore = errors.New("this store cannot hold the expiry dates")
