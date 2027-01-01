package web

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

// The incident centre. An incident is declared and followed as a notice
// (notices.go): there is one place to announce an outage. This file adds
// what the team needs around it: outages nobody declared, a timeline, the
// customers hit, internal notes and the review.

const (
	incidentsPath = "/infra/incidents"
	noticesPath   = "/infra/annonces"

	outageMin    = 5 * time.Minute // shorter ones are not suggested
	outageWindow = 7 * 24 * time.Hour
	statsWindow  = 90 * 24 * time.Hour
	timelineLead = time.Hour // shown before the start and after the end
)

func (s *Server) incidentRoutes(mux *http.ServeMux) {
	const stat = store.PermStatus
	mux.HandleFunc("GET "+incidentsPath, s.space(stat, s.incidents))
	mux.HandleFunc("POST "+incidentsPath, s.writer(stat, s.incidentRecord))
	mux.HandleFunc("GET "+incidentsPath+"/{id}/clients.csv", s.space(stat, s.incidentCSV))
	mux.HandleFunc("GET "+incidentsPath+"/{id}/rapport.md", s.space(stat, s.incidentReport))
	mux.HandleFunc("POST "+incidentsPath+"/{id}/notes", s.writer(stat, s.incidentNote))
	mux.HandleFunc("POST "+incidentsPath+"/{id}/machines", s.writer(stat, s.incidentMachine))
	mux.HandleFunc("POST "+incidentsPath+"/{id}/bilan", s.writer(stat, s.incidentReview))
	mux.HandleFunc("POST "+incidentsPath+"/{id}/brouillon", s.writer(stat, s.incidentPrepare)) // checks PermAssistant itself
	mux.HandleFunc("POST "+incidentsPath+"/{id}/actions", s.writer(stat, s.incidentAction))
	mux.HandleFunc("POST "+incidentsPath+"/{id}/actions/{action}", s.writer(stat, s.incidentActionDone))
}

func (s *Server) incidentStore() (status.IncidentStore, bool) {
	st, ok := s.Store.(status.IncidentStore)
	return st, ok
}

// lastingLabel is a length with two units: the difference between 43 and
// 59 minutes matters here.
func lastingLabel(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 24*time.Hour:
		if m := int(d.Minutes()) % 60; m > 0 {
			return fmt.Sprintf("%d h %d min", int(d.Hours()), m)
		}
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	if h := int(d.Hours()) % 24; h > 0 {
		return fmt.Sprintf("%d j %d h", int(d.Hours())/24, h)
	}
	return fmt.Sprintf("%d j", int(d.Hours())/24)
}

// --- list ----------------------------------------------------------------------

type outageRow struct {
	status.Outage
	Names   []string
	Lasting time.Duration
	Declare string // form to declare it while it lasts
	Key     string // names it, to open its file afterwards
}

type incidentRow struct {
	noticeRow
	Lasting time.Duration
	Review  string // label
	Tone    string
	Todo    int // actions still to do
}

type incidentsData struct {
	KPIs         []kpi
	Outages      []outageRow
	Open, Closed []incidentRow
}

func (b *statusBoard) componentNames(ids []string) []string {
	var out []string
	for _, c := range b.Components {
		if slices.Contains(ids, c.ID) {
			out = append(out, c.Name)
		}
	}
	return out
}

func (s *Server) incidents(w http.ResponseWriter, r *http.Request) {
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	st, ok := s.statusStore()
	fs, ok2 := s.incidentStore()
	if !ok || !ok2 {
		s.fail(w, r, errNoStatusStore)
		return
	}
	outages, b, err := s.undeclared(r.Context(), st)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	now := s.Now()
	list, err := fs.IncidentFiles(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	files := map[string]status.IncidentFile{}
	for _, f := range list {
		files[f.ID] = f
	}

	var d incidentsData
	for _, o := range outages {
		q := url.Values{"kind": {string(status.KindIncident)}, "component": o.Components, "impact": {string(status.Down)}, "starts": {o.From.In(s.Loc).Format(formTime)}}
		row := outageRow{Outage: o, Names: b.componentNames(o.Components), Lasting: o.To.Sub(o.From), Key: outageKey(o)}
		if o.Ongoing {
			row.Declare = noticesPath + "/nouvelle?" + q.Encode()
		}
		d.Outages = append(d.Outages, row)
	}
	recent, resolved, reviews := 0, 0, 0
	var total time.Duration
	for _, n := range b.Notices {
		if n.Kind != status.KindIncident {
			continue
		}
		f := files[n.ID]
		row := incidentRow{noticeRow: b.row(n, now), Lasting: now.Sub(n.StartsAt)}
		if n.ClosedAt != nil {
			row.Lasting = n.ClosedAt.Sub(n.StartsAt)
		}
		for _, a := range f.Actions {
			if a.DoneAt == nil {
				row.Todo++
			}
		}
		if n.StartsAt.After(now.Add(-statsWindow)) {
			recent++
			if n.ClosedAt != nil {
				resolved++
				total += row.Lasting
			}
		}
		if row.Open {
			row.Review, row.Tone = "Après la résolution", "muted"
			d.Open = append(d.Open, row)
			continue
		}
		switch {
		case f.Review.DoneAt != nil:
			row.Review, row.Tone = "Terminé", "ok"
		case f.Review.Started():
			row.Review, row.Tone = "Commencé", "info"
		default:
			row.Review, row.Tone = "À écrire", "warn"
		}
		if f.Review.DoneAt == nil {
			reviews++
		}
		if len(d.Closed) < statusMaxShown {
			d.Closed = append(d.Closed, row)
		}
	}
	tone := func(n int, t string) string {
		if n == 0 {
			return ""
		}
		return t
	}
	average, sub := "—", "aucun incident résolu en 90 jours"
	if resolved > 0 {
		average, sub = lastingLabel(total/time.Duration(resolved)), "du début à la résolution, sur 90 jours"
	}
	d.KPIs = []kpi{
		{Label: "En cours", Value: num(len(d.Open)), Sub: "incidents non résolus", Tone: tone(len(d.Open), "bad"), Icon: "alert"},
		{Label: "Sur 90 jours", Value: num(recent), Sub: "incidents déclarés", Icon: "history"},
		{Label: "Durée moyenne", Value: average, Sub: sub, Icon: "clock"},
		{Label: "Bilans à finir", Value: num(reviews), Sub: "incidents résolus sans bilan terminé", Tone: tone(reviews, "warn"), Icon: "book"},
	}
	s.render(w, r, http.StatusOK, "incidents", view{Title: "Centre d'incidents", Nav: "incidents", Snapshot: snap, Data: d})
}

// --- one incident ---------------------------------------------------------------

type timelineRow struct {
	At    time.Time
	Tone  string
	Label string // translated
	Name  string // a component or a target, printed as it is
	By    string
	Who   actor  // By, in words
	Body  string // written by somebody, printed as it is
}

type hitMachine struct {
	Ref, Name string
	Manual    bool // written in the notice: it can be removed
}

type incidentImpact struct {
	KPIs     []kpi
	Rows     []impactRow
	Emails   string
	Machines []hitMachine
	Options  []option  // machines that can be added
	Unknown  []string  // components whose machines Cairn cannot tell
	At       time.Time // of the inventory
	Blind    bool      // no machine is known, so nobody can be listed
	Told     bool      // the customer portal says it to them
	Late     bool      // no inventory from the time of the incident is left
}

type incidentView struct {
	File     status.IncidentFile
	Lasting  time.Duration
	Timeline []timelineRow
	Impact   *incidentImpact // nil: the viewer may not see the servers
	Message  string          // last text written for customers
	// ReviewBase is the review the form was opened on.
	ReviewBase string
	// Draft is a review the assistant proposed, not saved.
	Draft *reviewDraft
}

// inventoryOf is the inventory to read an incident with: the current one
// while it lasts, else the one of its start.
func (s *Server) inventoryOf(ctx context.Context, n status.Notice) (*core.Inventory, error) {
	if h, ok := s.Store.(store.InventoryHistory); ok && n.ClosedAt != nil {
		inv, err := h.InventoryAt(ctx, n.StartsAt)
		if err == nil {
			return s.withManual(inv), nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	inv, _, err := s.loadInventory(ctx)
	return inv, err
}

// machinesOf lists the nodes behind the target of a component. False when
// it cannot be told: a panel that does not answer says nothing about the
// servers it manages.
func (ix *index) machinesOf(target string) ([]core.Node, bool) {
	kind, ref, _ := strings.Cut(target, ":")
	switch kind {
	case "node":
		if n, ok := ix.nodes[ref]; ok {
			return []core.Node{n}, true
		}
	case "vm":
		n, ok := ix.machine(ref)
		if d := ix.impact(n); ok && len(d.Nodes)+len(d.Rows) > 0 {
			return []core.Node{n}, true
		}
	}
	return nil, false
}

// hitBy joins what several machines carry, each server once.
func (ix *index) hitBy(nodes []core.Node) []impactRow {
	var out []impactRow
	seen := map[string]bool{}
	for _, n := range nodes {
		for _, row := range ix.impact(n).Rows {
			key := row.Ref.String()
			if row.Typed {
				key = "typed:" + row.Node.Ref.String()
				if row.Service != nil {
					key += ":" + row.Service.Ref.String()
				}
			}
			if !seen[key] {
				seen[key] = true
				out = append(out, row)
			}
		}
	}
	return out
}

// emailsOf lists the addresses to tell, without the customers whose
// servers were all suspended already.
func emailsOf(rows []impactRow) []string {
	set := map[string]bool{}
	for _, row := range rows {
		if !row.Suspended && row.Email != "" {
			set[strings.ToLower(row.Email)] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

func (s *Server) incidentImpact(r *http.Request, b *statusBoard, n status.Notice) (*incidentImpact, error) {
	inv, err := s.inventoryOf(r.Context(), n)
	if err != nil {
		return nil, err
	}
	ix := s.indexOf(inv)
	ix.who = viewerOf(r)
	d := &incidentImpact{At: inv.CollectedAt}
	d.Late = n.ClosedAt != nil && inv.CollectedAt.After(*n.ClosedAt)
	var nodes []core.Node
	seen := map[string]bool{}
	add := func(x core.Node, manual bool) {
		if ref := x.Ref.String(); !seen[ref] {
			seen[ref] = true
			nodes = append(nodes, x)
			d.Machines = append(d.Machines, hitMachine{Ref: ref, Name: firstNonEmpty(x.Name, x.FQDN, x.Ref.ID) + " · " + x.Ref.Instance, Manual: manual})
		}
	}
	for _, c := range b.Components {
		if !slices.Contains(n.Components, c.ID) {
			continue
		}
		list, ok := ix.machinesOf(c.Target)
		if !ok {
			d.Unknown = append(d.Unknown, c.Name)
		}
		for _, x := range list {
			add(x, false)
		}
	}
	for _, ref := range n.Machines {
		if x, ok := ix.machine(ref); ok {
			add(x, true)
		} else if !seen[ref] {
			seen[ref] = true
			d.Machines = append(d.Machines, hitMachine{Ref: ref, Name: ref, Manual: true})
		}
	}
	if len(n.Machines) < maxNoticeMachines {
		chosen := make([]option, len(d.Machines))
		for i, m := range d.Machines {
			chosen[i].Value = m.Ref
		}
		d.Options = s.otherMachines(r, inv, chosen)
	}
	if d.Told, err = s.toldInPortal(r.Context(), b, n); err != nil {
		return nil, err
	}
	d.Rows = ix.hitBy(nodes)
	emails := emailsOf(d.Rows)
	d.Emails = strings.Join(emails, ", ")
	running := 0
	for _, row := range d.Rows {
		if !row.Suspended {
			running++
		}
	}
	tone := ""
	if len(emails) > 0 {
		tone = "warn"
	}
	d.KPIs = []kpi{
		{Label: "Clients touchés", Value: num(len(emails)), Sub: "avec au moins un serveur en service", Icon: "users", Tone: tone},
		{Label: "Serveurs concernés", Value: num(running), Sub: "sans ceux déjà suspendus", Icon: "server"},
		{Label: "Machines", Value: num(len(d.Machines)), Sub: "trouvées ou indiquées", Icon: "cpu"},
	}
	if d.Blind = len(d.Machines) == 0 && len(d.Unknown) > 0; d.Blind { // not known is not zero
		for i := range d.KPIs {
			d.KPIs[i].Value, d.KPIs[i].Sub = "—", "machines à préciser"
		}
	}
	return d, nil
}

// systemActions are the audit actions that touch a system: what somebody
// did through Cairn shortly before an outage may explain it.
var systemActions = map[string]string{
	string(action.Restart):   "Serveur redémarré depuis Cairn",
	string(action.Suspend):   "Service suspendu depuis Cairn",
	string(action.Unsuspend): "Service réactivé depuis Cairn",
}

func (s *Server) incidentTimeline(r *http.Request, b *statusBoard, n status.Notice, f status.IncidentFile) ([]timelineRow, error) {
	now := s.Now()
	from, to := n.StartsAt.Add(-timelineLead), now
	if n.ClosedAt != nil {
		to = n.ClosedAt.Add(timelineLead)
	}
	out := []timelineRow{{At: n.StartsAt, Tone: "bad", Label: "Début de l'incident"}, {At: n.CreatedAt, Tone: "info", Label: "Incident déclaré", By: n.CreatedBy, Body: n.Body}}
	for _, u := range n.Updates {
		row := timelineRow{At: u.At, Tone: "info", Label: stageLabels[u.Stage], By: u.By, Body: u.Body}
		if u.Stage == status.Resolved {
			row.Tone = "ok"
		}
		out = append(out, row)
	}
	for _, x := range f.Notes {
		row := timelineRow{At: x.At, Tone: "muted", Label: "Note interne", By: x.By, Body: x.Body}
		if x.Kind == status.NoteAlert {
			row.Label = "Alerte lancée vers l'équipe"
		}
		out = append(out, row)
	}
	st, ok := s.statusStore()
	if !ok {
		return nil, errNoStatusStore
	}
	periods, err := st.Periods(r.Context(), from.Add(-24*time.Hour)) // a day more, to know the state before
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	var measured []string
	for _, c := range b.Components {
		if slices.Contains(n.Components, c.ID) && c.Target != status.TargetManual {
			names[c.ID], measured = c.Name, append(measured, c.ID)
		}
	}
	for _, c := range status.StateChanges(periods, measured, from, to, now) {
		out = append(out, timelineRow{At: c.At, Tone: stateTones[c.State], Label: "État relevé : " + stateLabels[c.State], Name: names[c.Component]})
	}
	if viewerOf(r).CanRead(store.PermAudit) {
		events, err := s.Store.ListAudit(r.Context(), store.AuditFilter{Since: from})
		if err != nil {
			return nil, err
		}
		var ix *index
		if b.Inventory != nil {
			ix = s.indexOf(b.Inventory)
			ix.who = viewerOf(r)
		}
		for _, e := range events {
			if label, ok := systemActions[e.Action]; ok && e.Step == store.StepDone && !e.Time.After(to) {
				row := timelineRow{At: e.Time, Tone: "muted", Label: label, Name: e.Target, By: e.Actor}
				if ix != nil {
					if name, _ := ix.refName(e.Target); name != "" {
						row.Name = name
					}
				}
				out = append(out, row)
			}
		}
	}
	by := make([]string, len(out))
	for i := range out {
		by[i] = out[i].By
	}
	who, err := s.actorNames(r.Context(), viewerOf(r), by)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Who = who[out[i].By]
	}
	slices.SortStableFunc(out, func(a, b timelineRow) int { return a.At.Compare(b.At) })
	return out, nil
}

func (s *Server) incidentView(r *http.Request, b *statusBoard, n status.Notice) (*incidentView, error) {
	fs, ok := s.incidentStore()
	if !ok {
		return nil, errNoStatusStore
	}
	f, err := fs.IncidentFile(r.Context(), n.ID)
	if err != nil {
		return nil, err
	}
	d := &incidentView{File: f, Lasting: s.Now().Sub(n.StartsAt), Message: n.Body, ReviewBase: reviewStamp(f.Review)}
	if n.ClosedAt != nil {
		d.Lasting = n.ClosedAt.Sub(n.StartsAt)
	}
	if u := len(n.Updates); u > 0 {
		d.Message = n.Updates[u-1].Body
	}
	if d.Timeline, err = s.incidentTimeline(r, b, n, f); err != nil {
		return nil, err
	}
	if viewerOf(r).CanRead(store.PermInfra) {
		if d.Impact, err = s.incidentImpact(r, b, n); err != nil {
			return nil, err
		}
		if err := s.addStops(r.Context(), d, n); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// incident finds the incident of the path; it answers itself otherwise.
func (s *Server) incident(w http.ResponseWriter, r *http.Request) (*statusBoard, status.Notice, bool) {
	b, err := s.board(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return nil, status.Notice{}, false
	}
	i := slices.IndexFunc(b.Notices, func(n status.Notice) bool { return n.ID == r.PathValue("id") && n.Kind == status.KindIncident })
	if i < 0 {
		s.notFound(w, r)
		return nil, status.Notice{}, false
	}
	return b, b.Notices[i], true
}

// incidentImpactFor loads the customers hit for an export; it answers
// itself on failure.
func (s *Server) incidentImpactFor(w http.ResponseWriter, r *http.Request) (*incidentImpact, bool) {
	if !viewerOf(r).CanRead(store.PermInfra) {
		s.forbidden(w, r, store.PermInfra)
		return nil, false
	}
	b, n, ok := s.incident(w, r)
	if !ok {
		return nil, false
	}
	v, err := s.incidentView(r, b, n)
	if err != nil {
		s.fail(w, r, err)
		return nil, false
	}
	return v.Impact, true
}

func (s *Server) incidentCSV(w http.ResponseWriter, r *http.Request) {
	if d, ok := s.incidentImpactFor(w, r); ok {
		s.impactCSV(w, r, d.Rows)
	}
}

// --- changes to the file --------------------------------------------------------

// editIncident changes the file of the incident in the path and goes back
// to its page.
func (s *Server) editIncident(w http.ResponseWriter, r *http.Request, act, detail, done, anchor string, change func(*status.IncidentFile) error) {
	_, n, ok := s.incident(w, r)
	if !ok {
		return
	}
	fs, ok := s.incidentStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	// Check first: a refused form leaves nothing in the audit log.
	f, err := fs.IncidentFile(r.Context(), n.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := change(&f); err != nil {
		s.showNotice(w, r, http.StatusUnprocessableEntity, "", err.Error())
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err = s.audited(ctx, viewerOf(r).Name(), act, "notice:"+n.ID, detail, func() error { return status.EditFile(ctx, fs, n.ID, change) })
	if errors.Is(err, status.ErrFileChanged) {
		s.showNotice(w, r, http.StatusConflict, "", err.Error())
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: done})
	http.Redirect(w, r, noticesPath+"/"+n.ID+anchor, http.StatusSeeOther)
}

func (s *Server) stamp() time.Time { return s.Now().UTC().Truncate(time.Millisecond) }

func (s *Server) incidentNote(w http.ResponseWriter, r *http.Request) {
	note := status.Note{At: s.stamp(), By: viewerOf(r).Name(), Body: formText(r, "note")}
	s.editIncident(w, r, "incident.note", "", "Note ajoutée.", "#chronologie", func(f *status.IncidentFile) error { return f.AddNote(note) })
}

// incidentMachine changes the machines of the notice itself: the machine
// pages and the customer portal read them there.
func (s *Server) incidentMachine(w http.ResponseWriter, r *http.Request) {
	if !viewerOf(r).CanRead(store.PermInfra) {
		s.forbidden(w, r, store.PermInfra)
		return
	}
	_, n, ok := s.incident(w, r)
	if !ok {
		return
	}
	fs, ok := s.incidentStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	ref, hit := formText(r, "machine"), r.PostFormValue("retirer") != "1"
	done := "Machine retirée."
	if hit {
		done = "Machine ajoutée."
		inv, _, err := s.loadInventory(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if len(s.noticeMachines(r, inv, []string{ref})) == 0 {
			s.showNotice(w, r, http.StatusUnprocessableEntity, "", "Machine : choix inconnu")
			return
		}
		if len(n.Machines) >= maxNoticeMachines {
			s.showNotice(w, r, http.StatusUnprocessableEntity, "", "Machine : 100 au plus par incident")
			return
		}
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, viewerOf(r).Name(), "incident.machine", "notice:"+n.ID, fmt.Sprintf("machine=%s hit=%t", truncate(ref, 300), hit), func() error { return fs.SetNoticeMachine(ctx, n.ID, ref, hit) }); err != nil {
		s.fail(w, r, err)
		return
	}
	s.forgetBoard()
	s.notify(r, &flash{Tone: "ok", Title: done})
	http.Redirect(w, r, noticesPath+"/"+n.ID+"#impact", http.StatusSeeOther)
}

// toldInPortal reports whether the customers hit see the incident in the
// portal by themselves.
func (s *Server) toldInPortal(ctx context.Context, b *statusBoard, n status.Notice) (bool, error) {
	ts, ok := s.portalStore()
	if !ok || !n.Public || !b.Page.Public {
		return false, nil
	}
	set, err := ts.PortalSettings(ctx)
	return set.Incidents, err
}

// reviewStamp tells whether a review was changed since a form was opened.
func reviewStamp(r status.Review) string {
	if r.At == nil {
		return ""
	}
	return r.At.UTC().Format(time.RFC3339Nano)
}

func (s *Server) incidentReview(w http.ResponseWriter, r *http.Request) {
	at := s.stamp()
	rev := status.Review{Cause: formText(r, "cause"), Detection: formText(r, "detection"), Fix: formText(r, "fix"), Lessons: formText(r, "lessons"), By: viewerOf(r).Name(), At: &at}
	done := "Bilan enregistré."
	if r.PostFormValue("done") == "1" {
		rev.DoneAt, done = &at, "Bilan terminé."
	}
	base := r.PostFormValue("base")
	again := func(code int, problem string) { // keep what was typed
		s.showNotice(w, r, code, "", problem, func(d *noticeData) {
			if d.File != nil {
				d.File.File.Review, d.File.ReviewBase = rev, base
				d.File.File.Review.DoneAt = nil
				d.File.propose(s.reviewDraft(r), false)
			}
		})
	}
	if err := rev.Validate(); err != nil {
		again(http.StatusUnprocessableEntity, err.Error())
		return
	}
	fs, ok := s.incidentStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	f, err := fs.IncidentFile(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	addTicked := func(f *status.IncidentFile) error { // what was ticked among the actions proposed
		for _, x := range r.PostForm["suite"] {
			if err := f.AddAction(status.FollowUp{ID: status.NewID(), Text: strings.TrimSpace(x), By: rev.By, At: at}); err != nil {
				return err
			}
		}
		return nil
	}
	if err := addTicked(&f); err != nil {
		again(http.StatusUnprocessableEntity, err.Error())
		return
	}
	if reviewStamp(f.Review) != base {
		again(http.StatusConflict, "Quelqu'un a modifié ce bilan entre-temps. Ton texte est gardé ci-dessous : copie-le avant de recharger la page")
		return
	}
	s.editIncident(w, r, "incident.review", fmt.Sprintf("done=%t actions=%d", rev.DoneAt != nil, len(r.PostForm["suite"])), done, "#bilan", func(f *status.IncidentFile) error {
		if reviewStamp(f.Review) != base {
			return status.ErrFileChanged
		}
		f.Review = rev
		return addTicked(f)
	})
}

func (s *Server) incidentAction(w http.ResponseWriter, r *http.Request) {
	a := status.FollowUp{ID: status.NewID(), Text: formText(r, "text"), By: viewerOf(r).Name(), At: s.stamp()}
	s.editIncident(w, r, "incident.action", "action="+a.ID, "Action ajoutée.", "#bilan", func(f *status.IncidentFile) error { return f.AddAction(a) })
}

func (s *Server) incidentActionDone(w http.ResponseWriter, r *http.Request) {
	id, done, at, by := r.PathValue("action"), r.PostFormValue("done") == "1", s.stamp(), viewerOf(r).Name()
	title := "Action rouverte."
	if done {
		title = "Action faite."
	}
	s.editIncident(w, r, "incident.action", fmt.Sprintf("action=%s done=%t", truncate(id, 40), done), title, "#bilan", func(f *status.IncidentFile) error { return f.SetAction(id, done, by, at) })
}

// incidentRecord opens the file of an outage that is over and that nobody
// declared: an internal incident with the measured start and end. Nothing
// is announced. The span is taken from the measures, not from the form.
func (s *Server) incidentRecord(w http.ResponseWriter, r *http.Request) {
	st, ok := s.statusStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	outages, b, err := s.undeclared(r.Context(), st)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	i := slices.IndexFunc(outages, func(o status.Outage) bool { return !o.Ongoing && outageKey(o) == r.PostFormValue("panne") })
	if i < 0 {
		s.notify(r, &flash{Tone: "warn", Title: "Cette panne a déjà son dossier, ou n'est plus dans les mesures."})
		http.Redirect(w, r, incidentsPath, http.StatusSeeOther)
		return
	}
	o := outages[i]
	names := truncate(strings.Join(b.componentNames(o.Components), ", "), 80)
	n := status.Notice{ID: status.NewID(), Kind: status.KindIncident, Title: "Panne relevée : " + names, Body: "Panne mesurée par Cairn. Aucun incident n'avait été déclaré.",
		Components: o.Components, Impact: status.Down, Stage: status.Resolved, StartsAt: o.From, ClosedAt: &o.To, CreatedAt: s.stamp(), CreatedBy: viewerOf(r).Name(),
		Machines: componentMachines(b.Inventory, b.Components, o.Components)}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, n.CreatedBy, "notice.create", "notice:"+n.ID, "kind=incident public=false measured=true", func() error { return st.InsertNotice(ctx, n) }); err != nil {
		s.fail(w, r, err)
		return
	}
	s.forgetBoard()
	s.notify(r, &flash{Tone: "ok", Title: "Dossier ouvert. Rien n'a été publié."})
	http.Redirect(w, r, noticesPath+"/"+n.ID, http.StatusSeeOther)
}

func outageKey(o status.Outage) string {
	return o.Components[0] + "@" + o.From.UTC().Format(time.RFC3339Nano)
}

// undeclared lists the recent measured outages without an incident.
func (s *Server) undeclared(ctx context.Context, st status.Store) ([]status.Outage, *statusBoard, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	now := s.Now()
	periods, err := st.Periods(ctx, now.Add(-outageWindow))
	if err != nil {
		return nil, nil, err
	}
	return status.Undeclared(periods, b.Components, b.Notices, now.Add(-outageWindow), now, outageMin), b, nil
}

// --- report ----------------------------------------------------------------------

// incidentReport is the file as Markdown, to keep or to share with the
// team. It names no customer: only how many were hit.
func (s *Server) incidentReport(w http.ResponseWriter, r *http.Request) {
	b, n, ok := s.incident(w, r)
	if !ok {
		return
	}
	v, err := s.incidentView(r, b, n)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tr := catalogs[s.langOf(r)].text
	when := func(t time.Time) string { return s.fmtTime(t, "2006-01-02 15:04") }
	oneLine := strings.NewReplacer("\r", " ", "\n", " ")
	var sb strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&sb, format+"\n", args...) }
	p("# %s\n", oneLine.Replace(n.Title))
	p("- %s : %s", tr("Début"), when(n.StartsAt))
	if n.ClosedAt != nil {
		p("- %s : %s", tr("Fin"), when(*n.ClosedAt))
	} else {
		p("- %s : %s", tr("Fin"), tr("En cours"))
	}
	p("- %s : %s", tr("Durée"), tr(lastingLabel(v.Lasting)))
	p("- %s : %s", tr("Effet"), tr(stateLabels[n.Impact]))
	if names := b.componentNames(n.Components); len(names) > 0 {
		p("- %s : %s", tr("Composants touchés"), oneLine.Replace(strings.Join(names, ", ")))
	}
	if v.Impact != nil {
		for _, k := range v.Impact.KPIs {
			p("- %s : %s", tr(k.Label), k.Value)
		}
	}
	p("\n## %s\n", tr("Chronologie"))
	for _, t := range v.Timeline {
		line := when(t.At) + " : " + tr(t.Label)
		if t.Name != "" {
			line += " (" + t.Name + ")"
		}
		if t.By != "" {
			line += ", " + t.By
		}
		p("- %s", oneLine.Replace(line))
		if t.Body != "" {
			p("  > %s", strings.ReplaceAll(t.Body, "\n", "\n  > "))
		}
	}
	p("\n## %s", tr("Bilan"))
	rev := v.File.Review
	for _, x := range [][2]string{{"Cause", rev.Cause}, {"Comment on l'a su", rev.Detection}, {"Ce qui a réglé le problème", rev.Fix}, {"Ce qu'on change", rev.Lessons}} {
		p("\n### %s\n\n%s", tr(x[0]), firstNonEmpty(x[1], tr("À écrire")))
	}
	if len(v.File.Actions) > 0 {
		p("\n### %s\n", tr("Suites à donner"))
		for _, a := range v.File.Actions {
			mark := " "
			if a.DoneAt != nil {
				mark = "x"
			}
			p("- [%s] %s", mark, a.Text)
		}
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="incident-`+n.StartsAt.In(s.Loc).Format("2006-01-02")+`.md"`)
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodHead {
		w.Write([]byte(sb.String()))
	}
}

// --- alerts to the team ------------------------------------------------------------

// alertIncident tells the team's channels, and notes it in the file.
func (s *Server) alertIncident(ctx context.Context, n status.Notice, body string, resolved bool) {
	if !s.Alerts.Listening(alert.KindIncident) {
		return
	}
	title := "incident : " + n.Title
	if resolved {
		title = "incident résolu : " + n.Title
	}
	lines := []string{body, "Effet : " + stateLabels[n.Impact], "Début : " + s.fmtTime(n.StartsAt, "02/01/2006 15:04")}
	s.background(func() { s.Alerts.Incident(context.WithoutCancel(ctx), title, lines, resolved) })
	if fs, ok := s.incidentStore(); ok {
		note := status.Note{At: s.stamp(), By: "cairn", Kind: status.NoteAlert}
		if err := status.EditFile(ctx, fs, n.ID, func(f *status.IncidentFile) error { return f.AddNote(note) }); err != nil {
			s.Logf("web: dossier d'incident %s : %v", n.ID, err)
		}
	}
}

// outageWatch remembers which measured outages the team was told about.
type outageWatch struct {
	mu      sync.Mutex
	started bool
	told    map[string]time.Time // component -> start of its outage
}

// watchOutages alerts once when a component has been measured down for
// outageMin and no incident is open on it, and once when it is back.
// A tool that stops answering is left out: the "source" alert says it.
func (s *Server) watchOutages(ctx context.Context, st status.Store, components []status.Component, notices []status.Notice, now time.Time) error {
	if !s.Alerts.Listening(alert.KindIncident) {
		return nil
	}
	w := &s.status.watch
	w.mu.Lock()
	defer w.mu.Unlock()
	first := !w.started
	w.started = true
	if w.told == nil {
		w.told = map[string]time.Time{}
	}
	for _, c := range components {
		if c.Target == status.TargetManual || strings.HasPrefix(c.Target, "source:") || strings.HasPrefix(c.Target, checkTarget) {
			continue // the last two have an alert of their own
		}
		last, err := st.LastPeriod(ctx, c.ID)
		if err != nil {
			return err
		}
		if last == nil || last.State == status.Unknown {
			continue // not known: neither down nor back
		}
		since, told := w.told[c.ID]
		if last.State != status.Down {
			if told {
				delete(w.told, c.ID)
				name, length := c.Name, last.From.Sub(since)
				s.background(func() {
					s.Alerts.Incident(context.WithoutCancel(ctx), "fin de la panne mesurée : "+name, []string{"Durée : " + lastingLabel(length)}, true)
				})
			}
			continue
		}
		open := slices.ContainsFunc(notices, func(n status.Notice) bool {
			return n.Kind == status.KindIncident && n.Phase(now) == status.Active && slices.Contains(n.Components, c.ID)
		})
		if told || open || now.Sub(last.From) < outageMin {
			continue
		}
		w.told[c.ID] = last.From
		if first && now.Sub(last.From) > 2*outageMin {
			continue // told before Cairn restarted
		}
		name, start := c.Name, s.fmtTime(last.From, "02/01/2006 15:04")
		s.background(func() {
			s.Alerts.Incident(context.WithoutCancel(ctx), "panne mesurée sans incident déclaré : "+name, []string{"Depuis : " + start, "Pour prévenir tes clients : Centre d'incidents, puis Déclarer"}, false)
		})
	}
	return nil
}
