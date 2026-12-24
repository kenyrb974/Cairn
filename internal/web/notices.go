package web

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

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
	Watching   bool // an inventory recent enough to measure
	MaxAge     string
	PageError  string
}

type componentFormData struct {
	Component status.Component
	Targets   []targetOption
	Error     string
}

type targetOption struct {
	Value, Label string
}

// targetOptions lists what can be measured in the inventory.
func targetOptions(inv *core.Inventory) []targetOption {
	out := []targetOption{{status.TargetManual, "Aucune : l'état suit les incidents déclarés"}}
	if inv == nil {
		return out
	}
	for _, x := range inv.Sources {
		if x.Kind == core.KindPanel || x.Kind == core.KindBilling || x.Kind == core.KindHypervisor {
			out = append(out, targetOption{"source:" + x.Name, kindLabel(x.Kind) + " " + x.Name + " (" + systemLabel(x.System) + ") : l'API répond"})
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
		out = append(out, targetOption{"node:" + n.Ref.String(), label})
	}
	for _, t := range inv.Tunnels {
		out = append(out, targetOption{"tunnel:" + t.Ref.String(), "Tunnel " + t.Name + " : connecté"})
	}
	for _, v := range inv.VMs {
		if !v.Template {
			out = append(out, targetOption{"vm:" + v.Ref.String(), "VM " + firstNonEmpty(v.Name, v.Ref.ID) + " : en marche"})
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
	targets := targetOptions(inv)
	for _, c := range b.Components {
		label := c.Target + " (absent de l'inventaire)"
		if i := slices.IndexFunc(targets, func(t targetOption) bool { return t.Value == c.Target }); i >= 0 {
			label = targets[i].Label
		}
		d.Components = append(d.Components, componentRow{Component: c, State: b.States[c.ID], Target: label, Uptime: uptimeLabel(b.Days[c.ID])})
	}
	d.Form.Targets = targets
	if d.Form.Error == "" {
		d.Form.Component.Position = (len(b.Components) + 1) * 10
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
	p := status.Page{Title: formText(r, "title"), Intro: formText(r, "intro"), Public: r.PostFormValue("public") == "1"}
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := firstError(p.Validate(), leakError(inv, p.Title, p.Intro)); err != nil {
		s.showStatusAdmin(w, r, http.StatusUnprocessableEntity, statusAdminData{Page: p, PageError: err.Error()})
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, viewerOf(r).Name(), "status.page", "status:page", fmt.Sprintf("public=%t", p.Public), func() error {
		return st.SaveStatusPage(ctx, p)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	s.forgetBoard()
	title := "Page enregistrée. Elle reste privée : il faut un compte pour la voir."
	if p.Public {
		title = "Page enregistrée et publique : tout le monde peut la lire sur /statut."
	}
	s.notify(r, &flash{Tone: "ok", Title: title})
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
	d := componentFormData{Component: c, Targets: targetOptions(inv), Error: problem}
	if !slices.ContainsFunc(d.Targets, func(t targetOption) bool { return t.Value == c.Target }) {
		d.Targets = append(d.Targets, targetOption{c.Target, c.Target + " (absent de l'inventaire)"})
	}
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
	}
	c.Name, c.Group, c.Target, c.Public = formText(r, "name"), formText(r, "group"), formText(r, "target"), r.PostFormValue("public") == "1"
	pos, perr := strconv.Atoi(firstNonEmpty(formText(r, "position"), "0"))
	if perr != nil || pos < 0 || pos > 100000 {
		perr = errors.New("Position : un nombre positif")
	}
	c.Position = pos
	inv, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	bad := firstError(perr, c.Validate())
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
	s.saveComponent(w, r, st, c, act, "Composant « "+c.Name+" » enregistré.")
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
	Stages       [][2]string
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
	_, snap, _ := s.loadInventory(r.Context())
	b, err := s.board(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Components = b.Components
	d.Stages = stageOptions(status.Stages[:3]) // not born resolved
	title := map[status.Kind]string{status.KindAnnouncement: "Nouvelle annonce", status.KindMaintenance: "Planifier une maintenance", status.KindIncident: "Déclarer un incident"}[d.Notice.Kind]
	s.render(w, r, code, "notice_form", view{Title: title, Nav: "notices", Snapshot: snap, Crumbs: []crumb{{"Annonces et incidents", "/infra/annonces"}}, Data: d})
}

func (s *Server) noticeForm(w http.ResponseWriter, r *http.Request) {
	k := status.Kind(firstNonEmpty(r.URL.Query().Get("kind"), string(status.KindAnnouncement)))
	if _, ok := kindLabels[k]; !ok {
		s.notFound(w, r)
		return
	}
	s.showNoticeForm(w, r, http.StatusOK, noticeFormData{Notice: status.Notice{Kind: k, Impact: status.Degraded, Stage: status.Investigating}})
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
	d := noticeFormData{Starts: r.PostFormValue("starts"), Ends: r.PostFormValue("ends")}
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
	s.notify(r, &flash{Tone: "ok", Title: kindLabels[n.Kind] + " « " + n.Title + " » : c'est enregistré."})
	http.Redirect(w, r, "/infra/annonces/"+n.ID, http.StatusSeeOther)
}

type noticeData struct {
	Row    noticeRow
	Stages [][2]string
	Body   string // refused text, to correct
	Error  string
}

func (s *Server) notice(w http.ResponseWriter, r *http.Request) {
	s.showNotice(w, r, http.StatusOK, "", "")
}

func (s *Server) showNotice(w http.ResponseWriter, r *http.Request, code int, body, problem string) {
	_, snap, _ := s.loadInventory(r.Context())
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
	d := noticeData{Row: b.row(b.Notices[i], s.Now()), Stages: stageOptions(status.Stages), Body: body, Error: problem}
	s.render(w, r, code, "notice", view{Title: d.Row.Title, Nav: "notices", Snapshot: snap, Crumbs: []crumb{{"Annonces et incidents", "/infra/annonces"}}, Data: d})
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
	s.notify(r, &flash{Tone: "ok", Title: "Suivi enregistré."})
	http.Redirect(w, r, "/infra/annonces/"+n.ID, http.StatusSeeOther)
}

// --- API -------------------------------------------------------------------

type statusPageOut struct {
	Title      string               `json:"title"`
	Public     bool                 `json:"public"`
	State      status.State         `json:"state"`
	Components []statusComponentOut `json:"components"`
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
	out := statusPageOut{Title: b.Page.Title, Public: b.Page.Public, Components: []statusComponentOut{}}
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

func (s *Server) apiNotices(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	kind, phase := status.Kind(r.URL.Query().Get("kind")), status.Phase(r.URL.Query().Get("phase"))
	b, ok := s.apiBoard(w, r)
	if !ok {
		return
	}
	var out []noticeOut
	for _, n := range b.Notices {
		p := n.Phase(s.Now())
		if (kind == "" || n.Kind == kind) && (phase == "" || p == phase) {
			out = append(out, noticeOut{n, p})
		}
	}
	pageOf(w, r, out)
}
