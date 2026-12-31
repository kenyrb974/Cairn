package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
)

type taskInfo struct {
	Name, Label, Desc string
	Default           string // schedule offered first
}

var taskInfos = []taskInfo{
	{tasks.NameInventory, "Relire les systèmes", "Met à jour toutes les pages et déclenche les alertes.", "every 15m"},
	{tasks.NameFinanceSync, "Importer les paiements", "Inscrit les factures payées dans tes recettes. Demande un système de facturation et la page Finances remplie.", "daily 05:30"},
	{tasks.NameDriftReport, "Rapport d'anomalies", "Ce qui ne colle pas entre facturation, serveurs et réseau.", "daily 06:00"},
	{tasks.NameWeeklyReport, "Bilan de la semaine", "Recettes, anomalies et actions des sept derniers jours.", "weekly mon 07:00"},
	{tasks.NameMonthlyFile, "Dossier du mois", "Un rapport et les tableaux du mois passé, prêts pour ton comptable. Te prévient quand c'est prêt.", "monthly 2 07:00"},
	{tasks.NameDuesReminder, "Rappels d'échéances", "Envoie sur tes alertes ce que tu dois payer bientôt.", "daily 08:00"},
	{tasks.NameExpiry, "Surveiller les expirations", "Lit la date de fin de tes noms de domaine et de tes certificats, et te prévient avant.", tasks.DefaultExpiry},
	{tasks.NameSelfBackup, "Sauvegarder Cairn", "Garde une copie chiffrée de tout Cairn. Demande d'abord un mot de passe, page Sauvegarde de Cairn.", "daily 03:30"},
	{tasks.NameRestoreTest, "Essayer une restauration", "Sauvegarde Cairn, recharge cette sauvegarde à côté des vraies données, la relit, puis l'efface. Te prévient si elle ne se restaure pas.", "weekly sun 04:30"},
	{tasks.NameBackupCheck, "Vérifier les sauvegardes des serveurs", "Lit en entier la dernière sauvegarde de chaque serveur de jeu, sans rien restaurer. Une archive abîmée devient une anomalie.", "weekly sun 02:00"},
	{tasks.NameOverdue, "Suspension des impayés", "Repère les services en retard de paiement et, seulement si tu le demandes, les suspend.", "daily 09:00"},
}

func taskInfoOf(name string) (taskInfo, bool) {
	for _, t := range taskInfos {
		if t.Name == name {
			return t, true
		}
	}
	return taskInfo{}, false
}

type taskRow struct {
	taskInfo
	On       bool
	Rhythms  []option
	At       string // HH:MM, for daily and weekly
	Next     time.Time
	Running  bool
	Last     *store.TaskRun
	Report   bool
	Runnable bool
}

type overdueForm struct {
	Apply         bool
	GraceDays     int
	MaxPerRun     int
	AbortAbove    int
	MaxDays       int
	Services      string // one per line
	Customers     string
	Products      string
	PanelFallback bool
}

type taskListData struct {
	Instances []store.Instance // that use this database
	Rows      []taskRow
	Overdue   overdueForm
	Expiry    expiryForm
	CheckGB   int // read by one check of the backups
	TimeZone  string
	Version   int
	Origin    settings.Origin
	InFile    bool
	Error     string
	Files     string // folder where reports are also written
	Channels  bool
}

func rhythms(schedule string) ([]option, string) {
	list := []option{{Value: "every 5m", Label: "Toutes les 5 minutes"}, {Value: "every 15m", Label: "Toutes les 15 minutes"},
		{Value: "every 30m", Label: "Toutes les 30 minutes"}, {Value: "every 1h", Label: "Toutes les heures"}, {Value: "every 6h", Label: "Toutes les 6 heures"},
		{Value: "daily", Label: "Tous les jours"}, {Value: "weekly mon", Label: "Chaque lundi"}, {Value: "weekly tue", Label: "Chaque mardi"},
		{Value: "weekly wed", Label: "Chaque mercredi"}, {Value: "weekly thu", Label: "Chaque jeudi"}, {Value: "weekly fri", Label: "Chaque vendredi"},
		{Value: "weekly sat", Label: "Chaque samedi"}, {Value: "weekly sun", Label: "Chaque dimanche"}}
	for _, day := range []int{2, 5, 10, 15, 20, 25} {
		list = append(list, option{Value: fmt.Sprintf("monthly %d", day), Label: fmt.Sprintf("Le %d du mois", day)})
	}
	f := strings.Fields(strings.ToLower(schedule))
	if len(f) < 2 {
		return list, ""
	}
	value, at := strings.Join(f[:len(f)-1], " "), f[len(f)-1]
	if f[0] == "every" {
		value, at = strings.Join(f, " "), ""
	}
	i := slices.IndexFunc(list, func(o option) bool { return o.Value == value })
	if i < 0 && f[0] == "monthly" { // another day, written in tasks.json
		day, _ := strconv.Atoi(f[1])
		list = append(list, option{Value: value, Label: fmt.Sprintf("Le %d du mois", day)})
		i = len(list) - 1
	}
	if i < 0 { // an interval written in tasks.json
		list = slices.Insert(list, 0, option{Value: value, Label: fmt.Sprintf("Toutes les %s", humanDuration(tasks.Interval(value)))})
		i = 0
	}
	list[i].Selected = true
	return list, at
}

// scheduleOf reads a rhythm and a time back into a schedule.
func scheduleOf(rhythm, at string) string {
	if strings.HasPrefix(rhythm, "every ") {
		return rhythm
	}
	return rhythm + " " + at
}

func specOf(c *tasks.Config, name string) *tasks.Spec {
	switch name {
	case tasks.NameInventory:
		return c.Inventory
	case tasks.NameFinanceSync:
		return c.FinanceSync
	case tasks.NameDriftReport:
		return c.DriftReport
	case tasks.NameWeeklyReport:
		return c.WeeklyReport
	case tasks.NameMonthlyFile:
		return c.MonthlyFile
	case tasks.NameDuesReminder:
		return c.DuesReminder
	case tasks.NameExpiry:
		if c.Expiry != nil {
			return &c.Expiry.Spec
		}
	case tasks.NameSelfBackup:
		return c.SelfBackup
	case tasks.NameRestoreTest:
		return c.RestoreTest
	case tasks.NameBackupCheck:
		if c.BackupCheck != nil {
			return &c.BackupCheck.Spec
		}
	case tasks.NameOverdue:
		if c.Overdue != nil {
			return &c.Overdue.Spec
		}
	}
	return nil
}

func setSpec(c *tasks.Config, name string, sp tasks.Spec) {
	switch name {
	case tasks.NameInventory:
		c.Inventory = &sp
	case tasks.NameFinanceSync:
		c.FinanceSync = &sp
	case tasks.NameDriftReport:
		c.DriftReport = &sp
	case tasks.NameWeeklyReport:
		c.WeeklyReport = &sp
	case tasks.NameMonthlyFile:
		c.MonthlyFile = &sp
	case tasks.NameDuesReminder:
		c.DuesReminder = &sp
	case tasks.NameExpiry:
		e := tasks.ExpirySpec{}
		if c.Expiry != nil {
			e = *c.Expiry
		}
		e.Spec = sp
		c.Expiry = &e
	case tasks.NameSelfBackup:
		c.SelfBackup = &sp
	case tasks.NameRestoreTest:
		c.RestoreTest = &sp
	case tasks.NameBackupCheck:
		b := tasks.BackupCheckSpec{MaxGB: tasks.DefaultCheckGB}
		if c.BackupCheck != nil {
			b = *c.BackupCheck
		}
		b.Spec = sp
		c.BackupCheck = &b
	case tasks.NameOverdue:
		o := tasks.OverdueSpec{Mode: tasks.ModeSimulation}
		if c.Overdue != nil {
			o = *c.Overdue
		}
		o.Spec = sp
		c.Overdue = &o
	}
}

// taskData shows cfg, which may be a refused form.
func (s *Server) taskData(ctx context.Context, cfg *tasks.Config, version int, problem string) (taskListData, error) {
	st := s.Settings.State()
	d := taskListData{TimeZone: cfg.TimeZone, Version: version, Origin: st.TasksOrigin, InFile: s.Settings.FileTasks != nil, Error: problem,
		Channels: len(st.AlertConfig().Channels) > 0}
	if !cfg.NoFiles {
		d.Files = cfg.ReportsDir
	}
	if is, ok := s.Store.(store.InstanceStore); ok {
		var err error
		if d.Instances, err = is.Instances(ctx); err != nil {
			return d, err
		}
	}
	last := map[string]store.TaskRun{}
	reports := map[string]bool{}
	if rs, ok := s.Store.(store.TaskRunStore); ok {
		runs, err := rs.TaskRuns(ctx)
		if err != nil {
			return d, err
		}
		for _, r := range runs {
			last[r.Task] = r
		}
		for _, t := range taskInfos {
			_, err := rs.TaskReport(ctx, t.Name)
			reports[t.Name] = err == nil
		}
	}
	plan := map[string]tasks.Planned{}
	if s.Scheduler != nil {
		for _, p := range s.Scheduler.Plan() {
			plan[p.Name] = p
		}
	}
	for _, t := range taskInfos {
		row := taskRow{taskInfo: t, Report: reports[t.Name]}
		schedule := t.Default
		if sp := specOf(cfg, t.Name); sp != nil {
			row.On, schedule = !sp.Disabled, sp.Schedule
		}
		row.Rhythms, row.At = rhythms(schedule)
		if p, ok := plan[t.Name]; ok {
			row.Next, row.Running, row.Runnable = p.Next, p.Running, true
		}
		if r, ok := last[t.Name]; ok {
			row.Last = &r
		}
		d.Rows = append(d.Rows, row)
	}
	d.Expiry = expiryFormOf(cfg)
	if d.CheckGB = tasks.DefaultCheckGB; cfg.BackupCheck != nil {
		d.CheckGB = cfg.BackupCheck.MaxGB
	}
	o := tasks.OverdueSpec{}
	if cfg.Overdue != nil {
		o = *cfg.Overdue
	}
	if o.MaxDaysOverdue == 0 && cfg.Overdue == nil {
		o.MaxDaysOverdue = 90
	}
	o.Policy.Defaults()
	d.Overdue = overdueForm{Apply: o.Mode == tasks.ModeApply, GraceDays: o.GraceDays, MaxPerRun: o.MaxPerRun, AbortAbove: o.AbortAbove, MaxDays: o.MaxDaysOverdue,
		Services: strings.Join(o.ExcludeServices, "\n"), Customers: strings.Join(o.ExcludeCustomers, "\n"), Products: strings.Join(o.ExcludeProducts, "\n"), PanelFallback: o.PanelFallback}
	// Acting on customers is never one click away: only the simulation is.
	if i := len(d.Rows) - 1; d.Overdue.Apply {
		d.Rows[i].Runnable = false
	}
	return d, nil
}

func (s *Server) renderTasks(w http.ResponseWriter, r *http.Request, status int, cfg *tasks.Config, version int, problem string) {
	d, err := s.taskData(r.Context(), cfg, version, problem)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, status, "settings_tasks", s.settingsView(r, "Tâches automatiques", d))
}

func (s *Server) taskList(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.State()
	s.renderTasks(w, r, http.StatusOK, st.Tasks, st.TasksMeta.Version, "")
}

func overdueApplies(c *tasks.Config) bool {
	return c.Overdue != nil && !c.Overdue.Disabled && c.Overdue.Mode == tasks.ModeApply
}

func (s *Server) tasksSave(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.State()
	c := *st.Tasks
	version := formVersion(r)
	refuse := func(msg string) { s.renderTasks(w, r, http.StatusUnprocessableEntity, &c, version, msg) }
	c.TimeZone = strings.TrimSpace(r.PostFormValue("time_zone"))
	loc, err := time.LoadLocation(c.TimeZone)
	if err != nil || c.TimeZone == "" {
		refuse("Fuseau horaire inconnu : écris par exemple Europe/Paris.")
		return
	}
	for _, t := range taskInfos {
		schedule := scheduleOf(r.PostFormValue("rhythm_"+t.Name), r.PostFormValue("at_"+t.Name))
		if _, err := tasks.ParseSchedule(schedule, loc); err != nil {
			refuse("Choisis un rythme pour chaque tâche, et une heure (HH:MM) quand elle passe un jour précis.")
			return
		}
		setSpec(&c, t.Name, tasks.Spec{Schedule: schedule, Disabled: r.PostFormValue("on_"+t.Name) == ""})
	}
	if msg := expiryFromForm(r.PostForm, &c.Expiry.Options); msg != "" {
		refuse(msg)
		return
	}
	if n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("check_gb"))); r.PostFormValue("check_gb") != "" && (err != nil || n < 1 || n > tasks.MaxCheckGB) {
		refuse(fmt.Sprintf("Vérification des sauvegardes : écris un nombre de Go entre 1 et %d.", tasks.MaxCheckGB))
		return
	} else if n > 0 {
		c.BackupCheck.MaxGB = n // a copy made by setSpec
	}
	o := c.Overdue // a copy made by setSpec
	bad := false
	number := func(k string) int {
		n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue(k)))
		bad = bad || err != nil
		return n
	}
	o.GraceDays, o.MaxPerRun, o.AbortAbove, o.MaxDaysOverdue = number("grace_days"), number("max_per_run"), number("abort_above"), number("max_days")
	o.ExcludeServices, o.ExcludeCustomers, o.ExcludeProducts = lines(r.PostFormValue("exclude_services")), lines(r.PostFormValue("exclude_customers")), lines(r.PostFormValue("exclude_products"))
	o.PanelFallback = r.PostFormValue("panel_fallback") != ""
	o.Mode = tasks.ModeSimulation
	if r.PostFormValue("mode") == tasks.ModeApply {
		o.Mode = tasks.ModeApply
	}
	if bad || o.Policy.Validate() != nil {
		refuse("Suspension des impayés : un jour de grâce au moins, 1 à 50 suspensions par passage, un seuil d'arrêt au moins égal à ce nombre, et une ancienneté maximale à 0 ou plus grande que le délai de grâce.")
		return
	}
	turnedOn := overdueApplies(&c) && !overdueApplies(st.Tasks)
	if turnedOn && r.PostFormValue("confirm_apply") == "" {
		o.Mode = tasks.ModeSimulation
		refuse("Rien n'a été enregistré. Pour que Cairn suspende vraiment des clients, choisis « Suspendre vraiment » et coche aussi la case de confirmation.")
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	detail := "actives : " + strings.Join(c.EnabledTasks(), ", ") + " ; suspension des impayés : " + o.Mode
	if turnedOn {
		detail = "SUSPENSION RÉELLE ACTIVÉE ; " + detail
	}
	if err := s.audited(ctx, actor, "settings.tasks", "setting:"+settings.KeyTasks, detail, func() error {
		return s.Settings.SaveTasks(ctx, &c, version, actor)
	}); err != nil {
		refuse(s.settingError(err))
		return
	}
	f := &flash{Tone: "ok", Title: "Tâches enregistrées, elles s'appliquent tout de suite."}
	if turnedOn {
		f.Tone = "warn"
		f.Lines = []string{"La suspension des impayés est maintenant réelle."}
	}
	s.notify(r, f)
	http.Redirect(w, r, tasksPath, http.StatusSeeOther)
}

// tasksRecommended turns on every task that only reads, writes reports or
// sends alerts. It never touches the suspension of customers, nor the reading
// of the backups: some storages bill what is read.
func (s *Server) tasksRecommended(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.State()
	c := *st.Tasks
	fin, _ := s.settings()
	billing := slices.ContainsFunc(st.Sources, func(x settings.Source) bool {
		return !x.Paused && x.Err == nil && settings.KindOf(x.Type) == core.KindBilling
	})
	for _, t := range taskInfos {
		if t.Name == tasks.NameOverdue || t.Name == tasks.NameBackupCheck || t.Name == tasks.NameFinanceSync && (fin == nil || !billing) || t.Name == tasks.NameMonthlyFile && fin == nil ||
			(t.Name == tasks.NameSelfBackup || t.Name == tasks.NameRestoreTest) && st.SelfBackup == nil {
			continue
		}
		sp := tasks.Spec{Schedule: t.Default}
		if old := specOf(&c, t.Name); old != nil {
			sp.Schedule = old.Schedule
		}
		setSpec(&c, t.Name, sp)
	}
	s.changeSetting(w, r, "settings.tasks", "setting:"+settings.KeyTasks, "réglages conseillés : "+strings.Join(c.EnabledTasks(), ", "),
		"Cairn travaille maintenant seul. La suspension des impayés n'a pas changé.", tasksPath, false, func(ctx context.Context, actor string) error {
			return s.Settings.SaveTasks(ctx, &c, st.TasksMeta.Version, actor)
		})
}

func (s *Server) tasksReset(w http.ResponseWriter, r *http.Request) {
	s.changeSetting(w, r, "settings.remove", "setting:"+settings.KeyTasks, "", "Réglages de la console retirés : tasks.json, ou les réglages par défaut, s'appliquent à nouveau.", tasksPath, false,
		func(ctx context.Context, _ string) error { return s.Settings.Remove(ctx, settings.KeyTasks) })
}

func (s *Server) taskRun(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	t, ok := taskInfoOf(name)
	if !ok || s.Scheduler == nil {
		s.notFound(w, r)
		return
	}
	if name == tasks.NameOverdue && overdueApplies(s.Settings.State().Tasks) {
		s.settingsRefused(w, r, "La suspension réelle ne se lance pas à la main : elle passe à son heure. Remets-la en simulation pour l'essayer.", tasksPath)
		return
	}
	if !slices.Contains(s.Settings.State().Tasks.EnabledTasks(), name) {
		s.settingsRefused(w, r, "Active d'abord cette tâche.", tasksPath)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, viewerOf(r).Name(), "task.launch", "task:"+name, "", func() error { return nil }); err != nil {
		s.fail(w, r, err)
		return
	}
	run := s.Base
	if run == nil {
		run = context.Background()
	}
	s.background(func() { // it may take minutes; the page shows its result
		if _, err := s.Scheduler.RunNow(run, name); err != nil && !errors.Is(err, tasks.ErrUnknownTask) {
			s.Logf("web: tâche %s : %v", name, err)
		}
	})
	s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Tâche « %s » lancée. Recharge la page dans un instant pour voir le résultat.", t.Label)})
	http.Redirect(w, r, tasksPath, http.StatusSeeOther)
}

type taskReportData struct {
	Report store.TaskReport
	Label  string
}

func (s *Server) taskReport(w http.ResponseWriter, r *http.Request) {
	t, ok := taskInfoOf(r.PathValue("name"))
	rs, ok2 := s.Store.(store.TaskRunStore)
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	rep, err := rs.TaskReport(r.Context(), t.Name)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "settings_report", s.settingsView(r, t.Label, taskReportData{rep, t.Label}, crumb{"Tâches automatiques", tasksPath}))
}
