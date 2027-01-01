package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/automate"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/selfbackup"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// The long works: started from the page that needs one, followed, stopped
// and resumed here. Package jobs runs them.

const (
	jobsPath  = "/operations"
	jobsShown = 100
	jobImport = "finance.import"
	JobBackup = "selfbackup"

	JobRestoreTest = "selfbackup.test"

	poolCopy = "copy" // whole servers, on the disks and the network of the panels
)

func (s *Server) jobRoutes(mux *http.ServeMux) {
	if s.Jobs == nil {
		return
	}
	// Any account passes the guard: each job then asks for the right of its kind.
	mux.HandleFunc("GET "+jobsPath, s.writer("", s.jobsPage))
	mux.HandleFunc("GET "+jobsPath+"/{id}", s.writer("", s.jobPage))
	if s.Settings != nil {
		mux.HandleFunc("POST "+jobLimitsPath, s.writer(store.PermSettings, s.jobLimitsSave))
	}
	mux.HandleFunc("POST "+jobsPath+"/{id}/arreter", s.writer("", s.jobCancel))
	mux.HandleFunc("POST "+jobsPath+"/{id}/reprendre", s.writer("", s.jobResume))
}

// RegisterJobs tells Jobs what this console can do.
func (s *Server) RegisterJobs() {
	s.Jobs.Register(jobs.Kind{Name: jobImport, Label: "Import des paiements", Perm: store.PermFinance, Pool: jobImport, AutoResume: true, Plan: s.planImport})
	if _, ok := s.Store.(store.TransferStore); ok {
		s.registerTransfers()
	}
	if s.Running != nil {
		s.Running.Act = s.actFor
		s.Running.Transfers = s.tellTransfers
		if ns, ok := s.Store.(store.NetguardStore); ok {
			s.Running.Linker = linker{s, ns}
		}
		s.Running.RegisterJobs(s.Jobs)
	}
	if _, ok := s.portalStore(); ok {
		s.registerClientActions()
	}
	if s.Automations != nil {
		s.registerRuleActions()
	}
	if s.SelfBackup != nil {
		s.Jobs.Register(jobs.Kind{Name: JobBackup, Label: "Sauvegarde de Cairn", Perm: store.PermSettings, Pool: JobBackup, Plan: s.planBackup})
		s.Jobs.Register(jobs.Kind{Name: JobRestoreTest, Label: "Essai de restauration de Cairn", Perm: store.PermSettings, Pool: JobBackup, Plan: s.planRestoreTest})
	}
}

// --- payment import ---------------------------------------------------------------------

// planImport has two steps per billing system. A payment already recorded
// is skipped, so a step may run twice.
func (s *Server) planImport(ctx context.Context, j store.Job) ([]jobs.Step, error) {
	if s.Operator == nil {
		return nil, errNoOperator
	}
	sources := s.paymentSources(ctx)
	if len(sources) == 0 {
		return nil, errors.New("aucune source de facturation : relie ClientXCMS ou WHMCS, ou une extension qui apporte ses factures")
	}
	set, err := s.settings()
	if err != nil {
		return nil, fmt.Errorf("configuration des finances : %w", err)
	}
	if set == nil {
		set = &finance.Settings{}
	}
	l, err := s.ledgerFor(j.By)
	if err != nil {
		return nil, err
	}
	// Read by the first step that needs it, to place payments on machines.
	inventory := sync.OnceValue(func() *core.Inventory { return s.Operator.Collect(ctx) })
	bills, hasBills := s.billStore()
	var out []jobs.Step
	for _, src := range sources {
		out = append(out, jobs.Step{Key: "payments:" + src.Name(), Label: "Paiements reçus", About: src.Name(), Run: func(ctx context.Context, p *jobs.Progress) error {
			r := s.importFrom(ctx, j.By, l, src, inventory(), set, p.Set)
			if r.Foreign > 0 {
				p.Note(fmt.Sprintf("%d ajoutée(s), %d déjà inscrite(s), %d sans machine identifiée, %d dans une autre monnaie que l'euro, à inscrire à la main", r.Added, r.Skipped, r.Unplaced, r.Foreign))
			} else {
				p.Note(fmt.Sprintf("%d ajoutée(s), %d déjà inscrite(s), %d sans machine identifiée", r.Added, r.Skipped, r.Unplaced))
			}
			return r.Err
		}})
		if _, ok := src.(finance.UnpaidSource); ok && hasBills {
			out = append(out, jobs.Step{Key: "unpaid:" + src.Name(), Label: "Factures impayées", About: src.Name(), Run: func(ctx context.Context, _ *jobs.Progress) error {
				return finance.SyncUnpaid(ctx, bills, []finance.PaymentSource{src}, s.Now(), s.Loc)[src.Name()]
			}})
		}
	}
	return out, nil
}

// planBackup has one step: half a backup is worth nothing.
func (s *Server) planBackup(_ context.Context, j store.Job) ([]jobs.Step, error) {
	return []jobs.Step{{Key: "backup", Label: "Copie chiffrée, puis relecture", Alone: true, Run: func(ctx context.Context, p *jobs.Progress) error {
		return s.selfBackupNow(ctx, j.By, p)
	}}}, nil
}

func (s *Server) planRestoreTest(_ context.Context, j store.Job) ([]jobs.Step, error) {
	return []jobs.Step{{Key: "test", Label: "Sauvegarde, restauration à l'essai, puis effacement", Alone: true, Run: func(ctx context.Context, p *jobs.Progress) error {
		var done string
		err := s.audited(ctx, j.By, "selfbackup.test", "cairn", "", func() error {
			var err error
			done, err = s.SelfBackup.Test(ctx, p.Set)
			return err
		})
		if done != "" {
			p.Note(done)
		}
		if err != nil && !errors.Is(err, selfbackup.ErrBusy) && !errors.Is(ctx.Err(), context.Canceled) {
			s.Alerts.ActionFailed(context.WithoutCancel(ctx), j.By, "selfbackup.test", "cairn", err.Error())
		}
		return err
	}}}, nil
}

// --- pages ------------------------------------------------------------------------------

type jobRow struct {
	store.Job
	Label   string
	CanAct  bool
	Current *store.JobStep // under way
	Ended   int            // steps done
	Stuck   bool           // nobody does the queue
	About   string         // the page of what it works on
	ByKind  string         // not a person: an automation, an extension, a customer
	ByName  string
	now     time.Time
	needs   string // the area whose write permission is missing to act
}

// jobStuckAfter: a job is started within seconds, unless another one runs
// or no Cairn does the background work.
const jobStuckAfter = time.Minute

func (s *Server) jobRow(j store.Job, v *viewer, lang string) (jobRow, bool) {
	k, ok := s.Jobs.Kind(j.Kind)
	if !ok {
		return jobRow{}, false
	}
	row := jobRow{Job: j, now: s.Now(), Label: k.Label, needs: k.Perm, CanAct: v.CanWrite(k.Perm)}
	if j.Extension != "" { // the same rules as for its pages and its forms
		if v == nil || s.Running == nil || slices.ContainsFunc(j.Needs, func(p string) bool { return !v.CanRead(p) }) {
			return jobRow{}, false
		}
		if j.Kind != extension.JobKindAction && j.Kind != extension.JobKindBackup {
			row.Label = s.Running.JobTitle(j, lang)
		}
		row.CanAct = maySend(v, extension.Screen{Needs: j.Needs})
		if i := slices.IndexFunc(j.Needs, func(p string) bool { return !v.CanWrite(p) && !slices.Contains(readOnlyAreas, p) }); i >= 0 {
			row.needs = j.Needs[i]
		}
	} else if !v.CanRead(k.Perm) {
		return jobRow{}, false
	}
	for i, st := range j.Steps {
		switch st.State {
		case store.JobRunning:
			row.Current = &j.Steps[i]
		case store.JobDone:
			row.Ended++
		}
	}
	return row, true
}

// nameActors writes who asked for each job: a person as they are, an
// automation or an extension by its name when this account may read it.
func (s *Server) nameActors(ctx context.Context, v *viewer, rows []jobRow) error {
	var rules []automate.Rule
	var exts []store.Extension
	for i := range rows {
		row := &rows[i]
		kind, id, ok := strings.Cut(row.By, ":")
		row.ByName = row.By
		if !ok {
			continue
		}
		var err error
		switch kind {
		case "automation":
			row.ByKind, row.ByName = "Automatisation", ""
			if rules == nil && s.Automations != nil {
				if rules, err = s.Automations.Store.AutomationRules(ctx); err != nil {
					return err
				}
			}
			if i := slices.IndexFunc(rules, func(r automate.Rule) bool { return r.ID == id }); i >= 0 && v.CanRead(store.PermAutomations) && maySeeRule(v, rules[i]) {
				row.ByName = rules[i].Name
			}
		case "extension":
			row.ByKind, row.ByName = "Extension", id
			if st, ok := s.proposalStore(); ok && exts == nil {
				if exts, err = st.Extensions(ctx); err != nil {
					return err
				}
			}
			if i := slices.IndexFunc(exts, func(e store.Extension) bool { return e.ID == id }); i >= 0 {
				if m, err := extension.ManifestOf(exts[i], exts[i].Version); err == nil {
					row.ByName = m.Name
				}
			}
		case "client":
			row.ByKind, row.ByName = "Client", id
		}
	}
	return nil
}

func (r jobRow) Bar() barData {
	if r.Current == nil || r.Current.Total == 0 {
		return barData{Pct: 0, Tone: "accent"}
	}
	return barData{Pct: r.Current.Done * 100 / r.Current.Total, Tone: "accent"}
}

func (r jobRow) CanResume() bool { return r.CanAct && !r.Open() && r.State != store.JobDone }

func (s *Server) jobsPage(w http.ResponseWriter, r *http.Request) {
	list, err := s.Jobs.Store.Jobs(r.Context(), jobsShown)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := jobsData{}
	if s.Settings != nil && viewerOf(r).CanWrite(store.PermSettings) {
		st := s.Settings.State()
		d.Copies, d.MaxCopies, d.Version = st.JobLimits.Copies, settings.MaxCopies, st.JobLimitsMeta.Version
	}
	var rows []jobRow
	for _, j := range list {
		if row, ok := s.jobRow(j, viewerOf(r), s.langOf(r)); ok {
			rows = append(rows, row)
		}
	}
	if slices.ContainsFunc(rows, func(r jobRow) bool { return r.Open() }) {
		w.Header().Set("Refresh", "5") // no script: the page asks again
	}
	if err := s.nameActors(r.Context(), viewerOf(r), rows); err != nil {
		s.fail(w, r, err)
		return
	}
	d.Rows = rows
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, http.StatusOK, "jobs", view{Title: "Opérations", Nav: "ledger", Snapshot: snap, Data: d})
}

type jobsData struct {
	Rows      []jobRow
	Copies    int // at once; 0: this account may not change it
	MaxCopies int
	Version   int
}

const jobLimitsPath = settingsHome + "/operations"

// JobLimits tells the runner how many jobs of a pool run at once.
func (s *Server) JobLimits() map[string]int {
	n := settings.DefaultJobLimits.Copies
	if s.Settings != nil {
		n = s.Settings.State().JobLimits.Copies
	}
	limits := extension.JobPools()
	limits[poolCopy], limits[jobClientBackup], limits[extension.JobKindBackup], limits[jobRuleBackup] = n, n, n, n
	return limits
}

func (s *Server) jobLimitsSave(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.PostFormValue("copies")) // refused when it is not a number
	version := formVersion(r)
	s.changeSetting(w, r, "settings.jobs", "setting:"+settings.KeyJobLimits, fmt.Sprintf("copies=%d", n), "Réglage enregistré.", jobsPath, false, func(ctx context.Context, actor string) error {
		return s.Settings.SaveJobLimits(ctx, settings.JobLimits{Copies: n}, version, actor)
	})
	s.Jobs.Wake()
}

// findJob answers the request itself when the job is not theirs to see:
// as if it did not exist.
func (s *Server) findJob(w http.ResponseWriter, r *http.Request) (jobRow, bool) {
	j, err := s.Jobs.Store.JobByID(r.Context(), r.PathValue("id"))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, err)
		return jobRow{}, false
	}
	row, ok := s.jobRow(j, viewerOf(r), s.langOf(r))
	if err != nil || !ok {
		s.notFound(w, r)
		return jobRow{}, false
	}
	return row, true
}

func (s *Server) jobPage(w http.ResponseWriter, r *http.Request) {
	row, ok := s.findJob(w, r)
	if !ok {
		return
	}
	if row.State == store.JobQueued && !row.Waits() && s.Now().Sub(row.QueuedAt) > jobStuckAfter {
		open, err := s.Jobs.Store.OpenJobs(r.Context())
		row.Stuck = err == nil && !slices.ContainsFunc(open, func(j store.Job) bool { return j.State == store.JobRunning })
	}
	if row.Open() {
		w.Header().Set("Refresh", "3")
	}
	one := []jobRow{row}
	if err := s.nameActors(r.Context(), viewerOf(r), one); err != nil {
		s.fail(w, r, err)
		return
	}
	row = one[0]
	nav, title := "ledger", row.Label
	switch row.Kind {
	case JobBackup:
		nav = "selfbackup"
	case jobCopy, jobReturn:
		nav, row.About = "transfers", transferURL(row.Subject)
	case extension.JobKind, extension.JobKindResume:
		nav, title = "extensions", "Travail d'une extension"
	case jobExport:
		nav, row.About = "transfers", exportURL(row.Subject)
	}
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, http.StatusOK, "job", view{Title: title, Nav: nav, Snapshot: snap, Back: jobsPath, Crumbs: []crumb{{"Opérations", jobsPath}}, Data: row})
}

func jobURL(id string) string { return jobsPath + "/" + url.PathEscape(id) }

// startJob adds a job and leads to its page. The caller checked the right.
func (s *Server) startJob(w http.ResponseWriter, r *http.Request, kind string) {
	ctx, cancel := s.detached(r)
	defer cancel()
	j, added, err := s.Jobs.Add(ctx, kind, viewerOf(r).Name())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !added {
		s.notify(r, &flash{Tone: "warn", Title: "Cette opération est déjà en cours : la voici."})
	}
	http.Redirect(w, r, jobURL(j.ID), http.StatusSeeOther)
}

// tooMany answers the request when this person has many jobs waiting.
func (s *Server) tooMany(w http.ResponseWriter, r *http.Request, err error) bool {
	if !errors.Is(err, jobs.ErrTooMany) {
		return false
	}
	s.notify(r, &flash{Tone: "warn", Title: "Tu as déjà beaucoup d'opérations en attente. Attends qu'elles avancent."})
	http.Redirect(w, r, jobsPath, http.StatusSeeOther)
	return true
}

func (s *Server) jobCancel(w http.ResponseWriter, r *http.Request) {
	s.changeJob(w, r, "job.cancel", "Arrêt demandé : ce qui est déjà fait est gardé.", func(ctx context.Context, id, by string) error {
		return s.Jobs.Store.CancelJob(ctx, id, by, s.Now().UTC())
	})
}

func (s *Server) jobResume(w http.ResponseWriter, r *http.Request) {
	s.changeJob(w, r, "job.resume", "Demande enregistrée : l'opération reprend.", func(ctx context.Context, id, by string) error {
		err := s.Jobs.Store.ResumeJob(ctx, id, by, s.Now().UTC())
		s.Jobs.Wake()
		return err
	})
}

func (s *Server) changeJob(w http.ResponseWriter, r *http.Request, action, said string, change func(ctx context.Context, id, by string) error) {
	row, ok := s.findJob(w, r)
	if !ok {
		return
	}
	v := viewerOf(r)
	if !row.CanAct {
		s.forbidden(w, r, store.Write(row.needs))
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err := s.audited(ctx, v.Name(), action, "job:"+row.ID, row.Kind, func() error { return change(ctx, row.ID, v.Name()) })
	switch {
	case errors.Is(err, store.ErrConflict):
		s.notify(r, &flash{Tone: "warn", Title: "Cette opération a changé entre-temps : voici où elle en est."})
	case err != nil:
		s.fail(w, r, err)
		return
	default:
		s.notify(r, &flash{Tone: "ok", Title: said})
	}
	http.Redirect(w, r, jobURL(row.ID), http.StatusSeeOther)
}
