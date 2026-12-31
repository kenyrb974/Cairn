package web

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// What Cairn itself is doing: its database, its readings, its tasks, its
// alerts, its backup. /healthz and /readyz stay the answers for a load
// balancer; this one is for the person who looks after Cairn, and, without
// any detail, for a monitoring tool.

const healthPath = "/systeme/etat"

// States, from best to worst. healthOff: not in use, never a failure.
const (
	healthOff  = "off"
	healthOK   = "ok"
	healthWarn = "warn"
	healthBad  = "bad"
)

var healthRank = map[string]int{healthOff: 0, healthOK: 1, healthWarn: 2, healthBad: 3}

type healthCheck struct {
	Key, Label string
	State      string
	Text       string
	Lines      []string // one per thing that is wrong, as written by the system
	URL        string   // where to act
}

func worstHealth(list []healthCheck) string {
	worst := healthOK
	for _, c := range list {
		if healthRank[c.State] > healthRank[worst] {
			worst = c.State
		}
	}
	return worst
}

const (
	slowDatabase = time.Second
	lowDisk      = 5 << 30
	veryLowDisk  = 1 << 30
)

// health looks at each part. A part that cannot be looked at says so.
func (s *Server) health(r *http.Request) []healthCheck {
	ctx := r.Context()
	list := []healthCheck{s.databaseHealth(ctx), s.dutyHealth(ctx), s.readingHealth(ctx), s.taskHealth(ctx), s.alertHealth(), s.backupHealth(r)}
	if c, ok := s.diskHealth(); ok {
		list = append(list, c)
	}
	if s.Extensions != nil {
		list = append(list, s.extensionHealth(ctx))
	}
	return list
}

// unread is a part whose state could not be read.
func (s *Server) unread(c healthCheck, err error) healthCheck {
	s.Logf("web: état de Cairn, %s : %v", c.Key, err)
	c.State, c.Text = healthBad, "Illisible. Le détail est dans le journal du serveur cairn web."
	return c
}

func (s *Server) databaseHealth(ctx context.Context) healthCheck {
	c := healthCheck{Key: "database", Label: "Base de données", State: healthOK, Text: "Répond"}
	p, ok := s.Store.(interface{ Ping(context.Context) error })
	if !ok {
		return c
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	start := time.Now()
	if err := p.Ping(ctx); err != nil {
		return s.unread(c, err)
	}
	took := time.Since(start)
	c.Text = fmt.Sprintf("Répond en %d ms", took.Milliseconds())
	if took > slowDatabase {
		c.State = healthWarn
	}
	return c
}

func (s *Server) dutyHealth(ctx context.Context) healthCheck {
	c := healthCheck{Key: "background", Label: "Travail de fond", State: healthOK, Text: "Fait par ce Cairn"}
	is, ok := s.Store.(store.InstanceStore)
	if !ok {
		return c
	}
	list, err := is.Instances(ctx)
	if err != nil {
		return s.unread(c, err)
	}
	if len(list) == 0 {
		return c // one Cairn, that does not announce itself
	}
	active, versions := 0, map[string]bool{}
	for _, x := range list {
		versions[x.Version] = true
		role := "en secours"
		if x.Active {
			role = "actif"
			active++
		}
		if len(list) > 1 {
			c.Lines = append(c.Lines, fmt.Sprintf("%s : %s, version %s", x.Host, role, x.Version))
		}
	}
	switch {
	case active == 0:
		c.State, c.Text = healthBad, "Aucun Cairn ne fait les tâches ni les alertes"
	case len(versions) > 1:
		c.State, c.Text = healthWarn, "Deux Cairn n'ont pas la même version"
	case len(list) > 1:
		c.Text = fmt.Sprintf("%d Cairn sur cette base, dont un actif", len(list))
	}
	return c
}

func (s *Server) readingHealth(ctx context.Context) healthCheck {
	c := healthCheck{Key: "reading", Label: "Lecture des systèmes", URL: "/systeme/sources"}
	inv, snap, err := s.loadInventory(ctx)
	if err != nil {
		return s.unread(c, err)
	}
	if !snap.Present {
		c.State, c.Text = healthOff, "Rien n'a encore été lu"
		return c
	}
	for _, e := range inv.Errors {
		c.Lines = append(c.Lines, sourceLabel(e.Source)+" : "+e.Err)
	}
	switch {
	case snap.Stale:
		c.State, c.Text = healthBad, "Dernière lecture il y a "+snap.Age
	case len(inv.Errors) > 0:
		c.State, c.Text = healthWarn, fmt.Sprintf("%d système(s) en erreur", len(inv.Errors))
	default:
		c.State, c.Text = healthOK, "Dernière lecture il y a "+snap.Age
	}
	return c
}

func (s *Server) taskHealth(ctx context.Context) healthCheck {
	c := healthCheck{Key: "tasks", Label: "Tâches automatiques", URL: tasksPath}
	rs, ok := s.Store.(store.TaskRunStore)
	if !ok || s.Settings == nil {
		c.State, c.Text = healthOff, "Cette console ne règle pas les tâches"
		return c
	}
	runs, err := rs.TaskRuns(ctx)
	if err != nil {
		return s.unread(c, err)
	}
	on := map[string]bool{}
	for _, name := range s.Settings.State().Tasks.EnabledTasks() {
		on[name] = true
	}
	if len(on) == 0 {
		c.State, c.Text = healthOff, "Aucune tâche active"
		return c
	}
	for _, x := range runs {
		if on[x.Task] && !x.OK { // a task turned off since says nothing of today
			label := x.Task
			if t, ok := taskInfoOf(x.Task); ok {
				label = t.Label
			}
			c.Lines = append(c.Lines, label+" : "+x.Summary)
		}
	}
	c.State, c.Text = healthOK, fmt.Sprintf("%d tâche(s) active(s), aucune en échec", len(on))
	if n := len(c.Lines); n > 0 {
		c.State, c.Text = healthBad, fmt.Sprintf("%d tâche(s) en échec à leur dernier passage", n)
	}
	return c
}

func (s *Server) alertHealth() healthCheck {
	c := healthCheck{Key: "alerts", Label: "Alertes", URL: alertsPath}
	if !s.Alerts.Enabled() {
		c.State, c.Text = healthWarn, "Aucune : personne n'est prévenu d'un problème"
		return c
	}
	for _, f := range s.Alerts.Failures() {
		c.Lines = append(c.Lines, fmt.Sprintf("%s, le %s : %s", f.Channel, f.At.In(s.Loc).Format("02/01/2006 15:04"), f.Err))
	}
	c.State, c.Text = healthOK, "Aucun envoi en échec depuis le démarrage"
	if len(c.Lines) > 0 {
		c.State, c.Text = healthBad, "Un canal ne reçoit plus les messages"
	}
	return c
}

func (s *Server) backupHealth(r *http.Request) healthCheck {
	c := healthCheck{Key: "backup", Label: "Sauvegarde de Cairn", URL: selfBackupPath}
	if s.Settings == nil {
		c.State, c.Text = healthOff, "Cette console ne peut pas se sauvegarder"
		return c
	}
	d := s.selfBackupData(r, "")
	switch {
	case d.Set == nil:
		c.State, c.Text = healthWarn, "Pas réglée : en cas de panne, tout Cairn serait perdu"
	case !d.Able:
		c.State, c.Text = healthOff, "Faite par un autre programme"
	case d.Problem != "":
		c.State, c.Text = healthBad, d.Problem
	case d.Late:
		c.State, c.Text = healthBad, "En retard sur l'objectif que tu as choisi"
	case len(d.List) == 0:
		c.State, c.Text = healthWarn, "Aucune sauvegarde pour l'instant"
	default:
		c.State, c.Text = healthOK, "La dernière a "+humanDuration(d.Age)
		if !d.Auto {
			c.State = healthWarn
			c.Lines = []string{"Aucune sauvegarde automatique n'est prévue."}
		}
	}
	return c
}

// diskHealth measures the disk that takes the backups of Cairn, on the
// machine of the console. The one of MongoDB may be elsewhere.
func (s *Server) diskHealth() (healthCheck, bool) {
	c := healthCheck{Key: "disk", Label: "Place sur le disque"}
	if s.SelfBackup == nil || s.SelfBackup.Folder == nil {
		return c, false
	}
	dir, err := filepath.Abs(s.SelfBackup.Folder.Dir)
	for err == nil { // the folder is only created by the first backup
		if _, e := os.Stat(dir); e == nil || filepath.Dir(dir) == dir {
			break
		}
		dir = filepath.Dir(dir)
	}
	free, ok := transfer.FreeSpace(dir)
	if err != nil || !ok {
		return c, false
	}
	c.State, c.Text = diskState(free), sizeLabel(free)+" libres là où vont les sauvegardes de Cairn"
	return c, true
}

func diskState(free int64) string {
	switch {
	case free < veryLowDisk:
		return healthBad
	case free < lowDisk:
		return healthWarn
	}
	return healthOK
}

func (s *Server) extensionHealth(ctx context.Context) healthCheck {
	c := healthCheck{Key: "extensions", Label: "Extensions", URL: extensionsPath}
	rows, err := s.extensionRows(ctx, "")
	if err != nil {
		return s.unread(c, err)
	}
	running := 0
	for _, x := range rows {
		switch x.Tone {
		case "ok":
			running++
		case "bad":
			c.Lines = append(c.Lines, strings.TrimSuffix(x.Manifest.Name+" : "+x.State+", "+x.Status.Detail, ", "))
		}
	}
	switch {
	case len(rows) == 0:
		c.State, c.Text = healthOff, "Aucune installée"
	case len(c.Lines) > 0:
		c.State, c.Text = healthWarn, fmt.Sprintf("%d extension(s) en échec", len(c.Lines))
	default:
		c.State, c.Text = healthOK, fmt.Sprintf("%d extension(s) en marche", running)
	}
	return c
}

// --- page and API -------------------------------------------------------------

type healthData struct {
	State  string
	Checks []healthCheck
}

func (s *Server) healthPage(w http.ResponseWriter, r *http.Request) {
	_, snap, _ := s.loadInventory(r.Context())
	list := s.health(r)
	s.render(w, r, http.StatusOK, "health", view{Title: "État de Cairn", Nav: "health", Snapshot: snap, Data: healthData{worstHealth(list), list}})
}

type healthOut struct {
	State   string           `json:"state"`
	Version string           `json:"version"`
	Checks  []healthCheckOut `json:"checks"`
}

// healthCheckOut has no text: it could name a machine or quote an error,
// and any token may ask.
type healthCheckOut struct {
	Key   string `json:"key"`
	State string `json:"state"`
}

func (s *Server) apiHealth(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	out := healthOut{Version: s.Version}
	list := s.health(r)
	for _, c := range list {
		out.Checks = append(out.Checks, healthCheckOut{c.Key, c.State})
	}
	out.State = worstHealth(list)
	code := http.StatusOK
	if limit := healthRank[r.URL.Query().Get("fail")]; limit > 1 && healthRank[out.State] >= limit {
		code = http.StatusServiceUnavailable
	}
	writeAPI(w, r, code, out)
}
