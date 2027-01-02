package web

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// --- shared lookups -----------------------------------------------------------

// backupRow is a backup with what the console shows next to it.
type backupRow struct {
	core.Backup
	TargetName string             `json:"target_name,omitempty"`
	TargetURL  string             `json:"-"`
	State      string             `json:"state"` // ok, verified, failed, running
	Check      *store.BackupCheck `json:"-"`     // by Cairn itself, on the page only
}

func (ix *index) vmURL(vm core.VM) string {
	if vm.Template { // it runs nothing: no page
		return "/infra/nodes?q=" + url.QueryEscape(vm.Ref.ID)
	}
	return "/infra/nodes/" + refURL(vm.Ref)
}

// targetName names a VM or server, with a console address.
func (ix *index) targetName(r core.SourceRef) (string, string) {
	if s, ok := ix.servers[r.String()]; ok {
		return firstNonEmpty(s.Name, r.ID), "/infra/serveurs/" + refURL(r)
	}
	for _, vm := range ix.inv.VMs {
		if vm.Ref == r {
			return firstNonEmpty(vm.Name, "VMID "+vm.Ref.ID), ix.vmURL(vm)
		}
	}
	return r.String(), ""
}

func backupState(b core.Backup) string {
	switch {
	case b.Failed():
		return "failed"
	case b.Status == core.BackupRunning:
		return "running"
	case b.Verified == "ok":
		return "verified"
	}
	return "ok"
}

func (ix *index) backupRow(b core.Backup) backupRow {
	row := backupRow{Backup: b, State: backupState(b)}
	if b.Target != nil {
		row.TargetName, row.TargetURL = ix.targetName(*b.Target)
	}
	return row
}

// findBackups: q, source, state (ok, failed, running), target (linked,
// unlinked), age (24h, 7d, 30d+). Newest first.
func (ix *index) findBackups(qv url.Values) []backupRow {
	q, source, state, target, age := query(qv), qv.Get("source"), qv.Get("state"), qv.Get("target"), qv.Get("age")
	now := ix.inv.CollectedAt
	var rows []backupRow
	for _, b := range ix.inv.Backups {
		if source != "" && b.Ref.Instance != source {
			continue
		}
		st := backupState(b)
		if state == "ok" && st != "ok" && st != "verified" || state == "failed" && st != "failed" || state == "running" && st != "running" {
			continue
		}
		if target == "linked" && b.Target == nil || target == "unlinked" && b.Target != nil {
			continue
		}
		old := now.Sub(b.CreatedAt)
		if age == "24h" && old > 24*time.Hour || age == "7d" && old > 7*24*time.Hour || age == "30d+" && old <= 30*24*time.Hour {
			continue
		}
		row := ix.backupRow(b)
		if q != "" && !contains(b.Name+" "+b.Location+" "+row.TargetName+" "+b.Ref.ID, q) {
			continue
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].CreatedAt.After(rows[j].CreatedAt) })
	return rows
}

// coverageRow is the backup state of one VM or server.
type coverageRow struct {
	core.BackupCoverage
	TargetURL string `json:"-"`
	State     string `json:"state"` // ok, stale, failed, uncovered
	Age       string `json:"-"`
}

// findCoverage: q, state (stale, failed, ok, uncovered). Problems first.
func (ix *index) findCoverage(qv url.Values) []coverageRow {
	q, state := query(qv), qv.Get("state")
	now := ix.inv.CollectedAt
	var rows []coverageRow
	for _, c := range core.Coverage(ix.inv) {
		row := coverageRow{BackupCoverage: c, State: "ok"}
		switch {
		case !c.Covered:
			row.State = "uncovered"
		case c.Stale(now):
			row.State = "stale"
		case c.Last != nil && c.Last.Failed():
			row.State = "failed"
		}
		if state != "" && row.State != state {
			continue
		}
		if q != "" && !contains(c.Name+" "+c.Target.String(), q) {
			continue
		}
		_, row.TargetURL = ix.targetName(c.Target)
		if c.LastOK != nil {
			row.Age = ageLabel(now.Sub(c.LastOK.CreatedAt))
		}
		rows = append(rows, row)
	}
	rank := map[string]int{"failed": 0, "stale": 1, "ok": 2, "uncovered": 3}
	sort.SliceStable(rows, func(i, j int) bool {
		if rank[rows[i].State] != rank[rows[j].State] {
			return rank[rows[i].State] < rank[rows[j].State]
		}
		return rows[i].Name < rows[j].Name
	})
	return rows
}

// backupSourceRow sums up one backup source.
type backupSourceRow struct {
	Name, System string
	OK           bool
	Count        int
	Bytes        int64
	Last         time.Time
	MaxAge       time.Duration
	Late         bool
	Failed       int
}

func (ix *index) backupSources() []backupSourceRow {
	var out []backupSourceRow
	idx := map[string]int{}
	for _, s := range ix.inv.Sources {
		if s.Kind != core.KindBackup {
			continue
		}
		age := s.MaxAge
		if age <= 0 {
			age = core.DefaultBackupMaxAge
		}
		idx[s.Name] = len(out)
		out = append(out, backupSourceRow{Name: s.Name, System: s.System, OK: s.OK, MaxAge: age})
	}
	for _, b := range ix.inv.Backups {
		i, ok := idx[b.Ref.Instance]
		if !ok {
			continue
		}
		r := &out[i]
		r.Count++
		r.Bytes += b.Size
		if b.Failed() {
			r.Failed++
		} else if b.Status == core.BackupOK && b.CreatedAt.After(r.Last) {
			r.Last = b.CreatedAt
		}
	}
	for i := range out {
		out[i].Late = out[i].OK && (out[i].Last.IsZero() || ix.inv.CollectedAt.Sub(out[i].Last) > out[i].MaxAge)
	}
	return out
}

// ageLabel prints a duration in French: "3 h", "2 j", "2 j 4 h".
func ageLabel(d time.Duration) string {
	if d < time.Hour {
		return "moins d'1 h"
	}
	h := int(d.Round(time.Hour) / time.Hour)
	switch {
	case h < 48:
		return strconv.Itoa(h) + " h"
	case h%24 == 0 || h >= 24*14:
		return strconv.Itoa(h/24) + " j"
	}
	return strconv.Itoa(h/24) + " j " + strconv.Itoa(h%24) + " h"
}

// --- console page -------------------------------------------------------------

type backupsData struct {
	KPIs       []kpi
	Sources    []backupSourceRow
	Warnings   []core.CollectError
	Problems   []coverageRow
	Healthy    []coverageRow
	Uncovered  int
	Rows       []backupRow
	Pager      pager
	Q          string
	SourceOpt  []option
	StateOpt   []option
	TargetOpt  []option
	AgeOpt     []option
	HasAny     bool
	CanRestore bool // those that Stored tells
	Read       backupReads
	Told       []machineRow // machines typed in the console, with where their backups are said to be
}

// backupReads is what the task that reads the backups whole last found.
type backupReads struct {
	On, Any bool // the task is on; it already read something
	Sound   int
	Wrong   []backupReadRow // damaged, or not read
	list    map[string]store.BackupCheck
}

type backupReadRow struct {
	store.BackupCheck
	Name, URL string
}

func (s *Server) backupReads(r *http.Request, ix *index) (d backupReads) {
	cs, ok := s.Store.(store.BackupCheckStore)
	if !ok {
		return d
	}
	if s.Settings != nil {
		b := s.Settings.State().Tasks.BackupCheck
		d.On = b != nil && !b.Disabled
	}
	checks, err := cs.BackupChecks(r.Context())
	if err != nil {
		s.Logf("web: vérifications des sauvegardes : %v", err)
		return d
	}
	d.list = map[string]store.BackupCheck{}
	for _, c := range checks {
		srv, ok := ix.servers[c.Target]
		if !ok {
			continue
		}
		d.Any, d.list[c.Backup] = true, c
		if c.State == store.BackupSound {
			d.Sound++
			continue
		}
		row := backupReadRow{BackupCheck: c}
		row.Name, row.URL = ix.targetName(srv.Ref)
		d.Wrong = append(d.Wrong, row)
	}
	sort.Slice(d.Wrong, func(i, j int) bool {
		a, b := d.Wrong[i], d.Wrong[j]
		if a.State != b.State {
			return a.State == store.BackupDamaged
		}
		return a.Name < b.Name
	})
	return d
}

func (s *Server) backups(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	qv := r.URL.Query()
	d := backupsData{Sources: ix.backupSources(), Q: qv.Get("q")}
	d.Warnings = ix.warningsOf(core.KindBackup)
	_, keeps := s.Store.(store.TransferStore)
	d.CanRestore = keeps && s.canImport() && s.Jobs != nil && viewerOf(r).CanWrite(store.PermInfra)
	d.HasAny, d.Told = len(d.Sources) > 0, ix.machines(s.today(), nil)

	var total, recent, failed int
	var bytes int64
	var unsized bool // some sources do not give it
	for _, b := range ix.inv.Backups {
		total++
		bytes += b.Size
		unsized = unsized || b.Status == core.BackupOK && b.Size == 0
		if b.Failed() {
			failed++
		}
		if ix.inv.CollectedAt.Sub(b.CreatedAt) <= 24*time.Hour {
			recent++
		}
	}
	stale, late := 0, 0
	for _, c := range ix.findCoverage(nil) {
		switch c.State {
		case "uncovered":
			d.Uncovered++
		case "stale", "failed":
			stale++
			d.Problems = append(d.Problems, c)
		default:
			d.Healthy = append(d.Healthy, c)
		}
	}
	srcFailed := 0
	for _, src := range d.Sources {
		if !src.OK {
			srcFailed++
		}
		if src.Late {
			late++
		}
	}
	tone := func(bad bool, t string) string {
		if bad {
			return t
		}
		return "ok"
	}
	size := sizeLabel(bytes) + " au total"
	switch {
	case unsized && bytes == 0:
		size = "taille non donnée"
	case unsized:
		size = "au moins " + size
	}
	d.KPIs = []kpi{
		{Label: "Sauvegardes", Value: strconv.Itoa(total), Sub: size, Icon: "archive"},
		{Label: "Dernières 24 h", Value: strconv.Itoa(recent), Sub: "créées depuis hier", Icon: "refresh", URL: "/infra/sauvegardes?age=24h"},
		{Label: "En échec", Value: strconv.Itoa(failed), Sub: "échouées ou vérification ratée", Icon: "alert", Tone: tone(failed > 0, "bad"), URL: "/infra/sauvegardes?state=failed"},
		{Label: "VM et serveurs en retard", Value: strconv.Itoa(stale), Sub: "sans bonne sauvegarde récente", Icon: "server", Tone: tone(stale > 0, "warn"), URL: "/anomalies?code=D11"},
		{Label: "Sources", Value: strconv.Itoa(len(d.Sources)), Sub: strconv.Itoa(srcFailed) + " en échec · " + strconv.Itoa(late) + " en retard", Icon: "cpu", Tone: tone(srcFailed+late > 0, "warn")},
	}

	rows := ix.findBackups(qv)
	p, lo, hi := paginate(r, len(rows), pageSize)
	d.Rows, d.Pager = rows[lo:hi], p
	d.Read = s.backupReads(r, ix)
	for i := range d.Rows {
		if c, ok := d.Read.list[d.Rows[i].Ref.String()]; ok && c.State != store.BackupUnread && c.Of(d.Rows[i].Backup) {
			d.Rows[i].Check = &c
		}
	}
	d.SourceOpt = ix.sourceOptions(qv.Get("source"), core.KindBackup)
	d.StateOpt = options(qv.Get("state"), "", "Tous les états", "ok", "Réussies", "failed", "En échec", "running", "En cours")
	d.TargetOpt = options(qv.Get("target"), "", "Toutes", "linked", "Rattachées à une VM ou un serveur", "unlinked", "Non rattachées")
	d.AgeOpt = options(qv.Get("age"), "", "Toutes dates", "24h", "Dernières 24 h", "7d", "7 derniers jours", "30d+", "Plus de 30 jours")
	s.render(w, r, http.StatusOK, "backups", view{Title: "Sauvegardes", Nav: "backups", Snapshot: snap, Data: d})
}

// sizeLabel prints bytes in French units (Ko, Mo, Go, To).
func sizeLabel(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " o"
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	v := strconv.FormatFloat(float64(n)/float64(div), 'f', 1, 64)
	return strings.Replace(v, ".", ",", 1) + " " + string("KMGTP"[exp]) + "o"
}

// --- API ----------------------------------------------------------------------

func (s *Server) apiBackups(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if ix, _, ok := s.apiIndex(w, r); ok {
		pageOf(w, r, ix.findBackups(r.URL.Query()))
	}
}

func (s *Server) apiBackupCoverage(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if ix, _, ok := s.apiIndex(w, r); ok {
		pageOf(w, r, ix.findCoverage(r.URL.Query()))
	}
}
