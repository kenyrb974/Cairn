package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

// Page de statut and Annonces: what operators publish. Every
// change is audited, like the other actions of the console.

func (s *Server) statusRoutes(mux *http.ServeMux) {
	const stat = store.PermStatus
	mux.HandleFunc("GET /statut", s.statusPreview)
	mux.HandleFunc("GET /infra/statut", s.space(stat, s.statusAdmin))
	mux.HandleFunc("POST /infra/statut/page", s.writer(stat, s.statusPageSave))
	mux.HandleFunc("POST /infra/statut/composants", s.writer(stat, s.componentSave))
	mux.HandleFunc("GET /infra/statut/composants/{id}", s.writer(stat, s.componentForm))
	mux.HandleFunc("POST /infra/statut/composants/{id}", s.writer(stat, s.componentSave))
	mux.HandleFunc("POST /infra/statut/composants/{id}/retirer", s.writer(stat, s.componentRemove))
	mux.HandleFunc("POST /infra/statut/composants/{id}/visibilite", s.writer(stat, s.componentShow))
	mux.HandleFunc("POST /infra/statut/composants/{id}/deplacer", s.writer(stat, s.componentMove))
	mux.HandleFunc("GET /infra/annonces", s.space(stat, s.notices))
	mux.HandleFunc("POST /infra/annonces", s.writer(stat, s.noticeCreate))
	mux.HandleFunc("GET /infra/annonces/nouvelle", s.writer(stat, s.noticeForm))
	mux.HandleFunc("GET /infra/annonces/{id}", s.space(stat, s.notice))
	mux.HandleFunc("POST /infra/annonces/{id}", s.writer(stat, s.noticeUpdate))
}

// leakError refuses private data in a text meant for the public page.
func leakError(inv *core.Inventory, texts ...string) error {
	for _, t := range texts {
		if found := status.Leak(t, inv); found != "" {
			return fmt.Errorf("« %s » n'a pas sa place sur une page publique (adresse IP, nom de node ou e-mail d'un client). Retire-le, ou garde l'élément interne", found)
		}
	}
	return nil
}

func formText(r *http.Request, name string) string {
	return strings.TrimSpace(strings.ReplaceAll(r.PostFormValue(name), "\r\n", "\n"))
}

// --- status page and components -----------------------------------------------

type componentRow struct {
	status.Component
	State  status.State
	Target string // readable
	Uptime string
}

type statusAdminData struct {
	Page       status.Page
	Components []componentRow
	Form       componentFormData
	Shown      int  // components visitors see
	Watching   bool // an inventory recent enough to measure
	MaxAge     string
	PageError  string
}

type componentFormData struct {
	Component status.Component
	Targets   []targetGroup
	Error     string
}

type targetOption struct {
	Group, Value, Label string
}

// targetGroup is a titled part of the list of targets.
type targetGroup struct {
	Name    string // "" for the choices outside any group
	Options []targetOption
}

func groupTargets(list []targetOption) []targetGroup {
	var out []targetGroup
	for _, t := range list {
		if len(out) == 0 || out[len(out)-1].Name != t.Group {
			out = append(out, targetGroup{Name: t.Group})
		}
		g := &out[len(out)-1]
		g.Options = append(g.Options, t)
	}
	return out
}

// targetOptions lists what can be measured.
func (s *Server) targetOptions(inv *core.Inventory) []targetOption {
	out := targetsIn(inv)
	if s.Settings != nil {
		for _, c := range s.Settings.State().Checks {
			out = append(out, targetOption{"Adresses surveillées", checkTarget + c.ID, c.Name + " (" + checkWhat(c.Check) + ") : répond"})
		}
	}
	return out
}

// targetsIn lists what can be measured in the inventory, group by group.
func targetsIn(inv *core.Inventory) []targetOption {
	out := []targetOption{{"", status.TargetManual, "Rien : je déclare les incidents moi-même"}}
	if inv == nil {
		return out
	}
	for _, x := range inv.Sources {
		if x.Kind == core.KindPanel || x.Kind == core.KindBilling || x.Kind == core.KindHypervisor {
			out = append(out, targetOption{"Outils", "source:" + x.Name, kindLabel(x.Kind) + " " + x.Name + " (" + systemLabel(x.System) + ") : l'API répond"})
		}
	}
	for _, n := range inv.Nodes {
		if n.Ref.Manual() {
			continue // nothing measures it
		}
		label := "Node " + firstNonEmpty(n.Name, n.FQDN)
		if n.Status == "" {
			if vm, ok := core.NodeVM(n, inv.VMs); ok {
				label += " : sa VM " + vm.Name + " est en marche"
			} else {
				label += " : pas mesurable (aucune VM Proxmox à son nom)"
			}
		} else {
			label += " (" + systemLabel(n.Ref.System) + ") : l'hôte est en ligne"
		}
		out = append(out, targetOption{"Nodes", "node:" + n.Ref.String(), label})
	}
	for _, t := range inv.Tunnels {
		out = append(out, targetOption{"Tunnels", "tunnel:" + t.Ref.String(), "Tunnel " + t.Name + " : connecté"})
	}
	for _, v := range inv.VMs {
		if !v.Template {
			out = append(out, targetOption{"Machines virtuelles", "vm:" + v.Ref.String(), "VM " + firstNonEmpty(v.Name, v.Ref.ID) + " : en marche"})
		}
	}
	return out
}

func (s *Server) showStatusAdmin(w http.ResponseWriter, r *http.Request, code int, d statusAdminData) {
	inv, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	b, err := s.board(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if d.PageError == "" {
		d.Page = b.Page
	}
	targets := s.targetOptions(inv)
	for _, c := range b.Components {
		label := c.Target + " (absent de l'inventaire)"
		if i := slices.IndexFunc(targets, func(t targetOption) bool { return t.Value == c.Target }); i >= 0 {
			label = targets[i].Label
		}
		if c.Public {
			d.Shown++
		}
		d.Components = append(d.Components, componentRow{Component: c, State: b.States[c.ID], Target: label, Uptime: uptimeLabel(b.Days[c.ID])})
	}
	d.Form.Targets = groupTargets(targets)
	if d.Form.Error == "" {
		d.Form.Component.Public = true // the page itself stays private until published
	}
	d.Watching = snap.Present && s.Now().Sub(snap.At) <= s.statusMaxAge()
	d.MaxAge = humanDuration(s.statusMaxAge())
	s.render(w, r, code, "status_admin", view{Title: "Page de statut", Nav: "status", Snapshot: snap, Data: d})
}

func (s *Server) statusAdmin(w http.ResponseWriter, r *http.Request) {
	s.showStatusAdmin(w, r, http.StatusOK, statusAdminData{})
}

func (s *Server) statusPageSave(w http.ResponseWriter, r *http.Request) {
	st, ok := s.statusStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	p := status.Page{Title: formText(r, "title"), Intro: formText(r, "intro"), Public: r.PostFormValue("public") == "1",
		Site: formText(r, "site"), HideAvailability: r.PostFormValue("availability") != "1", Figures: r.PostFormValue("figures") == "1", Machines: r.PostFormValue("machines") == "1"}
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := firstError(p.Validate(), leakError(inv, p.Title, p.Intro, p.Site)); err != nil {
		s.showStatusAdmin(w, r, http.StatusUnprocessableEntity, statusAdminData{Page: p, PageError: err.Error()})
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, viewerOf(r).Name(), "status.page", "status:page", fmt.Sprintf("public=%t availability=%t figures=%t machines=%t", p.Public, !p.HideAvailability, p.Figures, p.Machines), func() error {
		return st.SaveStatusPage(ctx, p)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	s.forgetBoard()
	tone, title := "ok", "Page enregistrée. Elle reste privée : il faut un compte pour la voir."
	if p.Public {
		title = "Page enregistrée et publique : tout le monde peut la lire sur /statut."
		list, err := componentsInUse(r.Context(), st)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !slices.ContainsFunc(list, func(c status.Component) bool { return c.Public }) {
			tone, title = "warn", "Page publiée, mais aucun composant n'y est affiché."
		}
	}
	s.notify(r, &flash{Tone: tone, Title: title})
	http.Redirect(w, r, "/infra/statut", http.StatusSeeOther)
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// component finds a component in use.
func (s *Server) component(r *http.Request, st status.Store, id string) (status.Component, bool, error) {
	list, err := st.StatusComponents(r.Context())
	if err != nil {
		return status.Component{}, false, err
	}
	i := slices.IndexFunc(list, func(c status.Component) bool { return c.ID == id && c.RemovedAt == nil })
	if i < 0 {
		return status.Component{}, false, nil
	}
	return list[i], true, nil
}

func (s *Server) componentForm(w http.ResponseWriter, r *http.Request) {
	st, ok := s.statusStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	c, found, err := s.component(r, st, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !found {
		s.notFound(w, r)
		return
	}
	s.showComponent(w, r, http.StatusOK, c, "")
}

func (s *Server) showComponent(w http.ResponseWriter, r *http.Request, code int, c status.Component, problem string) {
	inv, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	targets := s.targetOptions(inv)
	if !slices.ContainsFunc(targets, func(t targetOption) bool { return t.Value == c.Target }) {
		targets = slices.Insert(targets, 1, targetOption{"", c.Target, c.Target + " (absent de l'inventaire)"})
	}
	d := componentFormData{Component: c, Targets: groupTargets(targets), Error: problem}
	s.render(w, r, code, "status_component", view{Title: "Modifier un composant", Nav: "status", Snapshot: snap, Crumbs: []crumb{{"Page de statut", "/infra/statut"}}, Data: d})
}

// componentSave adds a component, or changes the one in the path.
func (s *Server) componentSave(w http.ResponseWriter, r *http.Request) {
	st, ok := s.statusStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	id := r.PathValue("id")
	c := status.Component{ID: status.NewID(), CreatedAt: s.Now().UTC().Truncate(time.Millisecond)}
	act := "status.component.create"
	if id != "" {
		old, found, err := s.component(r, st, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !found {
			s.notFound(w, r)
			return
		}
		c, act = old, "status.component.update"
	} else {
		list, err := componentsInUse(r.Context(), st)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		c.Position = 10 // new components go last
		if len(list) > 0 {
			c.Position = list[len(list)-1].Position + 10
		}
	}
	c.Name, c.Group, c.Target, c.Public = formText(r, "name"), formText(r, "group"), formText(r, "target"), r.PostFormValue("public") == "1"
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	bad := c.Validate()
	if bad == nil && c.Public {
		bad = leakError(inv, c.Name, c.Group)
	}
	if bad != nil {
		if id != "" {
			s.showComponent(w, r, http.StatusUnprocessableEntity, c, bad.Error())
			return
		}
		s.showStatusAdmin(w, r, http.StatusUnprocessableEntity, statusAdminData{Form: componentFormData{Component: c, Error: bad.Error()}})
		return
	}
	done := "Composant « " + c.Name + " » enregistré."
	if !c.Public {
		done = "Composant « " + c.Name + " » enregistré, mais masqué : les visiteurs ne le voient pas."
	}
	s.saveComponent(w, r, st, c, act, done)
}

// componentsInUse lists the components that were not removed, in page order.
func componentsInUse(ctx context.Context, st status.Store) ([]status.Component, error) {
	all, err := st.StatusComponents(ctx)
	if err != nil {
		return nil, err
	}
	list := slices.DeleteFunc(slices.Clone(all), func(c status.Component) bool { return c.RemovedAt != nil })
	slices.SortStableFunc(list, func(a, b status.Component) int { return a.Position - b.Position })
	return list, nil
}

// componentShow shows a component to visitors (public=1), or hides it.
func (s *Server) componentShow(w http.ResponseWriter, r *http.Request) {
	st, ok := s.statusStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	c, found, err := s.component(r, st, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !found {
		s.notFound(w, r)
		return
	}
	c.Public = r.PostFormValue("public") == "1"
	done := "Composant « " + c.Name + " » masqué : les visiteurs ne le voient plus."
	if c.Public {
		inv, _, err := s.loadInventory(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		// Hidden names are not checked when saved: check before showing.
		if err := leakError(inv, c.Name, c.Group); err != nil {
			s.showComponent(w, r, http.StatusUnprocessableEntity, c, err.Error())
			return
		}
		done = "Composant « " + c.Name + " » affiché sur la page de statut."
	}
	s.saveComponent(w, r, st, c, "status.component.update", done)
}

// componentMove moves a component one line up (sens=haut) or down.
func (s *Server) componentMove(w http.ResponseWriter, r *http.Request) {
	st, ok := s.statusStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	list, err := componentsInUse(r.Context(), st)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id := r.PathValue("id")
	i := slices.IndexFunc(list, func(c status.Component) bool { return c.ID == id })
	if i < 0 {
		s.notFound(w, r)
		return
	}
	j := i + 1
	if r.PostFormValue("sens") == "haut" {
		j = i - 1
	}
	if j >= 0 && j < len(list) {
		list[i], list[j] = list[j], list[i]
		ctx, cancel := s.detached(r)
		defer cancel()
		if err := s.audited(ctx, viewerOf(r).Name(), "status.component.move", "status:component:"+id, fmt.Sprintf("line=%d", j+1), func() error {
			// Older components may share a position: number them all again.
			for k, c := range list {
				if pos := (k + 1) * 10; c.Position != pos {
					c.Position = pos
					if err := st.SaveStatusComponent(ctx, c); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			s.fail(w, r, err)
			return
		}
		s.forgetBoard()
	}
	http.Redirect(w, r, "/infra/statut", http.StatusSeeOther)
}

func (s *Server) saveComponent(w http.ResponseWriter, r *http.Request, st status.Store, c status.Component, act, done string) {
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, viewerOf(r).Name(), act, "status:component:"+c.ID, fmt.Sprintf("name=%s target=%s public=%t", c.Name, c.Target, c.Public), func() error {
		return st.SaveStatusComponent(ctx, c)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	s.forgetBoard()
	s.notify(r, &flash{Tone: "ok", Title: done})
	http.Redirect(w, r, "/infra/statut", http.StatusSeeOther)
}

func (s *Server) componentRemove(w http.ResponseWriter, r *http.Request) {
	st, ok := s.statusStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	c, found, err := s.component(r, st, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !found {
		s.notFound(w, r)
		return
	}
	at := s.Now().UTC().Truncate(time.Millisecond)
	c.RemovedAt = &at
	s.saveComponent(w, r, st, c, "status.component.remove", "Composant « "+c.Name+" » retiré de la page.")
}

// --- announcements, maintenance, incidents --------------------------------------

type noticeRow struct {
	status.Notice
	Phase      string
	Tone       string
	Open       bool
	Components []string
	End        *time.Time
}

type noticesData struct {
	Open, Closed []noticeRow
}

func (b *statusBoard) row(n status.Notice, now time.Time) noticeRow {
	p := n.Phase(now)
	l := phaseLabels[p]
	row := noticeRow{Notice: n, Phase: l[0], Tone: l[1], Open: p == status.Active || p == status.Scheduled, End: n.End()}
	for _, c := range b.Components {
		if slices.Contains(n.Components, c.ID) {
			row.Components = append(row.Components, c.Name)
		}
	}
	return row
}

func (s *Server) notices(w http.ResponseWriter, r *http.Request) {
	_, snap, _ := s.loadInventory(r.Context())
	b, err := s.board(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var d noticesData
	for _, n := range b.Notices {
		if row := b.row(n, s.Now()); row.Open {
			d.Open = append(d.Open, row)
		} else if len(d.Closed) < statusMaxShown {
			d.Closed = append(d.Closed, row)
		}
	}
	s.render(w, r, http.StatusOK, "notices", view{Title: "Annonces et incidents", Nav: "notices", Snapshot: snap, Data: d})
}

type noticeFormData struct {
	Notice       status.Notice
	Starts, Ends string
	Components   []status.Component
	Machines     []option // the notice is about
	Others       []option // machines that can be added
	Stages       [][2]string
	Alert        bool // tell the team's channels (incident)
	Alerts       bool // a channel listens
	Error        string
}

func stageOptions(stages []status.Stage) [][2]string {
	out := make([][2]string, len(stages))
	for i, st := range stages {
		out[i] = [2]string{string(st), stageLabels[st]}
	}
	return out
}

const formTime = "2006-01-02T15:04" // <input type="datetime-local">

func (s *Server) showNoticeForm(w http.ResponseWriter, r *http.Request, code int, d noticeFormData) {
	inv, snap, _ := s.loadInventory(r.Context())
	if d.Notice.Kind != status.KindAnnouncement {
		d.Others = s.otherMachines(r, inv, d.Machines)
	}
	b, err := s.board(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Components = b.Components
	d.Stages = stageOptions(status.Stages[:3]) // not born resolved
	d.Alerts = s.Alerts.Listening(alert.KindIncident)
	title := map[status.Kind]string{status.KindAnnouncement: "Nouvelle annonce", status.KindMaintenance: "Planifier une maintenance", status.KindIncident: "Déclarer un incident"}[d.Notice.Kind]
	s.render(w, r, code, "notice_form", view{Title: title, Nav: "notices", Snapshot: snap, Crumbs: []crumb{{"Annonces et incidents", "/infra/annonces"}}, Data: d})
}

func (s *Server) noticeForm(w http.ResponseWriter, r *http.Request) {
	k := status.Kind(firstNonEmpty(r.URL.Query().Get("kind"), string(status.KindAnnouncement)))
	if _, ok := kindLabels[k]; !ok {
		s.notFound(w, r)
		return
	}
	d := noticeFormData{Notice: status.Notice{Kind: k, Impact: status.Degraded, Stage: status.Investigating}, Alert: true}
	if q := r.URL.Query(); k == status.KindIncident { // from a measured outage
		d.Notice.Components = q["component"]
		if status.State(q.Get("impact")) == status.Down {
			d.Notice.Impact = status.Down
		}
		if t, err := s.parseFormTime("Début", q.Get("starts")); err == nil && !t.IsZero() {
			d.Starts = q.Get("starts")
		}
	}
	if refs := r.URL.Query()["machine"]; len(refs) > 0 && k != status.KindAnnouncement {
		b, err := s.board(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		// Not the inventory of the board: it has none without a component.
		inv, _, err := s.loadInventory(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if d.Machines = s.noticeMachines(r, inv, refs); len(d.Machines) > 0 {
			d.Notice.Components = componentsOf(inv, b.Components, d.Machines)
		}
	}
	s.showNoticeForm(w, r, http.StatusOK, d)
}

// parseFormTime reads a local time; the zero time when empty.
func (s *Server) parseFormTime(label, v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	t, err := time.ParseInLocation(formTime, v, s.Loc)
	if err != nil {
		return t, fmt.Errorf("%s : date et heure invalides", label)
	}
	return t.UTC(), nil
}

func (s *Server) noticeCreate(w http.ResponseWriter, r *http.Request) {
	st, ok := s.statusStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	now := s.Now().UTC().Truncate(time.Millisecond)
	n := status.Notice{ID: status.NewID(), Kind: status.Kind(r.PostFormValue("kind")), Title: formText(r, "title"), Body: formText(r, "body"),
		Public: r.PostFormValue("public") == "1", Banner: r.PostFormValue("banner") == "1", CreatedAt: now, CreatedBy: viewerOf(r).Name()}
	if _, ok := kindLabels[n.Kind]; !ok {
		http.Error(w, "type inconnu", http.StatusBadRequest)
		return
	}
	d := noticeFormData{Starts: r.PostFormValue("starts"), Ends: r.PostFormValue("ends"), Alert: r.PostFormValue("alert") == "1"}
	if n.Kind != status.KindAnnouncement {
		n.Components = r.PostForm["component"]
	}
	if n.Kind == status.KindIncident {
		n.Impact, n.Stage = status.State(r.PostFormValue("impact")), status.Stage(r.PostFormValue("stage"))
	}
	starts, serr := s.parseFormTime("Début", d.Starts)
	ends, eerr := s.parseFormTime("Fin", d.Ends)
	n.StartsAt = starts
	if starts.IsZero() {
		n.StartsAt = now
		if n.Kind == status.KindMaintenance {
			serr = errors.New("Début : à remplir")
		}
	}
	if !ends.IsZero() && n.Kind != status.KindIncident {
		n.EndsAt = &ends
	}
	components, err := st.StatusComponents(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if n.Kind != status.KindAnnouncement {
		d.Machines = s.noticeMachines(r, inv, r.PostForm["machine"])
		for _, m := range d.Machines {
			n.Machines = append(n.Machines, m.Value)
		}
		// What a component measures is concerned too.
		for _, ref := range componentMachines(inv, components, n.Components) {
			if !slices.Contains(n.Machines, ref) {
				n.Machines = append(n.Machines, ref)
			}
		}
	}
	bad := firstError(serr, eerr, n.Validate(components, now))
	if bad == nil && n.Public {
		bad = leakError(inv, n.Title, n.Body)
	}
	if bad != nil {
		d.Notice, d.Error = n, bad.Error()
		s.showNoticeForm(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, n.CreatedBy, "notice.create", "notice:"+n.ID, fmt.Sprintf("kind=%s public=%t title=%s", n.Kind, n.Public, n.Title), func() error {
		return st.InsertNotice(ctx, n)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	s.forgetBoard()
	if n.Kind == status.KindIncident && d.Alert {
		s.alertIncident(ctx, n, n.Body, false)
	}
	s.notify(r, &flash{Tone: "ok", Title: kindLabels[n.Kind] + " « " + n.Title + " » : c'est enregistré."})
	http.Redirect(w, r, "/infra/annonces/"+n.ID, http.StatusSeeOther)
}

type noticeData struct {
	Row    noticeRow
	About  []option // machines, for an account that may see them
	Stages [][2]string
	Alerts bool          // a channel listens to incidents
	File   *incidentView // incidents only
	Body   string        // refused text, to correct
	Error  string
}

func (s *Server) notice(w http.ResponseWriter, r *http.Request) {
	s.showNotice(w, r, http.StatusOK, "", "", func(d *noticeData) {
		if d.File != nil {
			d.File.propose(s.reviewDraft(r), true)
		}
	})
}

func (s *Server) showNotice(w http.ResponseWriter, r *http.Request, code int, body, problem string, edits ...func(*noticeData)) {
	inv, snap, _ := s.loadInventory(r.Context())
	b, err := s.board(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	i := slices.IndexFunc(b.Notices, func(n status.Notice) bool { return n.ID == r.PathValue("id") })
	if i < 0 {
		s.notFound(w, r)
		return
	}
	d := noticeData{Row: b.row(b.Notices[i], s.Now()), About: s.noticeMachines(r, inv, b.Notices[i].Machines), Stages: stageOptions(status.Stages), Body: body, Error: problem}
	page := view{Title: d.Row.Title, Nav: "notices", Snapshot: snap, Crumbs: []crumb{{"Annonces et incidents", "/infra/annonces"}}}
	if d.Row.Kind == status.KindIncident {
		if d.File, err = s.incidentView(r, b, b.Notices[i]); err != nil {
			s.fail(w, r, err)
			return
		}
		d.Alerts = s.Alerts.Listening(alert.KindIncident)
		page.Nav, page.Crumbs = "incidents", []crumb{{"Centre d'incidents", incidentsPath}}
	}
	for _, edit := range edits {
		edit(&d)
	}
	page.Data = d
	s.render(w, r, code, "notice", page)
}

func (s *Server) noticeUpdate(w http.ResponseWriter, r *http.Request) {
	st, ok := s.statusStore()
	if !ok {
		s.fail(w, r, errNoStatusStore)
		return
	}
	all, err := st.Notices(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	i := slices.IndexFunc(all, func(n status.Notice) bool { return n.ID == r.PathValue("id") })
	if i < 0 {
		s.notFound(w, r)
		return
	}
	n := all[i]
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u := status.Update{At: s.Now().UTC().Truncate(time.Millisecond), By: viewerOf(r).Name(), Stage: status.Stage(r.PostFormValue("stage")), Body: formText(r, "body")}
	var ends *time.Time
	t, bad := s.parseFormTime("Nouvelle fin", r.PostFormValue("ends"))
	if !t.IsZero() {
		ends = &t
	}
	change, ferr := n.Follow(u, ends, r.PostFormValue("close") == "1")
	bad = firstError(bad, ferr)
	if bad == nil && n.Public {
		bad = leakError(inv, u.Body)
	}
	if bad != nil {
		s.showNotice(w, r, http.StatusUnprocessableEntity, u.Body, bad.Error())
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err = s.audited(ctx, u.By, "notice.update", "notice:"+n.ID, fmt.Sprintf("stage=%s closed=%t", change.Update.Stage, change.ClosedAt != nil), func() error {
		return st.ChangeNotice(ctx, n.ID, change)
	})
	s.forgetBoard()
	if errors.Is(err, status.ErrClosed) {
		s.showNotice(w, r, http.StatusConflict, u.Body, err.Error())
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if n.Kind == status.KindIncident && r.PostFormValue("alert") == "1" {
		s.alertIncident(ctx, n, stageLabels[u.Stage]+" : "+u.Body, change.ClosedAt != nil)
	}
	s.notify(r, &flash{Tone: "ok", Title: "Suivi enregistré."})
	http.Redirect(w, r, "/infra/annonces/"+n.ID, http.StatusSeeOther)
}

// --- API -------------------------------------------------------------------

type statusPageOut struct {
	Title      string               `json:"title"`
	Public     bool                 `json:"public"`
	State      status.State         `json:"state"`
	Components []statusComponentOut `json:"components"`
	// Availability is that of the public components together.
	Availability []spanOut `json:"availability,omitempty"`
}

type statusComponentOut struct {
	status.Component
	State  status.State `json:"state"`
	Uptime *float64     `json:"uptime_90d,omitempty"` // percent; absent when nothing was measured
}

type noticeOut struct {
	status.Notice
	Phase status.Phase `json:"phase"`
}

func (s *Server) apiBoard(w http.ResponseWriter, r *http.Request) (*statusBoard, bool) {
	b, err := s.board(r.Context())
	if err != nil {
		s.Logf("api: statut: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "page de statut indisponible")
		return nil, false
	}
	return b, true
}

func (s *Server) apiStatusPage(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	b, ok := s.apiBoard(w, r)
	if !ok {
		return
	}
	out := statusPageOut{Title: b.Page.Title, Public: b.Page.Public, Components: []statusComponentOut{}, Availability: spansOut(b.Availability)}
	var states []status.State
	for _, c := range b.Components {
		row := statusComponentOut{Component: c, State: b.States[c.ID]}
		if v, ok := status.Uptime(b.Days[c.ID]); ok {
			row.Uptime = &v
		}
		states = append(states, row.State)
		out.Components = append(out.Components, row)
	}
	out.State = status.Overall(states)
	writeAPI(w, r, http.StatusOK, out)
}

func (s *Server) apiNotices(w http.ResponseWriter, r *http.Request, c *apiCall) {
	kind, phase := status.Kind(r.URL.Query().Get("kind")), status.Phase(r.URL.Query().Get("phase"))
	b, ok := s.apiBoard(w, r)
	if !ok {
		return
	}
	var out []noticeOut
	for _, n := range b.Notices {
		p := n.Phase(s.Now())
		if (kind == "" || n.Kind == kind) && (phase == "" || p == phase) {
			if !c.token.Has(store.ScopeInfra) {
				n.Machines = nil
			}
			out = append(out, noticeOut{n, p})
		}
	}
	pageOf(w, r, out)
}
