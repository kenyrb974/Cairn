package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/selfbackup"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
)

// Backups of Cairn itself, for administrators. They hold every secret of
// Cairn, encrypted for a password that is stored nowhere: choosing that
// password asks for the one of the account again, or a stolen session
// could have Cairn hand over its keys. Restoring is done on the machine,
// with Cairn stopped (cairn selfbackup restore).

const selfBackupPath = "/systeme/sauvegarde"

func (s *Server) selfBackupRoutes(mux *http.ServeMux) {
	const p = store.PermSettings
	mux.HandleFunc("GET "+healthPath, s.space(p, s.healthPage))
	mux.HandleFunc("GET "+selfBackupPath, s.space(p, s.withSettings(s.selfBackupPage)))
	mux.HandleFunc("POST "+selfBackupPath, s.writer(p, s.withSettings(s.selfBackupSave)))
	mux.HandleFunc("POST "+selfBackupPath+"/lancer", s.writer(p, s.withSettings(s.selfBackupRun)))
	mux.HandleFunc("POST "+selfBackupPath+"/essayer", s.writer(p, s.withSettings(s.restoreTestRun)))
	mux.HandleFunc("POST "+selfBackupPath+"/objectifs", s.writer(p, s.withSettings(s.selfBackupGoals)))
	mux.HandleFunc("POST "+selfBackupPath+"/verifier", s.writer(p, s.withSettings(s.selfBackupVerify)))
	mux.HandleFunc("GET "+selfBackupPath+"/{name}", s.writer(p, s.withSettings(s.selfBackupDownload)))
}

type selfBackupData struct {
	Able     bool // this Cairn can save itself
	Set      *selfbackup.Setting
	Version  int
	Keep     int
	Dir      string
	List     []selfbackup.Info
	Problem  string // the folder cannot be read
	Running  bool
	Auto     bool
	Next     time.Time
	Last     *store.TaskRun
	Late     bool // the last backup is older than the goal although they are automatic
	RPO, RTO time.Duration
	RPOHours int
	Age      time.Duration // of the last backup
	CanTest  bool
	AutoTest bool
	Tests    []store.RestoreTest // newest first
	NeedCode bool
	Error    string
}

func (s *Server) selfBackupData(r *http.Request, problem string) selfBackupData {
	st := s.Settings.State()
	d := selfBackupData{Able: s.SelfBackup != nil, Set: st.SelfBackup, Version: st.SelfBackupMeta.Version, Keep: selfbackup.DefaultKeep, Error: problem}
	if v := viewerOf(r); v != nil && !v.Anonymous {
		d.NeedCode = v.User.HasTOTP()
	}
	if d.Set != nil {
		d.Keep = d.Set.Keep
		d.RPO, d.RTO, d.RPOHours = d.Set.RPO(), d.Set.RTO(), int(d.Set.RPO()/time.Hour)
	}
	if sp := st.Tasks.SelfBackup; sp != nil && !sp.Disabled {
		d.Auto = true
	}
	if !d.Able {
		return d
	}
	d.Dir, d.Running = s.SelfBackup.Folder.Dir, s.SelfBackup.Running()
	var err error
	if d.List, err = s.SelfBackup.Folder.List(); err != nil {
		s.Logf("web: sauvegarde de Cairn : %v", err)
		d.Problem = "Le dossier des sauvegardes est illisible. Le détail est dans le journal du serveur cairn web."
	}
	if s.Scheduler != nil {
		for _, p := range s.Scheduler.Plan() {
			if p.Name == tasks.NameSelfBackup {
				d.Next = p.Next
			}
		}
	}
	if rs, ok := s.Store.(store.TaskRunStore); ok {
		runs, err := rs.TaskRuns(r.Context())
		if err != nil {
			s.Logf("web: sauvegarde de Cairn : %v", err)
		}
		for _, x := range runs {
			if x.Task == tasks.NameSelfBackup {
				d.Last = &x
			}
		}
	}
	if len(d.List) > 0 {
		d.Age = max(s.Now().Sub(d.List[0].At), 0)
	}
	d.Late = d.Auto && d.Set != nil && s.Now().Sub(d.Set.Since) > d.RPO && (len(d.List) == 0 || d.Age > d.RPO)
	d.CanTest = s.Jobs != nil && s.SelfBackup.Trial != nil
	if sp := st.Tasks.RestoreTest; sp != nil && !sp.Disabled {
		d.AutoTest = true
	}
	if ts, ok := s.Store.(store.RestoreTestStore); ok {
		if d.Tests, err = ts.RestoreTests(r.Context(), 12); err != nil {
			s.Logf("web: essais de restauration : %v", err)
		}
	}
	return d
}

// selfBackupStep is its line on the overview of the configuration.
func (s *Server) selfBackupStep() settingsStep {
	st := s.Settings.State()
	x := settingsStep{Label: "Sauvegarde de Cairn", URL: selfBackupPath, Icon: "archive", Tone: "ok", State: "Chaque passage prévu garde une copie chiffrée"}
	if st.SelfBackup == nil {
		x.Tone, x.State = "warn", "À régler : en cas de panne, tout Cairn serait perdu"
	} else if st.Tasks.SelfBackup == nil || st.Tasks.SelfBackup.Disabled {
		x.Tone, x.State = "warn", "Réglée, mais aucune n'est prévue"
	}
	return x
}

func (s *Server) renderSelfBackup(w http.ResponseWriter, r *http.Request, status int, problem string) {
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "selfbackup", view{Title: "Sauvegarde de Cairn", Nav: "selfbackup", Snapshot: snap, Data: s.selfBackupData(r, problem)})
}

func (s *Server) selfBackupPage(w http.ResponseWriter, r *http.Request) {
	s.renderSelfBackup(w, r, http.StatusOK, "")
}

// selfBackupSave chooses the password, or only how many are kept.
func (s *Server) selfBackupSave(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.State()
	refuse := func(msg string) { s.renderSelfBackup(w, r, http.StatusUnprocessableEntity, msg) }
	if s.SelfBackup == nil {
		s.notFound(w, r)
		return
	}
	keep, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("keep")))
	if err != nil || keep < selfbackup.MinKeep || keep > selfbackup.MaxKeep {
		refuse(settings.ErrKeep.Error())
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	v := viewerOf(r)
	password := r.PostFormValue("new_password")
	next := selfbackup.Setting{Keep: keep}
	if st.SelfBackup != nil {
		next.RPOHours, next.RTOMinutes = st.SelfBackup.RPOHours, st.SelfBackup.RTOMinutes
	}
	detail := fmt.Sprintf("garder %d", keep)
	switch {
	case password != "":
		if password != r.PostFormValue("again") {
			refuse("Les deux mots de passe de sauvegarde ne sont pas les mêmes.")
			return
		}
		if problem, ok := s.checkPassword(r); !ok {
			refuse(problem)
			return
		}
		if v.User.HasTOTP() {
			us, ok := s.userStore()
			if !ok {
				s.fail(w, r, errors.New("no user store"))
				return
			}
			_, good, err := s.checkSecondFactor(ctx, us, v.User, r.PostFormValue("code"))
			if err != nil {
				s.fail(w, r, err)
				return
			}
			if !good {
				refuse("Code incorrect ou déjà utilisé.")
				return
			}
		}
		if store.CheckPassword(v.User.PasswordHash, password) {
			refuse("Choisis un autre mot de passe que celui de ton compte : la sauvegarde contient les comptes.")
			return
		}
		to, err := selfbackup.NewRecipient(password)
		if errors.Is(err, selfbackup.ErrShortPassword) {
			refuse("Mot de passe trop court : 14 caractères au moins, par exemple cinq mots au hasard.")
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		next.Recipient, next.Since = to, s.Now().UTC().Truncate(time.Second)
		detail += ", nouveau mot de passe"
	case st.SelfBackup != nil:
		next.Recipient, next.Since = st.SelfBackup.Recipient, st.SelfBackup.Since
	default:
		refuse("Choisis un mot de passe pour les sauvegardes.")
		return
	}
	if err := s.audited(ctx, v.Name(), "selfbackup.settings", "setting:"+settings.KeySelfBackup, detail, func() error {
		return s.Settings.SaveSelfBackup(ctx, next, formVersion(r), v.Name())
	}); err != nil {
		refuse(s.settingError(err))
		return
	}
	f := &flash{Tone: "ok", Title: "Sauvegardes de Cairn réglées."}
	if password != "" {
		f.Lines = append(f.Lines, "Garde ce mot de passe hors de ce serveur : Cairn ne le connaît pas et personne ne peut le retrouver.")
		if st.SelfBackup != nil {
			f.Lines = append(f.Lines, "Les sauvegardes déjà faites gardent l'ancien mot de passe.")
		}
	}
	if r.PostFormValue("auto") != "" {
		if err := s.scheduleSelfBackup(ctx, v.Name()); err != nil {
			f.Tone = "warn"
			f.Lines = append(f.Lines, "La sauvegarde de chaque nuit n'est pas activée : active-la dans Tâches automatiques.", s.settingError(err))
		}
	}
	s.notify(r, f)
	http.Redirect(w, r, selfBackupPath, http.StatusSeeOther)
}

// scheduleSelfBackup turns the task on and leaves the others as they are.
func (s *Server) scheduleSelfBackup(ctx context.Context, actor string) error {
	st := s.Settings.State()
	c := *st.Tasks
	sp := tasks.Spec{}
	if c.SelfBackup != nil {
		sp = *c.SelfBackup
	}
	if sp.Schedule == "" {
		t, _ := taskInfoOf(tasks.NameSelfBackup)
		sp.Schedule = t.Default
	}
	sp.Disabled = false
	c.SelfBackup = &sp
	return s.audited(ctx, actor, "settings.tasks", "setting:"+settings.KeyTasks, "actives : "+strings.Join(c.EnabledTasks(), ", "), func() error {
		return s.Settings.SaveTasks(ctx, &c, st.TasksMeta.Version, actor)
	})
}

func (s *Server) selfBackupRun(w http.ResponseWriter, r *http.Request) {
	if s.SelfBackup == nil {
		s.notFound(w, r)
		return
	}
	if s.Settings.State().SelfBackup == nil {
		s.settingsRefused(w, r, "Choisis d'abord un mot de passe pour les sauvegardes.", selfBackupPath)
		return
	}
	if s.Jobs != nil {
		s.startJob(w, r, JobBackup)
		return
	}
	if s.SelfBackup.Running() {
		s.settingsRefused(w, r, "Une sauvegarde est déjà en cours.", selfBackupPath)
		return
	}
	actor, base := viewerOf(r).Name(), s.Base
	if base == nil {
		base = context.Background()
	}
	s.background(func() {
		ctx, cancel := context.WithTimeout(base, 30*time.Minute)
		defer cancel()
		if err := s.selfBackupNow(ctx, actor, nil); err != nil {
			s.Logf("web: sauvegarde de Cairn : %v", err)
		}
	})
	s.notify(r, &flash{Tone: "ok", Title: "Sauvegarde lancée. Recharge la page dans un instant pour la voir dans la liste."})
	http.Redirect(w, r, selfBackupPath, http.StatusSeeOther)
}

func (s *Server) restoreTestRun(w http.ResponseWriter, r *http.Request) {
	switch {
	case s.SelfBackup == nil || s.SelfBackup.Trial == nil || s.Jobs == nil:
		s.notFound(w, r)
	case s.Settings.State().SelfBackup == nil:
		s.settingsRefused(w, r, "Choisis d'abord un mot de passe pour les sauvegardes.", selfBackupPath)
	default:
		s.startJob(w, r, JobRestoreTest)
	}
}

// selfBackupGoals sets how much may be lost, and how long a restore may take.
func (s *Server) selfBackupGoals(w http.ResponseWriter, r *http.Request) {
	st := s.Settings.State()
	if s.SelfBackup == nil {
		s.notFound(w, r)
		return
	}
	if st.SelfBackup == nil {
		s.settingsRefused(w, r, "Choisis d'abord un mot de passe pour les sauvegardes.", selfBackupPath)
		return
	}
	next := *st.SelfBackup
	var err1, err2 error
	next.RPOHours, err1 = strconv.Atoi(strings.TrimSpace(r.PostFormValue("rpo")))
	if v := strings.TrimSpace(r.PostFormValue("rto")); v == "" {
		next.RTOMinutes = 0
	} else {
		next.RTOMinutes, err2 = strconv.Atoi(v)
	}
	if err1 != nil || err2 != nil || next.RPOHours < 1 || next.RPOHours > selfbackup.MaxRPOHours || next.RTOMinutes < 0 || next.RTOMinutes > selfbackup.MaxRTOMinutes {
		s.renderSelfBackup(w, r, http.StatusUnprocessableEntity, settings.ErrGoals.Error())
		return
	}
	detail := fmt.Sprintf("perte acceptée %d h, retour en %d min", next.RPOHours, next.RTOMinutes)
	s.changeSetting(w, r, "selfbackup.settings", "setting:"+settings.KeySelfBackup, detail, "Objectifs enregistrés.", selfBackupPath, false,
		func(ctx context.Context, actor string) error {
			return s.Settings.SaveSelfBackup(ctx, next, formVersion(r), actor)
		})
}

// selfBackupNow is remembered like a run of the task, so that the page
// shows a failure.
func (s *Server) selfBackupNow(ctx context.Context, actor string, p *jobs.Progress) error {
	var progress func(done, total int)
	if p != nil {
		progress = p.Set
	}
	run := store.TaskRun{Task: tasks.NameSelfBackup, Start: s.Now().UTC()}
	err := s.audited(ctx, actor, "selfbackup.create", "cairn", "", func() error {
		var err error
		run.Summary, err = s.SelfBackup.RunWith(ctx, progress)
		return err
	})
	if errors.Is(err, selfbackup.ErrBusy) || errors.Is(ctx.Err(), context.Canceled) {
		return err // stopped, not failed
	}
	run.End, run.OK = s.Now().UTC(), err == nil
	if err != nil {
		run.Summary = truncateRunes(err.Error(), 300)
		s.Alerts.ActionFailed(context.WithoutCancel(ctx), actor, "selfbackup.create", "cairn", err.Error())
	}
	if p != nil && err == nil {
		p.Note(run.Summary)
	}
	if rs, ok := s.Store.(store.TaskRunStore); ok {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if rerr := rs.SaveTaskRun(c, run); rerr != nil {
			s.Logf("web: sauvegarde de Cairn : %v", rerr)
		}
	}
	return err
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// selfBackupVerify reads a whole backup with the password someone typed:
// the only proof that they still have the right one.
func (s *Server) selfBackupVerify(w http.ResponseWriter, r *http.Request) {
	if s.SelfBackup == nil {
		s.notFound(w, r)
		return
	}
	actor := viewerOf(r).Name()
	if !s.testLimiter.allow(actor, s.Now()) {
		s.settingsRefused(w, r, "Trop de tests à la suite : attends une minute.", selfBackupPath)
		return
	}
	file, b, err := s.SelfBackup.Folder.Open(r.PostFormValue("name"))
	if err != nil {
		s.settingsRefused(w, r, "Cette sauvegarde n'existe plus.", selfBackupPath)
		return
	}
	path := file.Name()
	file.Close()
	ctx, cancel := s.detached(r)
	defer cancel()
	var sum *selfbackup.Summary
	err = s.audited(ctx, actor, "selfbackup.verify", b.Name, "", func() error {
		var err error
		sum, err = selfbackup.Verify(ctx, path, r.PostFormValue("backup_password"))
		return err
	})
	f := &flash{Tone: "error"}
	switch {
	case err == nil:
		f.Tone, f.Title = "ok", "Mot de passe juste, sauvegarde complète."
		f.Lines = []string{fmt.Sprintf("%d document(s) et %d fichier(s) relus.", sum.Total(), len(sum.Files)+sum.Extensions)}
	case errors.Is(err, selfbackup.ErrPassword):
		f.Title = "Ce n'est pas le mot de passe de cette sauvegarde."
		f.Lines = []string{"Si tu l'as perdu, choisis-en un nouveau maintenant et refais une sauvegarde : les anciennes resteront illisibles."}
	case errors.Is(err, selfbackup.ErrDamaged), errors.Is(err, selfbackup.ErrFormat):
		f.Title = "Cette sauvegarde est abîmée : refais-en une tout de suite."
	default:
		s.Logf("web: vérification de %s : %v", b.Name, err)
		f.Title = "Vérification impossible. Le détail est dans le journal du serveur cairn web."
	}
	s.notify(r, f)
	http.Redirect(w, r, selfBackupPath, http.StatusSeeOther)
}

func (s *Server) selfBackupDownload(w http.ResponseWriter, r *http.Request) {
	if s.SelfBackup == nil {
		s.notFound(w, r)
		return
	}
	file, b, err := s.SelfBackup.Folder.Open(r.PathValue("name"))
	if err != nil {
		s.notFound(w, r)
		return
	}
	defer file.Close()
	if err := s.audited(r.Context(), viewerOf(r).Name(), "selfbackup.download", b.Name, "", func() error { return nil }); err != nil {
		s.fail(w, r, err)
		return
	}
	// The server gives three minutes to a page: too short for a big file.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Hour)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.Logf("web: %v", err)
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", `attachment; filename="`+b.Name+`"`)
	h.Set("Content-Length", strconv.FormatInt(b.Size, 10))
	if _, err := io.Copy(w, file); err != nil {
		s.Logf("web: téléchargement de %s : %v", b.Name, err)
	}
}
