package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/backupcheck"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/expiry"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/monthly"
	"github.com/kenyrb974/cairn/internal/overdue"
	"github.com/kenyrb974/cairn/internal/store"
)

// Deps is what the built-in tasks need from the rest of Cairn.
type Deps struct {
	Store   store.Store
	Collect func(ctx context.Context) *core.Inventory // reads every source
	Resolve action.Resolver
	// PaymentSources is asked at each run: an extension may come or go.
	PaymentSources func() []finance.PaymentSource
	// AllSources: PaymentSources knows the extensions too, so a source it
	// leaves out is gone.
	AllSources  bool
	FinancePath string // finance.json
	// Finance replaces FinancePath (settings of the console). Its error is
	// os.ErrNotExist when there are none.
	Finance func() (*finance.Settings, error)
	// MonthlyFile is what the file of the month holds (nil: everything).
	MonthlyFile func() monthly.Choice
	Publisher   Publisher // default: the store, and files in reports_dir
	// Alerts receives each inventory a task saves, and the overdue runs
	// that need a human although they did not fail (nil: none).
	Alerts *alert.Monitor
	// OneShot is a single run from the command line: its monitor has no
	// memory, so the inventory is not compared (every lasting problem
	// would be sent again at each run; `cairn drift -alert` does that).
	OneShot bool
	// SelfBackup saves Cairn itself (nil: this process cannot).
	SelfBackup func(ctx context.Context) (string, error)
	// RestoreTest saves Cairn, then restores it for a try (nil: it cannot).
	RestoreTest func(ctx context.Context) (string, error)
	Expiry      expiry.Prober                                                          // reads the expiry dates; nil: the real registries and servers
	Settle      time.Duration                                                          // wait before checking that a panel followed
	Take        func(ctx context.Context, names ...string) (release func(), err error) // reserves a server, see action.Runner
	Now         func() time.Time
}

func (d Deps) finance() (*finance.Settings, error) {
	if d.Finance != nil {
		return d.Finance()
	}
	return finance.LoadSettings(d.FinancePath)
}

// Report is the output of a reporting task.
type Report struct {
	Task  string
	Title string
	Time  time.Time
	Text  string
	Data  any    // written as JSON next to the text
	Files []File // written as they are next to the text, never kept in the store
	Alert bool   // something needs a human (high drift, failed suspension...)
}

type File struct {
	Name string
	Data []byte
}

// Publisher delivers reports. DirPublisher writes files; an alerting
// channel (webhook, e-mail) can implement the same interface.
type Publisher interface {
	Publish(ctx context.Context, r Report) error
}

// DirPublisher writes <task>-<date>.txt and .json in Dir, readable by the
// owner only: reports name customers.
type DirPublisher struct {
	Dir string
	Loc *time.Location
}

func (p DirPublisher) Publish(_ context.Context, r Report) error {
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		return err
	}
	base := filepath.Join(p.Dir, r.Task+"-"+r.Time.In(p.Loc).Format("2006-01-02_1504"))
	if err := os.WriteFile(base+".txt", []byte(r.Text), 0o600); err != nil {
		return err
	}
	for _, f := range r.Files {
		if err := os.WriteFile(filepath.Join(p.Dir, filepath.Base(f.Name)), f.Data, 0o600); err != nil {
			return err
		}
	}
	if r.Data == nil {
		return nil
	}
	raw, err := json.MarshalIndent(r.Data, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(base+".json", append(raw, '\n'), 0o600)
}

// StorePublisher keeps the last report of each task, for the console.
type StorePublisher struct{ Store store.TaskRunStore }

// maxReport bounds a report kept in the store.
const maxReport = 256 << 10

func (p StorePublisher) Publish(ctx context.Context, r Report) error {
	text := r.Text
	if len(text) > maxReport {
		text = strings.ToValidUTF8(text[:maxReport], "") + "\n[...]\n"
	}
	return p.Store.SaveTaskReport(ctx, store.TaskReport{Task: r.Task, At: r.Time.UTC(), Text: text})
}

type publishers []Publisher

func (ps publishers) Publish(ctx context.Context, r Report) error {
	var errs []error
	for _, p := range ps {
		errs = append(errs, p.Publish(ctx, r))
	}
	return errors.Join(errs...)
}

// Build turns the configuration into tasks.
func Build(c *Config, d Deps) ([]Task, error) {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Publisher == nil {
		var ps publishers
		if ts, ok := d.Store.(store.TaskRunStore); ok {
			ps = append(ps, StorePublisher{ts})
		}
		if !c.NoFiles {
			ps = append(ps, DirPublisher{Dir: c.ReportsDir, Loc: c.Loc})
		}
		d.Publisher = ps
	}
	b := builder{d: d, loc: c.Loc}
	runs := map[string]func(context.Context) (string, error){
		NameInventory:    b.inventory,
		NameFinanceSync:  b.financeSync,
		NameDriftReport:  b.driftReport,
		NameWeeklyReport: b.weeklyReport,
		NameMonthlyFile:  b.monthlyFile,
		NameDuesReminder: b.duesReminder,
		NameSelfBackup:   b.selfBackup,
		NameRestoreTest:  b.restoreTest,
	}
	if c.Expiry != nil {
		opts := c.Expiry.Options
		runs[NameExpiry] = func(ctx context.Context) (string, error) { return b.expiry(ctx, opts) }
	}
	if c.BackupCheck != nil {
		most := int64(c.BackupCheck.MaxGB) << 30
		runs[NameBackupCheck] = func(ctx context.Context) (string, error) { return b.backupCheck(ctx, most) }
	}
	if c.Overdue != nil {
		policy := c.Overdue.Policy
		runs[NameOverdue] = func(ctx context.Context) (string, error) { return b.overdue(ctx, policy) }
	}
	var out []Task
	for name, s := range c.specs() {
		sch, err := ParseSchedule(s.Schedule, c.Loc)
		if err != nil {
			return nil, err
		}
		// Cairn's own backup reads its database, not the sources: like the one
		// started by hand, it holds nobody up.
		own := name == NameSelfBackup || name == NameRestoreTest
		var limit time.Duration
		if own {
			limit = ownBackupLimit
		}
		out = append(out, Task{Name: name, Schedule: sch, Run: runs[name],
			AtOnce: name == NameInventory, NoCatchUp: name == NameOverdue, Quiet: name == NameInventory && c.QuietInventory,
			Apart: name == NameExpiry || own, Limit: limit, Long: name == NameBackupCheck})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ownBackupLimit is how long a backup of Cairn, or its trial, may take.
const ownBackupLimit = 2 * time.Hour

type builder struct {
	d   Deps
	loc *time.Location
}

func (b builder) collectAndSave(ctx context.Context) (*core.Inventory, error) {
	inv := b.d.Collect(ctx)
	if err := b.d.Store.SaveInventory(ctx, inv); err != nil {
		return inv, fmt.Errorf("save inventory: %w", err)
	}
	if !b.d.OneShot {
		b.d.Alerts.Inventory(context.WithoutCancel(ctx), inv)
	}
	return inv, nil
}

func (b builder) inventory(ctx context.Context) (string, error) {
	inv, err := b.collectAndSave(httpx.Routine(ctx))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d services, %d serveurs, %d source(s) en erreur", len(inv.Services), len(inv.Servers), len(inv.Errors)), nil
}

func (b builder) financeSync(ctx context.Context) (string, error) {
	settings, err := b.d.finance()
	if err != nil {
		return "", err
	}
	ls, ok := b.d.Store.(finance.LedgerStore)
	if !ok {
		return "", errors.New("this store cannot hold the ledger")
	}
	var sources []finance.PaymentSource
	if b.d.PaymentSources != nil {
		sources = b.d.PaymentSources()
	}
	bs, hasBills := b.d.Store.(finance.BillStore)
	if hasBills && b.d.AllSources {
		if err := finance.ForgetGone(ctx, bs, sources); err != nil {
			return "", err
		}
	}
	if len(sources) == 0 {
		return "", errors.New("no billing source (clientxcms, whmcs, fossbilling, or an extension that gives its invoices)")
	}
	l := &finance.Ledger{Store: ls, Now: b.d.Now, Actor: Actor}
	inv := b.d.Collect(ctx)
	var parts []string
	var errs []error
	for _, r := range finance.Sync(ctx, l, sources, inv, settings, time.Time{}, b.loc) {
		parts = append(parts, fmt.Sprintf("%s %d ajoutée(s), %d déjà inscrite(s), %d à 0 € ignorée(s)", r.Source, r.Added, r.Skipped, r.Zero))
		if r.Foreign > 0 {
			parts = append(parts, fmt.Sprintf("%s %d dans une autre monnaie que l'euro, non inscrite(s)", r.Source, r.Foreign))
		}
		if r.Credit > 0 {
			parts = append(parts, fmt.Sprintf("%s %d payée(s) avec le solde du client, non inscrite(s)", r.Source, r.Credit))
		}
		if r.Err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.Source, r.Err))
		}
	}
	if hasBills {
		for src, err := range finance.SyncUnpaid(ctx, bs, sources, b.d.Now(), b.loc) {
			errs = append(errs, fmt.Errorf("%s, impayés : %w", src, err))
		}
	}
	return strings.Join(parts, " ; "), errors.Join(errs...)
}

// remindAt: days before the deadline when the reminder is sent. Late ones
// are sent on the first day, then once a week.
var remindAt = []int{7, 3, 1, 0}

func (b builder) monthlyFile(ctx context.Context) (string, error) {
	settings, err := b.d.finance()
	if err != nil {
		return "", err
	}
	choice := monthly.Everything()
	if b.d.MonthlyFile != nil {
		choice = b.d.MonthlyFile()
	}
	now := b.d.Now()
	first, _ := monthly.Parse("", now, b.loc)
	inv, err := b.d.Store.LatestInventory(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", fmt.Errorf("inventory: %w", err)
	}
	if inv == nil {
		inv = &core.Inventory{}
	}
	m, err := monthly.Load(ctx, monthly.Source{Store: b.d.Store, Settings: settings, Inv: inv, Loc: b.loc, Now: now}, first)
	if err != nil {
		return "", err
	}
	raw, err := m.Bytes(choice)
	if err != nil {
		return "", err
	}
	// The report of a task is read by more people than the accounts: no
	// figure in it.
	text := fmt.Sprintf("Le dossier de %s est prêt.\n\nÀ télécharger dans Comptabilité, Dossier du mois.\nContenu : %s\n", monthly.Label(first), monthly.Contents(choice))
	if err := b.d.Publisher.Publish(ctx, Report{Task: NameMonthlyFile, Title: "Dossier du mois", Time: now, Text: text, Files: []File{{Name: m.Name(), Data: raw}}}); err != nil {
		return "", err
	}
	b.d.Alerts.MonthlyFile(context.WithoutCancel(ctx), monthly.Label(first))
	return "dossier de " + monthly.Label(first) + " prêt", nil
}

func (b builder) duesReminder(ctx context.Context) (string, error) {
	bs, ok := b.d.Store.(finance.BillStore)
	ls, ok2 := b.d.Store.(finance.LedgerStore)
	if !ok || !ok2 {
		return "", errors.New("this store cannot hold the bills")
	}
	// Without finance.json, only the bills entered by hand are followed.
	settings, err := b.d.finance()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	entries, err := ls.Entries(ctx, finance.EntryFilter{})
	if err != nil {
		return "", err
	}
	bills, err := bs.Bills(ctx)
	if err != nil {
		return "", err
	}
	skips, err := bs.Skips(ctx)
	if err != nil {
		return "", err
	}
	recv, err := bs.Receivables(ctx)
	if err != nil {
		return "", err
	}
	today := finance.DayIn(b.d.Now(), b.loc)
	dues := finance.BuildDues(bills, skips, settings, entries, today)
	var remind, toPay, owed []string
	open := []finance.Due{}
	for _, d := range dues {
		if d.Kind == finance.Receipt || !d.Open() || d.Running || d.Days > 30 {
			continue
		}
		open = append(open, d)
		line := fmt.Sprintf("%s : %s avant le %s", strings.TrimSpace(d.Party+" "+d.Label), d.Remaining, d.Date.Format("02/01/2006"))
		if d.Estimated {
			line += " (estimation)"
		}
		if d.Late() {
			line += fmt.Sprintf(", en retard de %d j", -d.Days)
		}
		toPay = append(toPay, line)
		if slices.Contains(remindAt, d.Days) || d.Late() && (-d.Days-1)%7 == 0 {
			remind = append(remind, line)
		}
	}
	debtors := finance.BuildDebtors(recv, dues, entries, today)
	late := 0
	for _, p := range debtors {
		if p.Late == 0 {
			continue
		}
		late++
		owed = append(owed, fmt.Sprintf("%s : %s, en retard de %d j", p.Party, p.Late, p.DaysLate))
	}
	var t bytes.Buffer
	fmt.Fprintf(&t, "Échéances du %s\n\nÀ payer dans les 30 jours ou en retard\n", today.Format("02/01/2006"))
	list := func(lines []string) {
		if len(lines) == 0 {
			fmt.Fprintln(&t, "- rien")
		}
		for _, l := range lines {
			fmt.Fprintln(&t, "- "+l)
		}
	}
	list(toPay)
	fmt.Fprintln(&t, "\nClients en retard")
	list(owed)
	b.d.Alerts.Due(context.WithoutCancel(ctx), remind)
	err = b.d.Publisher.Publish(ctx, Report{Task: NameDuesReminder, Title: "Échéances", Time: b.d.Now(), Text: t.String(),
		Data: map[string]any{"to_pay": open, "debtors": debtors}, Alert: len(remind) > 0})
	return fmt.Sprintf("%d échéance(s) à payer, %d rappel(s) envoyé(s), %d client(s) en retard", len(toPay), len(remind), late), err
}

// prober is shared: it remembers the list of the registries, and those
// that asked to wait, when the settings change.
var prober = &expiry.Net{}

// expiry checks domain names and certificates. It works on the inventory
// that was saved: it does not read the sources.
func (b builder) expiry(ctx context.Context, o expiry.Options) (string, error) {
	es, ok := b.d.Store.(store.ExpiryStore)
	if !ok {
		return "", expiry.ErrStore
	}
	inv, err := b.d.Store.LatestInventory(ctx)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	r := &expiry.Runner{Store: es, Prober: b.d.Expiry, Send: b.d.Alerts.Expiry, Options: o, Loc: b.loc, Now: b.d.Now}
	if r.Prober == nil {
		r.Prober = prober
	}
	res, err := r.Run(ctx, inv)
	if res == nil {
		return "", err
	}
	perr := b.d.Publisher.Publish(ctx, Report{Task: NameExpiry, Title: "Expirations", Time: b.d.Now(), Text: r.Text(res), Data: res.Items,
		Alert: res.Counts[expiry.Expired]+res.Counts[expiry.Soon] > 0})
	return res.Summary(), errors.Join(err, perr)
}

// backupCheck works on the inventory that was saved. The next reading of the
// systems marks the backups, and warns about the damaged ones (D12).
func (b builder) backupCheck(ctx context.Context, most int64) (string, error) {
	cs, ok := b.d.Store.(store.BackupCheckStore)
	if !ok {
		return "", backupcheck.ErrStore
	}
	inv, err := b.d.Store.LatestInventory(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return "aucune lecture des systèmes pour l'instant", nil
	}
	if err != nil {
		return "", err
	}
	r := &backupcheck.Runner{Store: cs, Adapter: b.d.Resolve, Now: b.d.Now, Max: most}
	res, err := r.Run(ctx, inv)
	if res == nil {
		return "", err
	}
	perr := b.d.Publisher.Publish(context.WithoutCancel(ctx), Report{Task: NameBackupCheck, Title: "Lecture des sauvegardes", Time: b.d.Now(), Text: res.Text(b.loc), Data: res,
		Alert: res.Count(store.BackupDamaged) > 0})
	return res.Summary(), errors.Join(err, perr)
}

func (b builder) selfBackup(ctx context.Context) (string, error) {
	if b.d.SelfBackup == nil {
		return "", errors.New("la base de ce Cairn ne sait pas être sauvegardée ainsi")
	}
	return b.d.SelfBackup(ctx)
}

func (b builder) restoreTest(ctx context.Context) (string, error) {
	if b.d.RestoreTest == nil {
		return "", errors.New("la base de ce Cairn ne permet pas d'essayer une restauration")
	}
	return b.d.RestoreTest(ctx)
}

func (b builder) driftReport(ctx context.Context) (string, error) {
	inv, err := b.collectAndSave(ctx)
	if err != nil {
		return "", err
	}
	r := drift.Analyze(inv)
	var t bytes.Buffer
	now := b.d.Now()
	fmt.Fprintf(&t, "Rapport d'écarts du %s\n\n", now.In(b.loc).Format("02/01/2006 15:04"))
	writeDrift(&t, r)
	writeSourceErrors(&t, inv)
	summary := driftCounts(r)
	err = b.d.Publisher.Publish(ctx, Report{Task: NameDriftReport, Title: "Rapport d'écarts", Time: now, Text: t.String(), Data: r, Alert: r.HasHigh()})
	return summary, err
}

func (b builder) weeklyReport(ctx context.Context) (string, error) {
	now := b.d.Now()
	since := now.AddDate(0, 0, -7)
	inv, err := b.collectAndSave(ctx)
	if err != nil {
		return "", err
	}
	stats := core.ComputeStats(inv)
	dr := drift.Analyze(inv)

	events, err := b.d.Store.ListAudit(ctx, store.AuditFilter{Since: since, Limit: 10000})
	if err != nil {
		return "", fmt.Errorf("audit log: %w", err)
	}
	type count struct{ done, failed int }
	actions := map[string]*count{}
	for _, e := range events {
		c := actions[e.Action]
		if c == nil {
			c = &count{}
			actions[e.Action] = c
		}
		switch e.Step {
		case store.StepDone:
			c.done++
		case store.StepFailed, store.StepUnknown:
			c.failed++
		}
	}

	var t bytes.Buffer
	fmt.Fprintf(&t, "Rapport hebdomadaire, du %s au %s\n\n", since.In(b.loc).Format("02/01/2006"), now.In(b.loc).Format("02/01/2006"))
	fmt.Fprintln(&t, "Sources")
	for _, s := range stats.Sources {
		if !s.OK {
			fmt.Fprintf(&t, "- %s (%s) : ÉCHEC de lecture\n", s.Source, s.System)
			continue
		}
		fmt.Fprintf(&t, "- %s (%s) :%s\n", s.Source, s.System, sourceLine(s))
	}
	fmt.Fprintf(&t, "\nÉcarts : %s\n", driftCounts(dr))

	data := map[string]any{"from": since, "to": now, "stats": stats, "drift_counts": dr.Counts}
	if ls, ok := b.d.Store.(finance.LedgerStore); ok {
		monthStart := time.Date(now.In(b.loc).Year(), now.In(b.loc).Month(), 1, 0, 0, 0, 0, time.UTC)
		entries, err := ls.Entries(ctx, finance.EntryFilter{Kind: finance.Receipt, From: minTime(monthStart, finance.DayIn(since, b.loc).Time)})
		if err == nil {
			var week, month finance.Cents
			weekStart := finance.DayIn(since, b.loc).Time
			for _, e := range entries {
				if !e.Date.Before(weekStart) {
					week += e.Amount
				}
				if !e.Date.Before(monthStart) {
					month += e.Amount
				}
			}
			fmt.Fprintf(&t, "\nRecettes : %s sur 7 jours, %s depuis le début du mois\n", week, month)
			data["receipts_week"], data["receipts_month"] = week, month
		}
	}

	names := make([]string, 0, len(actions))
	for n := range actions {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintln(&t, "\nJournal d'audit (7 jours)")
	if len(names) == 0 {
		fmt.Fprintln(&t, "- aucune opération")
	}
	failed := 0
	for _, n := range names {
		c := actions[n]
		failed += c.failed
		fmt.Fprintf(&t, "- %s : %d réussie(s), %d échec(s)\n", n, c.done, c.failed)
	}
	data["audit"] = actions
	writeSourceErrors(&t, inv)

	summary := fmt.Sprintf("%d opération(s) au journal, %d échec(s) ; écarts %s", len(events), failed, driftCounts(dr))
	err = b.d.Publisher.Publish(ctx, Report{Task: NameWeeklyReport, Title: "Rapport hebdomadaire", Time: now, Text: t.String(), Data: data, Alert: failed > 0 || dr.HasHigh()})
	return summary, err
}

func (b builder) overdue(ctx context.Context, p overdue.Policy) (string, error) {
	inv := b.d.Collect(ctx)
	r := &overdue.Runner{Store: b.d.Store, Resolve: b.d.Resolve, Actor: "cairn:overdue", Now: b.d.Now, Settle: b.d.Settle, Take: b.d.Take}
	res, err := r.Run(ctx, inv, p)
	if res == nil {
		return "", err
	}
	var t bytes.Buffer
	res.WriteText(&t, b.loc)
	attention := res.Aborted != "" || res.Count(overdue.Failed) > 0 || res.Count(overdue.BillingOnly) > 0
	perr := b.d.Publisher.Publish(ctx, Report{Task: NameOverdue, Title: "Suspension des impayés", Time: res.Time, Text: t.String(), Data: res, Alert: attention})
	if err == nil && res.Count(overdue.Failed) > 0 {
		err = errors.New("au moins une suspension a échoué, voir le rapport")
	}
	if attention && err == nil && perr == nil { // an error is reported by the scheduler
		b.d.Alerts.ActionFailed(context.WithoutCancel(ctx), Actor, "task."+NameOverdue, "tasks", res.Summary())
	}
	return res.Summary(), errors.Join(err, perr)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func driftCounts(r *drift.Report) string {
	return fmt.Sprintf("haute %d, moyenne %d, basse %d, info %d",
		r.Counts[drift.High], r.Counts[drift.Medium], r.Counts[drift.Low], r.Counts[drift.Info])
}

func writeDrift(t *bytes.Buffer, r *drift.Report) {
	if len(r.Findings) == 0 {
		fmt.Fprintln(t, "Aucun écart détecté.")
	}
	for _, f := range r.Findings {
		fmt.Fprintf(t, "- [%s, %s] %s\n", f.Code, f.Severity, f.Message)
	}
	fmt.Fprintf(t, "\nÉcarts : %s\n", driftCounts(r))
	if len(r.NotEvaluated) > 0 {
		fmt.Fprintln(t, "\nRègles non évaluées :")
		for _, s := range r.NotEvaluated {
			fmt.Fprintf(t, "- %s : %s\n", s.Code, s.Reason)
		}
	}
}

func writeSourceErrors(t *bytes.Buffer, inv *core.Inventory) {
	if len(inv.Errors) == 0 {
		return
	}
	fmt.Fprintln(t, "\nSources en erreur :")
	for _, e := range inv.Errors {
		fmt.Fprintf(t, "- %s : %s\n", e.Source, e.Err)
	}
}

func sourceLine(s core.SourceStats) string {
	var b strings.Builder
	if s.Customers > 0 {
		fmt.Fprintf(&b, " clients %d", s.Customers)
	}
	if s.Services > 0 {
		fmt.Fprintf(&b, " services %d (actifs %d, suspendus %d)", s.Services, s.ServicesByStatus[core.StatusActive], s.ServicesByStatus[core.StatusSuspended])
	}
	if s.Servers > 0 {
		fmt.Fprintf(&b, " serveurs %d (suspendus %d)", s.Servers, s.ServersSuspended)
	}
	if s.Nodes > 0 {
		fmt.Fprintf(&b, " nœuds %d", s.Nodes)
	}
	if s.VMs > 0 || s.Containers > 0 {
		fmt.Fprintf(&b, " VM %d, conteneurs %d", s.VMs, s.Containers)
	}
	if s.Zones > 0 {
		fmt.Fprintf(&b, " zones %d, DNS %d", s.Zones, s.DNSRecords)
	}
	if b.Len() == 0 {
		return " rien à signaler"
	}
	return b.String()
}
