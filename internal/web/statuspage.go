package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

// The status page: /statut, outside the console. It is private until an
// operator publishes it. Its template only receives publicPage, built from
// what operators marked public: no target, identifier, author or source
// error can reach it.

const (
	statusDays      = 90 // bars and uptime
	statusHistory   = 90 * 24 * time.Hour
	statusYear      = 366 * 24 * time.Hour // on demand
	statusCacheTTL  = 15 * time.Second     // a crowd of visitors costs one read
	statusTick      = time.Minute
	statusMaxShown  = 50
	statusYearShown = 500
	statusRefreshed = 60 // seconds, page reload without script
)

// statusState is the part of Server used by the status page.
type statusState struct {
	mu     sync.Mutex
	cached *statusBoard
	until  time.Time
	pages  map[string]*template.Template // by language
	watch  outageWatch
	// loads of the machines, for the components listed in loadsOf
	loads      []publicLoad
	loadsUntil time.Time
	loadsOf    string
}

// statusBoard is everything about the status page at one moment.
type statusBoard struct {
	Page       status.Page
	Components []status.Component // in use, in page order
	States     map[string]status.State
	Days       map[string][]status.Day
	Notices    []status.Notice
	Inventory  *core.Inventory // nil when none
	At         time.Time

	// Of public components only (see readFigures).
	Availability []status.Span
	Outages      []status.Outage // newest first, over a year
	Promises     []publicPromise
	Figures      []publicFigure
	Loads        []publicLoad
}

func (s *Server) statusStore() (status.Store, bool) {
	st, ok := s.Store.(status.Store)
	return st, ok
}

var errNoStatusStore = errors.New("le stockage configuré ne gère pas la page de statut")

// statusMaxAge is how old an inventory may be before states are unknown.
func (s *Server) statusMaxAge() time.Duration {
	if every := s.refreshEvery(); every > 0 {
		return max(3*every, 10*time.Minute)
	}
	return time.Hour
}

// board reads the status page, at most once per statusCacheTTL. When the
// store fails, the last board is served rather than an error.
func (s *Server) board(ctx context.Context) (*statusBoard, error) {
	s.status.mu.Lock()
	defer s.status.mu.Unlock()
	now := s.Now()
	if s.status.cached != nil && now.Before(s.status.until) {
		return s.status.cached, nil
	}
	// One visitor leaving must not fail the read for the others.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	b, err := s.readBoard(ctx, now)
	if err != nil {
		if s.status.cached == nil {
			return nil, err
		}
		s.Logf("web: statut : %v", err)
		b = s.status.cached
	}
	s.status.cached, s.status.until = b, now.Add(statusCacheTTL)
	return b, nil
}

func (s *Server) forgetBoard() {
	s.status.mu.Lock()
	defer s.status.mu.Unlock()
	s.status.cached = nil
}

func (s *Server) readBoard(ctx context.Context, now time.Time) (*statusBoard, error) {
	st, ok := s.statusStore()
	if !ok {
		return nil, errNoStatusStore
	}
	b := &statusBoard{At: now, Days: map[string][]status.Day{}}
	var err error
	if b.Page, err = st.StatusPage(ctx); err != nil {
		return nil, err
	}
	if b.Components, b.Notices, b.Inventory, err = s.statusInputs(ctx, st); err != nil {
		return nil, err
	}
	since := now.AddDate(0, 0, -statusDays-1)
	periods, err := st.Periods(ctx, status.Windows[len(status.Windows)-1].Start(now))
	if err != nil {
		return nil, err
	}
	b.States = status.Evaluate(b.Components, b.Notices, b.Inventory, s.checkStates(), now, s.statusMaxAge())
	recent := slices.DeleteFunc(slices.Clone(periods), func(p status.Period) bool { return !p.To.After(since) })
	for _, c := range b.Components {
		b.Days[c.ID] = status.Days(recent, c.ID, statusDays, now, s.Loc)
	}
	if err := s.readFigures(ctx, st, b, periods); err != nil {
		s.Logf("web: statut : chiffres : %v", err) // the states matter more
	}
	return b, nil
}

// statusInputs reads what states depend on. The inventory is only read
// when a component is measured.
func (s *Server) statusInputs(ctx context.Context, st status.Store) ([]status.Component, []status.Notice, *core.Inventory, error) {
	components, err := componentsInUse(ctx, st)
	if err != nil {
		return nil, nil, nil, err
	}
	notices, err := st.Notices(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	var inv *core.Inventory
	if slices.ContainsFunc(components, func(c status.Component) bool { return c.Target != status.TargetManual }) {
		inv, err = s.Store.LatestInventory(ctx)
		if errors.Is(err, store.ErrNotFound) {
			inv, err = nil, nil
		}
	}
	return components, notices, inv, err
}

// WatchStatus records the state of the components every minute until ctx
// ends. It only reads the saved inventory, never the sources.
func (s *Server) WatchStatus(ctx context.Context) {
	if _, ok := s.statusStore(); !ok {
		return
	}
	t := time.NewTicker(statusTick)
	defer t.Stop()
	for {
		s.measureStatus(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// measureStatus records one measure. A panic in it does not stop Cairn.
func (s *Server) measureStatus(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			s.Logf("statut : erreur interne : %v\n%s", v, debug.Stack())
		}
	}()
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := s.recordStatus(c); err != nil && ctx.Err() == nil {
		s.Logf("statut : mesure non enregistrée : %v", err)
	}
}

func (s *Server) recordStatus(ctx context.Context) error {
	st, ok := s.statusStore()
	if !ok {
		return errNoStatusStore
	}
	components, notices, inv, err := s.statusInputs(ctx, st)
	if err != nil {
		return err
	}
	now := s.Now()
	if err := status.Record(ctx, st, status.Evaluate(components, notices, inv, s.checkStates(), now, s.statusMaxAge()), now); err != nil {
		return err
	}
	return s.watchOutages(ctx, st, components, notices, now)
}

// --- what visitors see -----------------------------------------------------

type publicPage struct {
	Title, Intro string
	Private      bool // seen by an account, before publication
	Manage       bool // the reader may open its settings
	Overall      status.State
	Banners      []publicNotice
	Current      []publicNotice // incidents and maintenance in progress
	Planned      []publicNotice
	News         []publicNotice
	History      []publicNotice
	Outages      []publicOutage // measured, unlike History
	Older        bool           // History and Outages go back a year
	Detail       bool           // each service has its own bars
	Grouped      bool           // a group has several services: Detail changes something
	Groups       []publicGroup
	Site, Host   string // the hoster's own site
	Availability []publicSpan
	Timed        bool // a response time is known
	Promises     []publicPromise
	Figures      []publicFigure
	Loads        []publicLoad
	At           time.Time
	Reload       int
}

type publicGroup struct {
	Name       string
	Components []publicComponent
	State      status.State
	Uptime     string // of all its services
	Bars       []dayBar
}

// publicOutage is an outage Cairn measured. Cause is the title of a public
// incident of the same moment, when there is one.
type publicOutage struct {
	From       time.Time
	Lasted     time.Duration
	Ongoing    bool
	Components []string
	Cause      string
}

type publicComponent struct {
	Name   string
	State  status.State
	Uptime string // "" when nothing was measured
	Bars   []dayBar
}

type dayBar struct {
	X          int
	Tone       string
	Date       time.Time
	Text, Span string
	// Y and H place the coloured part over a day that went well: the longer
	// it lasted, the taller. 0: the whole bar has one colour.
	Y, H int
	Who  []string // in a group, the services concerned
}

type publicNotice struct {
	Kind       status.Kind
	Title      string
	Body       string
	Impact     status.State
	Stage      status.Stage
	Components []string
	From       time.Time
	To         *time.Time
	Lasted     time.Duration  // once over
	Updates    []publicUpdate // newest first
}

type publicUpdate struct {
	At    time.Time
	Stage status.Stage
	Body  string
}

// public keeps only what was marked public. older goes back a year in the
// past notices and outages, detail gives its own bars to each service.
func (b *statusBoard) public(older, detail bool) publicPage {
	p := publicPage{Title: b.Page.Title, Intro: b.Page.Intro, Private: !b.Page.Public, At: b.At, Reload: statusRefreshed,
		Site: b.Page.Site, Promises: b.Promises, Figures: b.Figures, Loads: b.Loads, Older: older, Detail: detail}
	if u, err := url.Parse(b.Page.Site); err == nil {
		p.Host = strings.TrimPrefix(u.Host, "www.")
	}
	if slices.ContainsFunc(b.Availability, func(x status.Span) bool { return x.Measured > 0 }) {
		p.Availability, p.Timed = spanRows(b.Availability)
	}
	back, most := statusHistory, statusMaxShown
	if older {
		back, most = statusYear, statusYearShown
	}
	names := map[string]string{}
	members := map[string][]status.Component{} // by group
	var states []status.State
	for _, c := range b.Components {
		if !c.Public {
			continue
		}
		names[c.ID] = c.Name
		states = append(states, b.States[c.ID])
		pc := publicComponent{Name: c.Name, State: b.States[c.ID], Uptime: uptimeLabel(b.Days[c.ID]), Bars: dayBars(b.Days[c.ID])}
		i := slices.IndexFunc(p.Groups, func(g publicGroup) bool { return g.Name == c.Group })
		if i < 0 {
			i = len(p.Groups)
			p.Groups = append(p.Groups, publicGroup{Name: c.Group})
		}
		p.Groups[i].Components = append(p.Groups[i].Components, pc)
		members[c.Group] = append(members[c.Group], c)
	}
	for i := range p.Groups {
		g := &p.Groups[i]
		var of []status.State
		for _, c := range g.Components {
			of = append(of, c.State)
		}
		g.State = status.Overall(of)
		g.Uptime, g.Bars = b.groupDays(members[g.Name])
		p.Grouped = p.Grouped || g.Name != "" && len(g.Components) > 1
	}
	for _, n := range b.Notices {
		if !n.Public {
			continue
		}
		pn := publicNotice{Kind: n.Kind, Title: n.Title, Body: n.Body, Impact: n.Impact, Stage: n.Stage, From: n.StartsAt, To: n.End()}
		for _, id := range n.Components {
			if name, ok := names[id]; ok {
				pn.Components = append(pn.Components, name)
			}
		}
		for _, u := range slices.Backward(n.Updates) {
			pn.Updates = append(pn.Updates, publicUpdate{At: u.At, Stage: u.Stage, Body: u.Body})
		}
		switch phase := n.Phase(b.At); {
		case phase == status.Active && n.Kind == status.KindAnnouncement && n.Banner:
			p.Banners = append(p.Banners, pn)
		case phase == status.Active && n.Kind == status.KindAnnouncement:
			p.News = append(p.News, pn)
		case phase == status.Active:
			p.Current = append(p.Current, pn)
			if n.Kind == status.KindIncident {
				states = append(states, n.Impact)
			}
		case phase == status.Scheduled && n.Kind == status.KindMaintenance:
			p.Planned = append(p.Planned, pn)
		case phase == status.Finished && n.Kind != status.KindAnnouncement && b.At.Sub(*pn.To) < back && len(p.History) < most:
			pn.Lasted = pn.To.Sub(pn.From)
			p.History = append(p.History, pn)
		}
	}
	slices.Reverse(p.Planned) // the next one first
	for _, o := range b.Outages {
		if b.At.Sub(o.To) >= back || len(p.Outages) == most {
			break
		}
		po := publicOutage{From: o.From, Lasted: o.To.Sub(o.From), Ongoing: o.Ongoing}
		for _, id := range o.Components {
			po.Components = append(po.Components, names[id])
		}
		po.Cause = b.causeOf(o)
		p.Outages = append(p.Outages, po)
	}
	p.Overall = status.Overall(states)
	return p
}

// causeOf finds the public incident declared on a service of the outage
// while it lasted.
func (b *statusBoard) causeOf(o status.Outage) string {
	for _, n := range b.Notices {
		if !n.Public || n.Kind != status.KindIncident || n.StartsAt.After(o.To) {
			continue
		}
		if end := n.End(); end != nil && end.Before(o.From) {
			continue
		}
		if slices.ContainsFunc(n.Components, func(id string) bool { return slices.Contains(o.Components, id) }) {
			return n.Title
		}
	}
	return ""
}

// groupDays sums up several services. A day shows the worst of them.
func (b *statusBoard) groupDays(list []status.Component) (string, []dayBar) {
	sum, worst := make([]status.Day, statusDays), make([]status.Day, statusDays)
	who := make([][]string, statusDays)
	for i := range sum {
		for _, c := range list {
			days := b.Days[c.ID]
			if i >= len(days) {
				continue
			}
			d := days[i]
			sum[i].Date, worst[i].Date = d.Date, d.Date
			sum[i].Up += d.Up
			sum[i].Down += d.Down
			worst[i].Up = max(worst[i].Up, d.Up)
			worst[i].Down = max(worst[i].Down, d.Down)
			worst[i].Degraded = max(worst[i].Degraded, d.Degraded)
			worst[i].Maintenance = max(worst[i].Maintenance, d.Maintenance)
		}
		for _, c := range list { // those that explain the colour
			if days := b.Days[c.ID]; i < len(days) && (days[i].Down > 0 || worst[i].Down == 0 && days[i].Degraded > 0) {
				who[i] = append(who[i], c.Name)
			}
		}
	}
	bars := dayBars(worst)
	for i := range bars {
		bars[i].Who = who[i]
	}
	return uptimeLabel(sum), bars
}

// barHeight is that of the coloured part of a day, out of 28.
func barHeight(d time.Duration) int {
	switch {
	case d < 10*time.Minute:
		return 9
	case d < time.Hour:
		return 14
	case d < 4*time.Hour:
		return 20
	}
	return 28
}

func uptimeLabel(days []status.Day) string {
	v, ok := status.Uptime(days)
	if !ok {
		return ""
	}
	return strings.Replace(strconv.FormatFloat(v, 'f', 2, 64), ".", ",", 1) + " %"
}

func dayBars(days []status.Day) []dayBar {
	out := make([]dayBar, len(days))
	for i, d := range days {
		bar := dayBar{X: i * 4, Tone: "none", Date: d.Date, Text: "non mesuré"}
		switch {
		case d.Measured() == 0 && d.Maintenance > 0:
			bar.Tone, bar.Text = "maintenance", "maintenance"
		case d.Measured() == 0:
		case d.Down > 0:
			bar.Tone, bar.Text, bar.Span = "down", "panne", humanDuration(d.Down)
			bar.H = barHeight(d.Down)
		case d.Degraded > 0:
			bar.Tone, bar.Text, bar.Span = "degraded", "perturbé", humanDuration(d.Degraded)
			bar.H = barHeight(d.Degraded)
		default:
			bar.Tone, bar.Text = "up", "aucune panne"
		}
		bar.Y = 28 - bar.H
		out[i] = bar
	}
	return out
}

var stateLabels = map[status.State]string{
	status.Operational: "Opérationnel",
	status.Degraded:    "Perturbé",
	status.Down:        "En panne",
	status.Maintenance: "En maintenance",
	status.Unknown:     "Non mesuré",
}

var stateTones = map[status.State]string{
	status.Operational: "ok",
	status.Degraded:    "warn",
	status.Down:        "bad",
	status.Maintenance: "info",
	status.Unknown:     "muted",
}

var overallLabels = map[status.State]string{
	status.Operational: "Tout fonctionne",
	status.Degraded:    "Service perturbé",
	status.Down:        "Panne en cours",
	status.Maintenance: "Maintenance en cours",
	status.Unknown:     "Certains états ne sont pas mesurés en ce moment",
}

var overallIcons = map[status.State]string{
	status.Operational: "check",
	status.Degraded:    "alert",
	status.Down:        "alert",
	status.Maintenance: "sliders",
	status.Unknown:     "clock",
}

var stageLabels = map[status.Stage]string{
	status.Investigating: "En cours d'analyse",
	status.Identified:    "Cause identifiée",
	status.Monitoring:    "Sous surveillance",
	status.Resolved:      "Résolu",
}

var kindLabels = map[status.Kind]string{
	status.KindAnnouncement: "Annonce",
	status.KindMaintenance:  "Maintenance",
	status.KindIncident:     "Incident",
}

var phaseLabels = map[status.Phase][2]string{ // label, tone
	status.Scheduled: {"Prévu", "info"},
	status.Active:    {"En cours", "warn"},
	status.Finished:  {"Terminé", "muted"},
	status.Cancelled: {"Annulé", "muted"},
}

// statusHandler answers /statut when the page is public. Otherwise the
// request goes on to the console, which asks for an account.
func (s *Server) statusHandler(next http.Handler) (http.Handler, error) {
	s.status.pages = map[string]*template.Template{}
	for _, lang := range languages {
		t := template.New("status.html").Funcs(s.funcsFor(lang))
		for _, file := range []string{"public/status.html", "templates/inc_lang.html"} {
			raw, err := fs.ReadFile(assets, "assets/"+file)
			if err != nil {
				return nil, err
			}
			src := translatedTemplate(string(raw), lang)
			if _, err := t.Parse(src); err != nil {
				return nil, fmt.Errorf("template %s (%s): %w", file, lang, err)
			}
		}
		s.status.pages[lang] = t
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/statut" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			if _, ok := s.statusStore(); ok {
				b, err := s.board(r.Context())
				if err != nil {
					s.Logf("web: statut : %v", err)
					http.Error(w, "page de statut indisponible, réessaie dans un instant", http.StatusServiceUnavailable)
					return
				}
				if b.Page.Public {
					s.renderStatus(w, r, b)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	}), nil
}

// statusPreview is /statut for accounts while the page is private.
func (s *Server) statusPreview(w http.ResponseWriter, r *http.Request) {
	b, err := s.board(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderStatus(w, r, b)
}

func (s *Server) renderStatus(w http.ResponseWriter, r *http.Request, b *statusBoard) {
	var buf bytes.Buffer
	page := b.public(r.URL.Query().Get("historique") == "annee", r.URL.Query().Get("services") == "detail")
	page.Manage = viewerOf(r).CanRead(store.PermStatus)
	if err := s.status.pages[s.langOf(r)].Execute(&buf, page); err != nil {
		s.Logf("web: render status: %v", err)
		http.Error(w, "erreur interne", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodHead {
		w.Write(buf.Bytes())
	}
}

// consoleBanners are the notices shown on top of every console page.
func (s *Server) consoleBanners() []status.Notice {
	if _, ok := s.statusStore(); !ok {
		return nil
	}
	b, err := s.board(context.Background())
	if err != nil {
		s.Logf("web: bandeaux : %v", err)
		return nil
	}
	var out []status.Notice
	for _, n := range b.Notices {
		p := n.Phase(s.Now())
		if n.Banner && (p == status.Active || p == status.Scheduled && n.Kind == status.KindMaintenance) {
			out = append(out, n)
		}
	}
	return out
}
