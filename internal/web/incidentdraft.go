package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/assistant"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/mask"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
)

// The review of an incident, drafted by the assistant. Like any other
// request, nothing is sent before a person reads the masked text and
// confirms; and nothing is kept before the same person saves the review.

type reviewDraft struct {
	ID      string // of the request to the assistant
	Actions []option
	review  assistant.Review
}

func noticeTarget(id string) string { return "notice:" + id }

// reviewDraft finds the draft named by a request. Only the person who asked
// for it gets it, for the incident it was made for.
func (s *Server) reviewDraft(r *http.Request) *reviewDraft {
	id := r.FormValue("brouillon")
	if id == "" || !viewerOf(r).CanWrite(store.PermStatus) {
		return nil
	}
	s.explains.mu.Lock()
	defer s.explains.mu.Unlock()
	e := s.explains.find(id, viewerOf(r).Name(), s.Now())
	if e == nil || e.State != explainDone || e.Answer.Review == nil || e.Target != noticeTarget(r.PathValue("id")) {
		return nil
	}
	d := &reviewDraft{ID: e.ID, review: *e.Answer.Review}
	for _, x := range d.review.Actions {
		d.Actions = append(d.Actions, option{Value: x, Selected: slices.Contains(r.PostForm["suite"], x)})
	}
	return d
}

// propose shows a draft in the form. With fill, it goes in the fields that
// are still empty: what the team wrote is never replaced.
func (v *incidentView) propose(d *reviewDraft, fill bool) {
	if d == nil {
		return
	}
	v.Draft = d
	d.Actions = slices.DeleteFunc(d.Actions, func(o option) bool {
		return slices.ContainsFunc(v.File.Actions, func(a status.FollowUp) bool { return strings.EqualFold(a.Text, o.Value) })
	})
	if !fill {
		return
	}
	rev := &v.File.Review
	for _, x := range []struct {
		to   *string
		from string
	}{{&rev.Cause, d.review.Cause}, {&rev.Detection, d.review.Detection}, {&rev.Fix, d.review.Fix}, {&rev.Lessons, d.review.Lessons}} {
		if *x.to == "" {
			*x.to = x.from
		}
	}
}

// addStops puts in the timeline the servers and machines hit that stopped
// during the incident without a known order.
func (s *Server) addStops(ctx context.Context, d *incidentView, n status.Notice) error {
	ss, ok := s.Store.(metrics.StopStore)
	if !ok || d.Impact == nil {
		return nil
	}
	hit := map[string]bool{}
	for _, m := range d.Impact.Machines {
		hit[m.Ref] = true
	}
	for _, row := range d.Impact.Rows {
		if !row.Typed {
			hit[row.Ref.String()] = true
		}
	}
	from, to := n.StartsAt.Add(-timelineLead), s.Now()
	if n.ClosedAt != nil {
		to = *n.ClosedAt
	}
	list, err := ss.Stops(ctx, from)
	if err != nil {
		return err
	}
	var names []string
	var first time.Time
	seen := map[string]bool{}
	for _, x := range list {
		ref := x.Ref.String()
		if !hit[ref] || x.Cause == core.StopAsked || x.Cause == core.StopPlanned || x.At().Before(from) || x.From.After(to) {
			continue
		}
		if first.IsZero() || x.At().Before(first) {
			first = x.At()
		}
		if !seen[ref] {
			seen[ref] = true
			names = append(names, firstNonEmpty(x.Name, x.Ref.ID))
		}
	}
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	const most = 10
	text := strings.Join(names[:min(len(names), most)], ", ")
	if len(names) > most {
		text += fmt.Sprintf(" (+%d)", len(names)-most)
	}
	d.Timeline = append(d.Timeline, timelineRow{At: first, Tone: "warn", Label: "Arrêts sans demande connue", Name: text})
	slices.SortStableFunc(d.Timeline, func(a, b timelineRow) int { return a.At.Compare(b.At) })
	return nil
}

// incidentPrepare opens a request to the assistant about an incident.
func (s *Server) incidentPrepare(w http.ResponseWriter, r *http.Request) {
	cfg := s.assistantConfig()
	if cfg == nil || !s.canExplain(viewerOf(r)) {
		s.notFound(w, r)
		return
	}
	b, n, ok := s.incident(w, r)
	if !ok {
		return
	}
	v, err := s.incidentView(r, b, n)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	then, err := s.inventoryOf(r.Context(), n)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	now, _, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}

	e := &explain{ID: randomToken()[:20], Owner: viewerOf(r).Name(), State: explainDraft, Created: s.Now(), Target: noticeTarget(n.ID), Title: n.Title, Back: noticesPath + "/" + n.ID, Config: *cfg}
	e.Config.Key = ""
	e.ask = assistant.Ask{Question: n.Title, English: s.langOf(r) == "en", Review: true}
	when := func(t time.Time) string { return s.fmtTime(t, "02/01/2006 15:04") }
	fact := func(label, value string) {
		if value = strings.TrimSpace(value); value != "" {
			e.ask.Context = append(e.ask.Context, label+" : "+value)
		}
	}
	fact("Début", when(n.StartsAt))
	if n.ClosedAt != nil {
		fact("Fin", when(*n.ClosedAt))
	} else {
		fact("Fin", "l'incident n'est pas fini")
	}
	fact("Durée", lastingLabel(v.Lasting))
	fact("Effet", stateLabels[n.Impact])
	fact("Composants touchés", strings.Join(b.componentNames(n.Components), ", "))
	if v.Impact != nil {
		var machines []string
		for _, m := range v.Impact.Machines {
			machines = append(machines, m.Name)
		}
		fact("Machines touchées", strings.Join(machines, ", "))
		if len(machines) > 0 { // else 0 only means "not known"
			fact("Clients touchés", v.Impact.KPIs[0].Value)
			fact("Serveurs concernés", v.Impact.KPIs[1].Value)
		}
	}
	rev := v.File.Review
	fact("Déjà écrit par l'équipe, cause", rev.Cause)
	fact("Déjà écrit par l'équipe, détection", rev.Detection)
	fact("Déjà écrit par l'équipe, solution", rev.Fix)
	fact("Déjà écrit par l'équipe, ce qui change", rev.Lessons)
	for _, a := range v.File.Actions {
		label := "Action déjà prévue"
		if a.DoneAt != nil {
			label = "Action déjà faite"
		}
		fact(label, a.Text)
	}

	e.known = append(knownNames(then), knownNames(now)...)
	var sb strings.Builder
	for _, t := range v.Timeline {
		sb.WriteString("[" + when(t.At) + "] " + t.Label)
		if t.Name != "" {
			sb.WriteString(" : " + t.Name)
		}
		if t.By != "" && t.By != "cairn" {
			sb.WriteString(" (par " + t.By + ")")
			e.known = append(e.known, mask.Known{Kind: mask.KindUser, Value: t.By})
		}
		sb.WriteString("\n")
		if t.Body != "" {
			sb.WriteString(t.Body + "\n")
		}
	}
	e.ask.Log = mask.Clean(strings.TrimSpace(sb.String()))
	e.known = append(e.known, mask.Learn(e.ask.Log)...)
	e.known = slices.DeleteFunc(e.known, func(k mask.Known) bool { return utf8.RuneCountInString(k.Value) < 2 })
	e.build()
	s.explains.add(e, s.Now())
	http.Redirect(w, r, assistantPath+"/"+e.ID, http.StatusSeeOther)
}
