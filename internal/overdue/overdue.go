// Package overdue suspends services whose due date has passed by more than
// a grace period. It reuses the synchronised action path of package action
// (billing first, verification, audit before and after every write) and
// adds the guards an unattended run needs: a simulation mode, a cap on the
// number of actions per run, a circuit breaker when too many services look
// overdue at once, and exclusions.
package overdue

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// Policy says which services may be suspended and how many at a time.
type Policy struct {
	// Apply false (the default) only reports what would be done. It is set
	// by the "mode" of the task configuration, never by a JSON field.
	Apply bool `json:"-"`
	// GraceDays is the number of days after the due date before suspending.
	GraceDays int `json:"grace_days"`
	// MaxPerRun caps the suspensions attempted in one run.
	MaxPerRun int `json:"max_per_run"`
	// AbortAbove stops the run without acting when more services than
	// this look overdue: it usually means a billing bug or a bad import.
	AbortAbove int `json:"abort_above"`
	// MaxDaysOverdue ignores services overdue for longer than this
	// (0: no limit). Very old due dates are often lifetime or one-off
	// products whose date is not maintained.
	MaxDaysOverdue int `json:"max_days_overdue,omitempty"`
	// Sources limits the run to these billing instances (empty: all).
	Sources []string `json:"sources,omitempty"`
	// ExcludeServices, ExcludeCustomers (e-mail) and ExcludeProducts are
	// never suspended.
	ExcludeServices  []string `json:"exclude_services,omitempty"`
	ExcludeCustomers []string `json:"exclude_customers,omitempty"`
	ExcludeProducts  []string `json:"exclude_products,omitempty"`
	// PanelFallback allows the direct panel action when the panel did not
	// follow the billing system. Off by default: the drift report shows it.
	PanelFallback bool `json:"panel_fallback,omitempty"`
}

const (
	DefaultGraceDays  = 7
	DefaultMaxPerRun  = 5
	DefaultAbortAbove = 20
	MaxMaxPerRun      = 50
)

// Defaults fills the zero values.
func (p *Policy) Defaults() {
	if p.GraceDays == 0 {
		p.GraceDays = DefaultGraceDays
	}
	if p.MaxPerRun == 0 {
		p.MaxPerRun = DefaultMaxPerRun
	}
	if p.AbortAbove == 0 {
		p.AbortAbove = DefaultAbortAbove
	}
}

// Validate refuses settings that make an unattended run unsafe.
func (p *Policy) Validate() error {
	var errs []error
	if p.GraceDays < 1 {
		errs = append(errs, errors.New("grace_days must be at least 1"))
	}
	if p.MaxPerRun < 1 || p.MaxPerRun > MaxMaxPerRun {
		errs = append(errs, fmt.Errorf("max_per_run must be between 1 and %d", MaxMaxPerRun))
	}
	if p.AbortAbove < p.MaxPerRun {
		errs = append(errs, errors.New("abort_above must be at least max_per_run"))
	}
	if p.MaxDaysOverdue < 0 || p.MaxDaysOverdue > 0 && p.MaxDaysOverdue <= p.GraceDays {
		errs = append(errs, errors.New("max_days_overdue must be 0 or greater than grace_days"))
	}
	return errors.Join(errs...)
}

// Candidate is an active service past its due date and grace period.
type Candidate struct {
	Service     core.Service `json:"service"`
	DaysOverdue int          `json:"days_overdue"`
}

// Excluded is a service past its grace period that the policy keeps.
type Excluded struct {
	Service core.SourceRef `json:"service"`
	Reason  string         `json:"reason"`
}

// Select returns the candidates, oldest due date first, and the services
// that are overdue but excluded. Only services in the "active" state of a
// billing source that was read successfully are considered.
func Select(inv *core.Inventory, p Policy, now time.Time) ([]Candidate, []Excluded) {
	okSource := map[string]bool{}
	for _, s := range inv.Sources {
		if s.Kind == core.KindBilling && s.OK {
			okSource[s.Name] = true
		}
	}
	set := func(v []string) map[string]bool {
		m := map[string]bool{}
		for _, s := range v {
			m[strings.ToLower(strings.TrimSpace(s))] = true
		}
		return m
	}
	only, exSvc, exCust, exProd := set(p.Sources), set(p.ExcludeServices), set(p.ExcludeCustomers), set(p.ExcludeProducts)

	var cands []Candidate
	var excluded []Excluded
	for _, s := range inv.Services {
		if s.Status != core.StatusActive || s.DueDate.IsZero() || !okSource[s.Ref.Instance] {
			continue
		}
		if len(only) > 0 && !only[strings.ToLower(s.Ref.Instance)] {
			continue
		}
		days := int(now.Sub(s.DueDate) / (24 * time.Hour))
		if days < p.GraceDays {
			continue
		}
		reason := ""
		switch {
		case s.Ref.System == core.SystemExtension:
			// Nothing it says is enough to cut someone off with nobody looking.
			reason = "apporté par une extension : à suspendre à la main"
		case exSvc[strings.ToLower(s.Ref.String())]:
			reason = "service exclu"
		case s.CustomerEmail != "" && exCust[strings.ToLower(s.CustomerEmail)]:
			reason = "client exclu"
		case s.Product != "" && exProd[strings.ToLower(s.Product)]:
			reason = "produit exclu"
		case p.MaxDaysOverdue > 0 && days > p.MaxDaysOverdue:
			reason = fmt.Sprintf("échéance dépassée de %d jours, au-delà de max_days_overdue", days)
		}
		if reason != "" {
			excluded = append(excluded, Excluded{Service: s.Ref, Reason: reason})
			continue
		}
		cands = append(cands, Candidate{Service: s, DaysOverdue: days})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if !cands[i].Service.DueDate.Equal(cands[j].Service.DueDate) {
			return cands[i].Service.DueDate.Before(cands[j].Service.DueDate)
		}
		return cands[i].Service.Ref.String() < cands[j].Service.Ref.String()
	})
	return cands, excluded
}

// errChanged: the service is no longer to be suspended, for this reason.
type errChanged string

func (e errChanged) Error() string { return string(e) }

// still tells why a candidate read again must be left alone: the inventory
// may be hours old, and the customer may have paid since.
func still(p Policy, now time.Time) func(core.Service) error {
	return func(s core.Service) error {
		switch {
		case s.Status != core.StatusActive:
			return errChanged("n'est plus actif dans la facturation depuis la dernière lecture")
		case s.DueDate.IsZero() || int(now.Sub(s.DueDate)/(24*time.Hour)) < p.GraceDays:
			return errChanged("échéance changée depuis la dernière lecture : il a sans doute été payé")
		}
		return nil
	}
}

// Outcome is what happened to one candidate.
type Outcome string

const (
	WouldSuspend Outcome = "would_suspend" // simulation
	Suspended    Outcome = "suspended"
	BillingOnly  Outcome = "billing_only" // billing suspended, panel did not follow
	Skipped      Outcome = "skipped"      // no safe plan (no link, adapter without actions)
	Deferred     Outcome = "deferred"     // over the cap, next run
	Failed       Outcome = "failed"
)

type Item struct {
	Candidate
	Server  string   `json:"server,omitempty"`
	Outcome Outcome  `json:"outcome"`
	Detail  string   `json:"detail,omitempty"`
	Log     []string `json:"log,omitempty"` // lines printed by the action runner
}

// Result is the report of one run.
type Result struct {
	Time     time.Time  `json:"time"`
	Apply    bool       `json:"apply"`
	Policy   Policy     `json:"policy"`
	Aborted  string     `json:"aborted,omitempty"`
	Items    []Item     `json:"items"`
	Excluded []Excluded `json:"excluded,omitempty"`
	Errors   []string   `json:"source_errors,omitempty"`
}

// Count returns the number of items with this outcome.
func (r *Result) Count(o Outcome) int {
	n := 0
	for _, it := range r.Items {
		if it.Outcome == o {
			n++
		}
	}
	return n
}

// Summary is one line for the audit log and the scheduler.
func (r *Result) Summary() string {
	mode := "simulation"
	if r.Apply {
		mode = "réel"
	}
	if r.Aborted != "" {
		return fmt.Sprintf("%s : arrêté sans agir, %s", mode, r.Aborted)
	}
	if r.Apply {
		return fmt.Sprintf("%s : %d suspendu(s), %d facturation seule, %d échec(s), %d ignoré(s), %d reporté(s), %d exclu(s)",
			mode, r.Count(Suspended), r.Count(BillingOnly), r.Count(Failed), r.Count(Skipped), r.Count(Deferred), len(r.Excluded))
	}
	return fmt.Sprintf("%s : %d à suspendre, %d ignoré(s), %d reporté(s), %d exclu(s)",
		mode, r.Count(WouldSuspend), r.Count(Skipped), r.Count(Deferred), len(r.Excluded))
}

// Runner applies a policy to an inventory.
type Runner struct {
	Store   store.Store
	Resolve action.Resolver
	Actor   string // e.g. "cairn:overdue"
	Now     func() time.Time
	Settle  time.Duration
	Take    func(ctx context.Context, names ...string) (release func(), err error) // see action.Runner
}

// Run selects the candidates and, when the policy says so, suspends at
// most MaxPerRun of them. It stops at the first failure that is not
// "the panel did not follow". When it acts, the run is written to the
// audit log (action "overdue.run", intent then result) and each suspension
// through package action. A simulation writes nothing.
func (r *Runner) Run(ctx context.Context, inv *core.Inventory, p Policy) (*Result, error) {
	p.Defaults()
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if r.Actor == "" {
		return nil, errors.New("actor is required for the audit log")
	}
	now := r.Now()
	opID := "overdue-" + now.UTC().Format("20060102T150405")
	res := &Result{Time: now, Apply: p.Apply, Policy: p}
	for _, e := range inv.Errors {
		res.Errors = append(res.Errors, e.Source+": "+e.Err)
	}
	cands, excluded := Select(inv, p, now)
	res.Excluded = excluded

	if len(cands) > p.AbortAbove {
		res.Aborted = fmt.Sprintf("%d services en retard, plus que abort_above (%d) : vérifie la facturation avant de relever le seuil", len(cands), p.AbortAbove)
		for _, c := range cands {
			res.Items = append(res.Items, Item{Candidate: c, Outcome: Deferred})
		}
		if !p.Apply {
			return res, nil
		}
		return res, r.audit(ctx, opID, store.StepFailed, res.Summary())
	}
	if p.Apply && len(cands) > 0 {
		if err := r.audit(ctx, opID, store.StepIntent, fmt.Sprintf("%d candidat(s), au plus %d action(s)", len(cands), p.MaxPerRun)); err != nil {
			return nil, fmt.Errorf("audit log unavailable, nothing was done: %w", err)
		}
	}

	attempts := 0
	stopped := ""
	for _, c := range cands {
		it := Item{Candidate: c}
		if stopped != "" {
			it.Outcome, it.Detail = Deferred, stopped
			res.Items = append(res.Items, it)
			continue
		}
		plan, err := action.NewPlan(inv, action.Suspend, c.Service.Ref.String(), r.Resolve)
		if err != nil {
			it.Outcome, it.Detail = Skipped, err.Error()
			res.Items = append(res.Items, it)
			continue
		}
		it.Server = plan.Server.Ref.String()
		if attempts >= p.MaxPerRun {
			it.Outcome, it.Detail = Deferred, fmt.Sprintf("plafond de %d action(s) par passage atteint", p.MaxPerRun)
			res.Items = append(res.Items, it)
			continue
		}
		attempts++
		if !p.Apply {
			it.Outcome = WouldSuspend
			res.Items = append(res.Items, it)
			continue
		}
		var out bytes.Buffer
		it.Outcome, it.Detail = r.suspend(ctx, plan, p, now, &out)
		it.Log = lines(out.String())
		if it.Outcome == Skipped {
			attempts-- // nothing was done
		}
		res.Items = append(res.Items, it)
		if it.Outcome == Failed {
			stopped = "passage arrêté après un échec"
		}
	}

	if !p.Apply || len(cands) == 0 {
		return res, nil
	}
	step := store.StepDone
	if res.Count(Failed) > 0 {
		step = store.StepFailed
	}
	if err := r.audit(ctx, opID, step, res.Summary()); err != nil {
		return res, err
	}
	return res, nil
}

func (r *Runner) suspend(ctx context.Context, plan *action.Plan, p Policy, now time.Time, out io.Writer) (Outcome, string) {
	confirms := 0
	ar := &action.Runner{
		Store: r.Store, Actor: r.Actor, Out: out, Now: r.Now, Settle: r.Settle, Take: r.Take, Still: still(p, now),
		// The policy is the confirmation of the billing action. The direct
		// panel action (second confirmation) needs panel_fallback.
		Confirm: func(_, _ string) bool {
			confirms++
			return confirms == 1 || p.PanelFallback
		},
	}
	err := ar.Run(ctx, plan)
	var changed errChanged
	switch {
	case errors.As(err, &changed):
		return Skipped, changed.Error()
	case err == nil:
		return Suspended, ""
	case errors.Is(err, action.ErrInUse): // nothing was done: next time
		return Skipped, "une autre opération est en cours sur ce serveur"
	case confirms >= 2 && !p.PanelFallback && errors.Is(err, action.ErrAborted):
		return BillingOnly, "facturation suspendue, le panel n'a pas suivi (action directe non autorisée : panel_fallback)"
	default:
		return Failed, err.Error()
	}
}

func (r *Runner) audit(ctx context.Context, opID string, step store.AuditStep, detail string) error {
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if len(detail) > 300 {
		detail = strings.ToValidUTF8(detail[:300], "")
	}
	return r.Store.AppendAudit(actx, store.AuditEvent{
		Time: r.Now(), Actor: r.Actor, Action: "overdue.run", Target: "overdue", Step: step, OpID: opID, Detail: detail,
	})
}

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

// WriteText prints the result in French for a report file or a terminal.
func (r *Result) WriteText(w io.Writer, loc *time.Location) {
	fmt.Fprintf(w, "Suspension des impayés, %s\n", r.Time.In(loc).Format("02/01/2006 15:04"))
	fmt.Fprintf(w, "Règle : %d jours de grâce après l'échéance, au plus %d action(s) par passage, arrêt au-delà de %d candidats\n",
		r.Policy.GraceDays, r.Policy.MaxPerRun, r.Policy.AbortAbove)
	if !r.Apply {
		fmt.Fprintln(w, "Mode simulation : rien n'a été modifié.")
	}
	fmt.Fprintln(w, r.Summary())
	labels := map[Outcome]string{
		WouldSuspend: "à suspendre", Suspended: "suspendu", BillingOnly: "facturation seule",
		Skipped: "ignoré", Deferred: "reporté", Failed: "ÉCHEC",
	}
	if len(r.Items) > 0 {
		fmt.Fprintln(w)
	}
	for _, it := range r.Items {
		fmt.Fprintf(w, "- %s %q (%s), échéance %s, retard %d j : %s",
			it.Service.Ref, it.Service.Name, it.Service.CustomerEmail, it.Service.DueDate.In(loc).Format("02/01/2006"), it.DaysOverdue, labels[it.Outcome])
		if it.Server != "" {
			fmt.Fprintf(w, ", serveur %s", it.Server)
		}
		if it.Detail != "" {
			fmt.Fprintf(w, " (%s)", it.Detail)
		}
		fmt.Fprintln(w)
		for _, l := range it.Log {
			fmt.Fprintf(w, "    %s\n", l)
		}
	}
	if len(r.Excluded) > 0 {
		fmt.Fprintln(w, "\nExclus :")
		for _, e := range r.Excluded {
			fmt.Fprintf(w, "- %s : %s\n", e.Service, e.Reason)
		}
	}
	if len(r.Errors) > 0 {
		fmt.Fprintln(w, "\nSources en erreur (leurs services ne sont pas évalués) :")
		for _, e := range r.Errors {
			fmt.Fprintf(w, "- %s\n", e)
		}
	}
}
