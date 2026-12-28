package web

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/sla"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

// The SLA pages: what was promised, what was measured, and what cannot be
// told. The count itself is in package sla.

const (
	slaPath   = "/infra/sla"
	slaMonths = 13 // the measures are kept 400 days
	monthForm = "2006-01"
	dayForm   = "2006-01-02"
)

func (s *Server) slaRoutes(mux *http.ServeMux) {
	const p = store.PermSLA
	mux.HandleFunc("GET "+slaPath, s.space(p, s.slaList))
	mux.HandleFunc("GET "+slaPath+"/nouveau", s.writer(p, s.slaForm))
	mux.HandleFunc("POST "+slaPath, s.writer(p, s.slaSave))
	mux.HandleFunc("GET "+slaPath+"/{id}", s.space(p, s.slaDetail))
	mux.HandleFunc("GET "+slaPath+"/{id}/rapport.csv", s.space(p, s.slaCSV))
	mux.HandleFunc("GET "+slaPath+"/{id}/clients.csv", s.space(p, s.slaCustomersCSV))
	mux.HandleFunc("GET "+slaPath+"/{id}/modifier", s.writer(p, s.slaForm))
	mux.HandleFunc("POST "+slaPath+"/{id}/modifier", s.writer(p, s.slaSave))
	mux.HandleFunc("POST "+slaPath+"/{id}/terminer", s.writer(p, s.slaEnd))
	mux.HandleFunc("POST "+slaPath+"/{id}/exclusions", s.writer(p, s.slaExclude))
	mux.HandleFunc("POST "+slaPath+"/{id}/exclusions/{exclusion}/retirer", s.writer(p, s.slaInclude))
}

var errNoSLAStore = errors.New("le stockage configuré ne gère pas les engagements de disponibilité")

var verdictTones = map[sla.Verdict]string{sla.Kept: "ok", sla.Missed: "bad", sla.Incomplete: "warn", sla.Nothing: "muted"}

func verdictLabel(v sla.Verdict, ongoing bool) string {
	switch v {
	case sla.Kept:
		if ongoing {
			return "Tenu à ce jour"
		}
		return "Tenu"
	case sla.Missed:
		return "Non tenu"
	case sla.Incomplete:
		return "Mesure incomplète"
	}
	return "Rien à compter"
}

// slaBook is everything the counts are made of.
type slaBook struct {
	store       sla.Store
	Commitments []sla.Commitment
	Exclusions  []sla.Exclusion
	Components  []status.Component // removed ones too: past months keep them
	Notices     []status.Notice
	Periods     []status.Period
}

func (s *Server) slaBook(ctx context.Context, since time.Time) (*slaBook, error) {
	st, ok := s.statusStore()
	ss, ok2 := s.Store.(sla.Store)
	if !ok || !ok2 {
		return nil, errNoSLAStore
	}
	b := &slaBook{store: ss}
	var err error
	if b.Commitments, err = ss.SLACommitments(ctx); err != nil {
		return nil, err
	}
	if b.Exclusions, err = ss.SLAExclusions(ctx); err != nil {
		return nil, err
	}
	if b.Components, err = st.StatusComponents(ctx); err != nil {
		return nil, err
	}
	if b.Notices, err = st.Notices(ctx); err != nil {
		return nil, err
	}
	if len(b.Commitments) > 0 {
		b.Periods, err = st.Periods(ctx, since)
	}
	return b, err
}

func (b *slaBook) commitment(id string) (sla.Commitment, bool) {
	i := slices.IndexFunc(b.Commitments, func(c sla.Commitment) bool { return c.ID == id })
	if i < 0 {
		return sla.Commitment{}, false
	}
	return b.Commitments[i], true
}

type slaRow struct {
	sla.Result
	Component    status.Component
	Manual       bool   // nothing measures it
	Availability string // "" when nothing was measured
	Worst        string // set when part of the time was not measured
	Coverage     string
	Over         time.Duration // outage time beyond the allowance
}

func percentLabel(v int, ok bool) string {
	if !ok {
		return ""
	}
	return sla.Percent(v)
}

// count computes each component of a commitment over a month.
func (b *slaBook) count(c sla.Commitment, month, now time.Time, loc *time.Location) []slaRow {
	from, to := sla.Month(month, loc)
	var out []slaRow
	for _, comp := range b.Components {
		if !slices.Contains(c.Components, comp.ID) {
			continue
		}
		r := sla.Compute(c, comp, b.Periods, b.Notices, b.Exclusions, from, to, now)
		row := slaRow{Result: r, Component: comp, Manual: comp.Target == status.TargetManual,
			Availability: percentLabel(r.Availability()), Coverage: percentLabel(r.Coverage()), Over: max(0, -r.Left())}
		if r.Unmeasured > 0 {
			row.Worst = percentLabel(r.Worst())
		}
		out = append(out, row)
	}
	slices.SortStableFunc(out, func(a, b slaRow) int { return a.Component.Position - b.Component.Position })
	return out
}

func overall(rows []slaRow) (sla.Verdict, bool) {
	results, ongoing := make([]sla.Result, len(rows)), false
	for i, r := range rows {
		results[i], ongoing = r.Result, ongoing || r.Ongoing
	}
	return sla.Overall(results), ongoing
}

// month reads ?month=2026-12; the current month by default, and never
// before the measures that are kept.
func (s *Server) month(v string) (time.Time, bool) {
	now := s.Now().In(s.Loc)
	current, _ := sla.Month(now, s.Loc)
	if v == "" {
		return current, true
	}
	t, err := time.ParseInLocation(monthForm, v, s.Loc)
	if err != nil || t.After(current) || t.Before(current.AddDate(0, -(slaMonths-1), 0)) {
		return current, false
	}
	return t, true
}

func (s *Server) monthOptions(selected time.Time) []option {
	current, _ := sla.Month(s.Now(), s.Loc)
	var out []option
	for i := range slaMonths {
		m := current.AddDate(0, -i, 0)
		out = append(out, option{Value: m.Format(monthForm), Label: monthLabel(m), Selected: m.Equal(selected)})
	}
	return out
}

// --- list ----------------------------------------------------------------------

type slaCard struct {
	sla.Commitment
	Verdict sla.Verdict
	Ongoing bool
	Rows    []slaRow
}

type slaListData struct {
	Month      string
	Months     []option
	Cards      []slaCard
	Ended      []sla.Commitment // over before this month
	Components bool             // there is something to promise on
}

func (s *Server) slaList(w http.ResponseWriter, r *http.Request) {
	month, ok := s.month(r.URL.Query().Get("month"))
	if !ok {
		http.Redirect(w, r, slaPath, http.StatusSeeOther)
		return
	}
	_, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	b, err := s.slaBook(r.Context(), month)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := slaListData{Month: month.Format(monthForm), Months: s.monthOptions(month),
		Components: slices.ContainsFunc(b.Components, func(c status.Component) bool { return c.RemovedAt == nil })}
	for _, c := range b.Commitments {
		if c.Until != nil && !c.Until.After(month) {
			d.Ended = append(d.Ended, c)
			continue
		}
		card := slaCard{Commitment: c, Rows: b.count(c, month, s.Now(), s.Loc)}
		card.Verdict, card.Ongoing = overall(card.Rows)
		d.Cards = append(d.Cards, card)
	}
	s.render(w, r, http.StatusOK, "sla", view{Title: "Disponibilité promise", Nav: "sla", Snapshot: snap, Data: d})
}

// --- one commitment ---------------------------------------------------------------

type slaSpan struct {
	sla.Span
	Component string
	ID        string // of the component
	Label     string
	Tone      string
	Title     string // of the notice behind it
	Exclude   string // address that fills the exclusion form
}

type slaMonth struct {
	Month   time.Time
	Value   string
	Verdict sla.Verdict
	Ongoing bool
	Rows    []slaRow
}

type slaExclusionRow struct {
	sla.Exclusion
	Names []string // empty: all
}

type slaCustomer struct {
	Name, Email, URL    string
	Service, ServiceURL string
	Component           string
	Row                 slaRow
}

type slaDetailData struct {
	C          sla.Commitment
	Month      string
	Months     []option
	Verdict    sla.Verdict
	Ongoing    bool
	Rows       []slaRow
	Spans      []slaSpan
	Hidden     int // spans not shown
	History    []slaMonth
	Exclusions []slaExclusionRow
	Customers  []slaCustomer
	Uncovered  int // services of the promised products without a measured machine
	SeesInfra  bool
	Form       slaExclusionForm
	Error      string
}

type slaExclusionForm struct {
	Component        string // "" for all
	From, To, Reason string
}

const slaMaxSpans = 100

func spanLabel(sp sla.Span) (label, tone string) {
	switch sp.Class {
	case sla.Down:
		switch {
		case sp.Late:
			return "Maintenance comptée comme une panne", "bad"
		case sp.Declared:
			return "Panne déclarée, non mesurée", "bad"
		}
		return "Panne", "bad"
	case sla.Degraded:
		return "Perturbation, comptée comme disponible", "warn"
	case sla.Maintenance:
		return "Maintenance exclue", "info"
	case sla.Excluded:
		return "Exclu", "info"
	}
	return "Non mesuré", "muted"
}

func (s *Server) slaDetail(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.showSLA(w, r, http.StatusOK, slaExclusionForm{Component: q.Get("composant"), From: q.Get("debut"), To: q.Get("fin")}, "")
}

// slaFor loads the commitment of the path; it answers itself otherwise.
func (s *Server) slaFor(w http.ResponseWriter, r *http.Request, since time.Time) (*slaBook, sla.Commitment, bool) {
	b, err := s.slaBook(r.Context(), since)
	if err != nil {
		s.fail(w, r, err)
		return nil, sla.Commitment{}, false
	}
	c, ok := b.commitment(r.PathValue("id"))
	if !ok {
		s.notFound(w, r)
	}
	return b, c, ok
}

func (s *Server) showSLA(w http.ResponseWriter, r *http.Request, code int, form slaExclusionForm, problem string) {
	month, ok := s.month(r.FormValue("month"))
	if !ok {
		http.Redirect(w, r, slaPath+"/"+url.PathEscape(r.PathValue("id")), http.StatusSeeOther)
		return
	}
	now := s.Now()
	current, _ := sla.Month(now, s.Loc)
	b, c, ok := s.slaFor(w, r, current.AddDate(0, -(slaMonths-1), 0))
	if !ok {
		return
	}
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	d := slaDetailData{C: c, Month: month.Format(monthForm), Months: s.monthOptions(month), Rows: b.count(c, month, now, s.Loc), Form: form, Error: problem, SeesInfra: viewerOf(r).CanRead(store.PermInfra)}
	d.Verdict, d.Ongoing = overall(d.Rows)
	titles := map[string]string{}
	for _, n := range b.Notices {
		titles[n.ID] = n.Title
	}
	for _, row := range d.Rows {
		for _, sp := range row.Spans {
			label, tone := spanLabel(sp)
			x := slaSpan{Span: sp, Component: row.Component.Name, ID: row.Component.ID, Label: label, Tone: tone, Title: titles[sp.Notice]}
			if sp.Class == sla.Down || sp.Class == sla.Unmeasured {
				q := url.Values{"month": {d.Month}, "composant": {x.ID}, "debut": {sp.From.In(s.Loc).Format(formTime)}, "fin": {ceilMinute(sp.To).In(s.Loc).Format(formTime)}}
				x.Exclude = slaPath + "/" + c.ID + "?" + q.Encode() + "#exclusions"
			}
			d.Spans = append(d.Spans, x)
		}
	}
	slices.SortStableFunc(d.Spans, func(a, b slaSpan) int { return b.From.Compare(a.From) })
	if n := len(d.Spans); n > slaMaxSpans {
		d.Hidden = n - slaMaxSpans
		// Keep the longest, in order.
		order := slices.Clone(d.Spans)
		slices.SortStableFunc(order, func(a, b slaSpan) int { return int((b.Length() - a.Length()) / time.Second) })
		least := order[slaMaxSpans-1].Length()
		kept := slices.DeleteFunc(slices.Clone(d.Spans), func(x slaSpan) bool { return x.Length() < least })
		d.Spans = kept[:min(len(kept), slaMaxSpans)]
	}
	for i := range slaMonths {
		m := current.AddDate(0, -i, 0)
		if c.Until != nil && !c.Until.After(m) {
			continue
		}
		if _, end := sla.Month(m, s.Loc); !end.After(c.Since) {
			break
		}
		h := slaMonth{Month: m, Value: m.Format(monthForm), Rows: b.count(c, m, now, s.Loc)}
		h.Verdict, h.Ongoing = overall(h.Rows)
		d.History = append(d.History, h)
	}
	for _, e := range b.Exclusions {
		if e.Commitment != c.ID {
			continue
		}
		row := slaExclusionRow{Exclusion: e}
		for _, comp := range b.Components {
			if slices.Contains(e.Components, comp.ID) {
				row.Names = append(row.Names, comp.Name)
			}
		}
		d.Exclusions = append(d.Exclusions, row)
	}
	slices.Reverse(d.Exclusions)
	if d.SeesInfra {
		d.Customers, d.Uncovered = ix.slaCustomers(c, d.Rows)
	}
	s.render(w, r, code, "sla_detail", view{Title: c.Name, Nav: "sla", Snapshot: snap, Crumbs: []crumb{{"Disponibilité promise", slaPath + "?month=" + d.Month}}, Data: d})
}

// ceilMinute: forms have no seconds, and an exclusion must cover the end.
func ceilMinute(t time.Time) time.Time {
	if c := t.Truncate(time.Minute); !c.Equal(t) {
		return c.Add(time.Minute)
	}
	return t
}

// slaCustomers lists the active services the commitment was made for, with
// the result of the component that measures their machine. It follows the
// current inventory: where a service ran last month is not known here.
func (ix *index) slaCustomers(c sla.Commitment, rows []slaRow) (out []slaCustomer, uncovered int) {
	promised := func(sv core.Service) bool {
		return sv.Status == core.StatusActive && (len(c.Products) == 0 || slices.Contains(c.Products, sv.Product))
	}
	seen := map[string]bool{}
	for _, row := range rows {
		nodes, ok := ix.machinesOf(row.Component.Target)
		if !ok {
			continue
		}
		for _, hit := range ix.hitBy(nodes) {
			if hit.Service == nil || !promised(*hit.Service) {
				continue
			}
			seen[hit.Service.Ref.String()] = true
			out = append(out, slaCustomer{Name: firstNonEmpty(hit.Name, hit.Email), Email: hit.Email, URL: hit.URL,
				Service: firstNonEmpty(hit.Service.Name, hit.Service.Product, hit.Service.Ref.ID), ServiceURL: hit.ServiceURL, Component: row.Component.Name, Row: row})
		}
	}
	slices.SortStableFunc(out, func(a, b slaCustomer) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	for _, sv := range ix.inv.Services {
		if promised(sv) && !seen[sv.Ref.String()] {
			uncovered++
		}
	}
	return out, uncovered
}

// --- exports ----------------------------------------------------------------------

func seconds(d time.Duration) string { return strconv.Itoa(int(d.Seconds())) }

func (s *Server) slaExport(w http.ResponseWriter, r *http.Request) (*slaBook, sla.Commitment, time.Time, []slaRow, bool) {
	month, ok := s.month(r.URL.Query().Get("month"))
	if !ok {
		http.Error(w, "mois inconnu", http.StatusBadRequest)
		return nil, sla.Commitment{}, month, nil, false
	}
	b, c, ok := s.slaFor(w, r, month)
	if !ok {
		return nil, c, month, nil, false
	}
	return b, c, month, b.count(c, month, s.Now(), s.Loc), true
}

func (s *Server) writeCSV(w http.ResponseWriter, r *http.Request, name string, lines [][]string) {
	csvHeaders(w, name)
	if r.Method == http.MethodHead {
		return
	}
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	for _, line := range lines {
		for i, v := range line {
			line[i] = csvCell(v)
		}
		cw.Write(line)
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		s.Logf("web: csv: %v", err)
	}
}

func (s *Server) slaCSV(w http.ResponseWriter, r *http.Request) {
	_, c, month, rows, ok := s.slaExport(w, r)
	if !ok {
		return
	}
	lines := [][]string{{"mois", "engagement", "composant", "promis", "mesure", "au_pire", "resultat", "panne_s", "permis_s", "non_mesure_s", "maintenance_exclue_s", "exclu_s"}}
	for _, x := range rows {
		lines = append(lines, []string{month.Format(monthForm), c.Name, x.Component.Name, sla.Percent(c.Target), x.Availability, firstNonEmpty(x.Worst, x.Availability), verdictLabel(x.Verdict, x.Ongoing),
			seconds(x.Down), seconds(x.Allowed), seconds(x.Unmeasured), seconds(x.Maintenance), seconds(x.Excluded)})
	}
	s.writeCSV(w, r, "cairn-sla-"+month.Format(monthForm)+".csv", lines)
}

func (s *Server) slaCustomersCSV(w http.ResponseWriter, r *http.Request) {
	if !viewerOf(r).CanRead(store.PermInfra) {
		s.forbidden(w, r, store.PermInfra)
		return
	}
	_, c, month, rows, ok := s.slaExport(w, r)
	if !ok {
		return
	}
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	lines := [][]string{{"mois", "engagement", "client", "email", "service", "composant", "promis", "mesure", "resultat", "panne_s", "non_mesure_s"}}
	list, _ := ix.slaCustomers(c, rows)
	for _, x := range list {
		lines = append(lines, []string{month.Format(monthForm), c.Name, x.Name, x.Email, x.Service, x.Component, sla.Percent(c.Target), x.Row.Availability, verdictLabel(x.Row.Verdict, x.Row.Ongoing),
			seconds(x.Row.Down), seconds(x.Row.Unmeasured)})
	}
	s.writeCSV(w, r, "cairn-sla-clients-"+month.Format(monthForm)+".csv", lines)
}

// --- forms --------------------------------------------------------------------------

type slaFormData struct {
	C          sla.Commitment
	Target     string
	Since      string
	Components []status.Component
	Manual     map[string]bool // components nothing measures
	Products   []string
	Action     string
	Error      string
}

func (s *Server) slaForm(w http.ResponseWriter, r *http.Request) {
	b, err := s.slaBook(r.Context(), s.Now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	month, _ := sla.Month(s.Now(), s.Loc)
	d := slaFormData{C: sla.Commitment{Target: 99_900, Maintenance: true, NoticeHours: 48, Declared: true, Since: month}}
	if id := r.PathValue("id"); id != "" {
		c, ok := b.commitment(id)
		if !ok {
			s.notFound(w, r)
			return
		}
		d.C = c
	}
	d.Target, d.Since = strings.TrimSuffix(sla.Percent(d.C.Target), " %"), d.C.Since.In(s.Loc).Format(dayForm)
	s.showSLAForm(w, r, http.StatusOK, b, d)
}

func (s *Server) showSLAForm(w http.ResponseWriter, r *http.Request, code int, b *slaBook, d slaFormData) {
	inv, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Manual = map[string]bool{}
	for _, c := range b.Components {
		if c.RemovedAt == nil || slices.Contains(d.C.Components, c.ID) {
			d.Components = append(d.Components, c)
			d.Manual[c.ID] = c.Target == status.TargetManual
		}
	}
	slices.SortStableFunc(d.Components, func(a, b status.Component) int { return a.Position - b.Position })
	d.Products = slices.Clone(d.C.Products) // kept even when no longer sold
	for _, sv := range inv.Services {
		if sv.Product != "" && !slices.Contains(d.Products, sv.Product) {
			d.Products = append(d.Products, sv.Product)
		}
	}
	slices.Sort(d.Products)
	title := "Nouvel engagement"
	crumbs := []crumb{{"Disponibilité promise", slaPath}}
	d.Action = slaPath
	if id := r.PathValue("id"); id != "" {
		title, d.Action = "Modifier l'engagement", slaPath+"/"+url.PathEscape(id)+"/modifier"
	}
	s.render(w, r, code, "sla_form", view{Title: title, Nav: "sla", Snapshot: snap, Crumbs: crumbs, Data: d})
}

func (s *Server) slaSave(w http.ResponseWriter, r *http.Request) {
	b, err := s.slaBook(r.Context(), s.Now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c := sla.Commitment{ID: status.NewID(), CreatedAt: s.stamp(), CreatedBy: viewerOf(r).Name()}
	act := "sla.create"
	if id := r.PathValue("id"); id != "" {
		old, ok := b.commitment(id)
		if !ok {
			s.notFound(w, r)
			return
		}
		c, act = old, "sla.update"
		if c.Version, err = strconv.Atoi(r.PostFormValue("version")); err != nil || c.Version < 1 {
			http.Error(w, "version inconnue : recharge la page", http.StatusBadRequest)
			return
		}
	}
	d := slaFormData{Target: r.PostFormValue("target"), Since: r.PostFormValue("since")}
	c.Name = formText(r, "name")
	c.Components, c.Products = r.PostForm["component"], r.PostForm["product"]
	c.Maintenance, c.Degraded, c.Declared = r.PostFormValue("maintenance") == "1", r.PostFormValue("degraded") == "1", r.PostFormValue("declared") == "1"
	c.Public = r.PostFormValue("public") == "1"
	target, terr := sla.ParseTarget(d.Target)
	c.Target = target
	hours, herr := strconv.Atoi(firstNonEmpty(formText(r, "notice"), "0"))
	if herr != nil {
		herr = errors.New("Délai d'annonce : un nombre d'heures")
	}
	c.NoticeHours = hours
	since, serr := time.ParseInLocation(dayForm, d.Since, s.Loc)
	if serr != nil {
		serr = errors.New("Depuis le : date invalide")
	}
	c.Since = since.UTC()
	var uerr error
	if c.Until != nil && !c.Until.After(c.Since) {
		uerr = errors.New("Depuis le : après la fin de l'engagement")
	}
	var lerr error
	if c.Public {
		inv, _, err := s.loadInventory(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		lerr = leakError(inv, c.Name)
	}
	if bad := firstError(terr, herr, serr, uerr, c.Validate(b.Components), lerr); bad != nil {
		d.C, d.Error = c, bad.Error()
		s.showSLAForm(w, r, http.StatusUnprocessableEntity, b, d)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	detail := fmt.Sprintf("name=%s target=%s components=%d products=%d maintenance=%t notice=%dh degraded=%t declared=%t public=%t since=%s", c.Name, sla.Percent(c.Target), len(c.Components), len(c.Products),
		c.Maintenance, c.NoticeHours, c.Degraded, c.Declared, c.Public, d.Since)
	defer s.forgetBoard() // the status page may show it
	err = s.audited(ctx, viewerOf(r).Name(), act, "sla:"+c.ID, detail, func() error { return b.store.SaveSLACommitment(ctx, c) })
	if errors.Is(err, sla.ErrChanged) {
		d.C, d.Error = c, err.Error()
		s.showSLAForm(w, r, http.StatusConflict, b, d)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Engagement enregistré."})
	http.Redirect(w, r, slaPath+"/"+c.ID, http.StatusSeeOther)
}

// slaEnd stops a commitment now. Its past months stay readable.
func (s *Server) slaEnd(w http.ResponseWriter, r *http.Request) {
	b, c, ok := s.slaFor(w, r, s.Now())
	if !ok {
		return
	}
	if c.Until == nil {
		at := s.stamp()
		if at.Before(c.Since) {
			at = c.Since
		}
		c.Until = &at
		ctx, cancel := s.detached(r)
		defer cancel()
		if err := s.audited(ctx, viewerOf(r).Name(), "sla.end", "sla:"+c.ID, "name="+c.Name, func() error { return b.store.SaveSLACommitment(ctx, c) }); err != nil {
			if errors.Is(err, sla.ErrChanged) {
				s.showSLA(w, r, http.StatusConflict, slaExclusionForm{}, err.Error())
				return
			}
			s.fail(w, r, err)
			return
		}
		s.notify(r, &flash{Tone: "ok", Title: "Engagement terminé. Ses mois passés restent consultables."})
	}
	http.Redirect(w, r, slaPath+"/"+c.ID, http.StatusSeeOther)
}

func (s *Server) slaExclude(w http.ResponseWriter, r *http.Request) {
	b, c, ok := s.slaFor(w, r, s.Now())
	if !ok {
		return
	}
	form := slaExclusionForm{Component: r.PostFormValue("component"), From: r.PostFormValue("from"), To: r.PostFormValue("to"), Reason: formText(r, "reason")}
	from, ferr := s.parseFormTime("Début", form.From)
	to, terr := s.parseFormTime("Fin", form.To)
	e := sla.Exclusion{ID: status.NewID(), Commitment: c.ID, From: from, To: to, Reason: form.Reason, CreatedAt: s.stamp(), CreatedBy: viewerOf(r).Name()}
	if form.Component != "" {
		e.Components = []string{form.Component}
	}
	if now := s.Now(); to.After(now) && to.Sub(now) < time.Minute { // the end of an outage, rounded up to the minute
		e.To = now.UTC().Truncate(time.Millisecond)
	}
	if bad := firstError(ferr, terr, e.Validate(c, s.Now())); bad != nil {
		s.showSLA(w, r, http.StatusUnprocessableEntity, form, bad.Error())
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	detail := fmt.Sprintf("from=%s to=%s component=%s reason=%s", e.From.Format(time.RFC3339), e.To.Format(time.RFC3339), form.Component, e.Reason)
	if err := s.audited(ctx, e.CreatedBy, "sla.exclude", "sla:"+c.ID, detail, func() error { return b.store.InsertSLAExclusion(ctx, e) }); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Exclusion enregistrée. Elle apparaît dans le rapport, avec sa raison."})
	s.backToSLA(w, r, c.ID)
}

func (s *Server) backToSLA(w http.ResponseWriter, r *http.Request, id string) {
	u := slaPath + "/" + id
	if m, ok := s.month(r.PostFormValue("month")); ok {
		u += "?month=" + m.Format(monthForm)
	}
	http.Redirect(w, r, u+"#exclusions", http.StatusSeeOther)
}

func (s *Server) slaInclude(w http.ResponseWriter, r *http.Request) {
	b, c, ok := s.slaFor(w, r, s.Now())
	if !ok {
		return
	}
	id := r.PathValue("exclusion")
	if !slices.ContainsFunc(b.Exclusions, func(e sla.Exclusion) bool { return e.ID == id && e.Commitment == c.ID }) {
		s.notFound(w, r)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	by := viewerOf(r).Name()
	err := s.audited(ctx, by, "sla.include", "sla:"+c.ID, "exclusion="+id, func() error { return b.store.RemoveSLAExclusion(ctx, id, by, s.stamp()) })
	if err != nil && !errors.Is(err, sla.ErrNoExclusion) {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Exclusion retirée : ce temps compte de nouveau."})
	s.backToSLA(w, r, c.ID)
}

// --- API ------------------------------------------------------------------------------

type slaOut struct {
	Commitment   string      `json:"commitment"`
	Name         string      `json:"name"`
	Month        string      `json:"month"`
	Component    string      `json:"component"`
	Label        string      `json:"component_name"`
	Target       float64     `json:"target"`
	Availability *float64    `json:"availability,omitempty"` // of the measured time
	Worst        *float64    `json:"worst,omitempty"`        // if all that was not measured was an outage
	Verdict      sla.Verdict `json:"verdict"`
	Ongoing      bool        `json:"ongoing"`
	Down         int         `json:"down_seconds"`
	Allowed      int         `json:"allowed_seconds"`
	Unmeasured   int         `json:"unmeasured_seconds"`
	Maintenance  int         `json:"maintenance_seconds"`
	Excluded     int         `json:"excluded_seconds"`
}

func (s *Server) apiSLA(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	month, ok := s.month(r.URL.Query().Get("month"))
	if !ok {
		apiFail(w, r, http.StatusBadRequest, "bad_request", fmt.Sprintf("month : un mois comme 2026-12, parmi les %d derniers", slaMonths))
		return
	}
	b, err := s.slaBook(r.Context(), month)
	if err != nil {
		s.Logf("api: sla: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "engagements indisponibles")
		return
	}
	pct := func(v int, ok bool) *float64 {
		if !ok {
			return nil
		}
		f := float64(v) / 1000
		return &f
	}
	var out []slaOut
	for _, c := range b.Commitments {
		if c.Until != nil && !c.Until.After(month) {
			continue
		}
		for _, x := range b.count(c, month, s.Now(), s.Loc) {
			out = append(out, slaOut{Commitment: c.ID, Name: c.Name, Month: month.Format(monthForm), Component: x.Component.ID, Label: x.Component.Name, Target: float64(c.Target) / 1000,
				Availability: pct(x.Result.Availability()), Worst: pct(x.Result.Worst()), Verdict: x.Verdict, Ongoing: x.Ongoing,
				Down: int(x.Down.Seconds()), Allowed: int(x.Allowed.Seconds()), Unmeasured: int(x.Unmeasured.Seconds()), Maintenance: int(x.Maintenance.Seconds()), Excluded: int(x.Excluded.Seconds())})
		}
	}
	pageOf(w, r, out)
}
