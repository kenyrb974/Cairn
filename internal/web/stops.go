package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
)

// The stops of servers and machines: which ones keep falling, and what
// their stops have in common. See internal/metrics/stops.go.

const (
	stopsPath    = "/infra/arrets"
	stopsShown   = 100
	stopsAlertIn = 24 * time.Hour
)

type stopPeriod struct {
	key, api, label string
	length          time.Duration
}

var stopPeriods = []stopPeriod{
	{"24h", "24h", "24 heures", 24 * time.Hour},
	{"7j", "7d", "7 jours", 7 * 24 * time.Hour},
	{"30j", "30d", "30 jours", 30 * 24 * time.Hour},
	{"90j", "90d", "90 jours", metrics.KeepStops},
}

type stopsRow struct {
	metrics.StopReport
	URL string
}

type haltRow struct {
	metrics.Stop
	URL string
}

type stopsData struct {
	Ready   bool // the store keeps the stops
	Any     bool // some machine was seen on
	KPIs    []kpi
	Periods []option
	Machine string // reference, when only one is shown
	Name    string
	Often   []stopsRow
	Rare    int // machines that stopped on their own, but less
	Last    []haltRow
	Total   int
}

func stopURL(kind string, ref core.SourceRef) string {
	if kind == core.UsageServer {
		return "/infra/serveurs/" + refURL(ref)
	}
	return performancePath + "/" + refURL(ref)
}

func stopsTone(r metrics.StopReport) string {
	if r.Often() {
		return "warn"
	}
	return "muted"
}

// recurring sums up the stops of the last while, by machine.
func (s *Server) recurring(ctx context.Context, length time.Duration) ([]metrics.StopReport, error) {
	ss, ok := s.Store.(metrics.StopStore)
	if !ok {
		return nil, nil
	}
	list, err := ss.Stops(ctx, s.Now().Add(-length))
	if err != nil {
		return nil, err
	}
	return metrics.Recurring(list, s.Loc), nil
}

func (s *Server) stopsPage(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	d := stopsData{Machine: r.URL.Query().Get("machine")}
	period := stopPeriods[1]
	for _, p := range stopPeriods {
		if p.key == r.URL.Query().Get("periode") {
			period = p
		}
	}
	for _, p := range stopPeriods {
		d.Periods = append(d.Periods, option{Value: p.key, Label: p.label, Selected: p.key == period.key})
	}
	ss, ok := s.Store.(metrics.StopStore)
	ms, ok2 := s.Store.(metrics.Store)
	if ok && ok2 {
		d.Ready = true
		now, err := ms.UsageNow(r.Context(), s.Now().Add(-metrics.KeepRecent))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		d.Any = slices.ContainsFunc(now, func(x metrics.Sample) bool { return !x.SeenUp.IsZero() })
		list, err := ss.Stops(r.Context(), s.Now().Add(-period.length))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		// Compared with the others first: they may have stopped together.
		reports := metrics.Recurring(list, s.Loc)
		if d.Machine != "" {
			other := func(ref core.SourceRef) bool { return ref.String() != d.Machine }
			reports = slices.DeleteFunc(reports, func(x metrics.StopReport) bool { return other(x.Ref) })
			list = slices.DeleteFunc(list, func(x metrics.Stop) bool { return other(x.Ref) })
			d.Name = d.Machine
			for _, x := range now {
				if !other(x.Ref) {
					d.Name = firstNonEmpty(x.Name, x.Ref.ID)
				}
			}
		}
		d.fill(list, reports)
	}
	s.render(w, r, http.StatusOK, "stops", view{Title: "Arrêts et redémarrages", Nav: "stops", Snapshot: snap, Data: d})
}

func (d *stopsData) fill(list []metrics.Stop, reports []metrics.StopReport) {
	d.Total, d.Any = len(list), d.Any || len(list) > 0
	for _, x := range list[:min(len(list), stopsShown)] {
		d.Last = append(d.Last, haltRow{x, stopURL(x.Kind, x.Ref)})
	}
	unexpected, wanted, unknown := 0, 0, 0
	for _, x := range reports {
		unexpected, wanted, unknown = unexpected+x.Unexpected, wanted+x.Wanted, unknown+x.Unknown
		if x.Often() {
			d.Often = append(d.Often, stopsRow{x, stopURL(x.Kind, x.Ref)})
		} else if x.Unexpected > 0 {
			d.Rare++
		}
	}
	tone := ""
	if len(d.Often) > 0 {
		tone = "warn"
	}
	d.KPIs = []kpi{
		{Label: "À regarder", Value: num(len(d.Often)), Sub: "trois arrêts sans demande, ou plus", Tone: tone, Icon: "alert"},
		{Label: "Sans demande connue", Value: num(unexpected), Sub: "arrêts que personne n'a demandés", Icon: "refresh"},
		{Label: "Demandés", Value: num(wanted), Sub: "par une personne ou une tâche planifiée", Icon: "check"},
		{Label: "Cause inconnue", Value: num(unknown), Sub: "le système ne la dit pas", Icon: "search"},
	}
}

// alertStops tells the channels what keeps stopping on its own.
func (s *Server) alertStops(ctx context.Context) {
	if _, ok := s.Store.(metrics.StopStore); !ok || !s.Alerts.Enabled() {
		return
	}
	reports, err := s.recurring(ctx, stopsAlertIn)
	if err != nil {
		if ctx.Err() == nil {
			s.Logf("arrêts des machines : %v", err)
		}
		return
	}
	current := map[string]string{}
	left := map[string]int{}
	for _, x := range reports {
		left[x.Ref.String()] = x.Unexpected
		if !x.Often() {
			continue
		}
		name := firstNonEmpty(x.Name, x.Ref.ID)
		if x.Host != "" {
			name += " (" + x.Host + ")"
		}
		text := fmt.Sprintf("%s : %d arrêts sans demande en 24 h, le dernier le %s", name, x.Unexpected, s.fmtTime(x.Last, "02/01/2006 à 15:04"))
		if x.Together*2 > x.Unexpected {
			text += ", en même temps que d'autres sur la même machine"
		} else if x.MemoryFull*2 > x.Unexpected {
			text += ", la mémoire presque pleine juste avant"
		}
		current[x.Ref.String()] = text
	}
	// Over after a day without any.
	s.Alerts.Stops(ctx, current, func(ref string) (over, tell bool) { return left[ref] == 0, true })
}

// --- API ---------------------------------------------------------------------

type stopOut struct {
	Ref      core.SourceRef `json:"ref"`
	Kind     string         `json:"kind"`
	Name     string         `json:"name"`
	Host     string         `json:"host,omitempty"`
	LastSeen time.Time      `json:"last_seen_up_at"`
	Seen     time.Time      `json:"found_at"`
	Started  *time.Time     `json:"started_at"` // null: still off
	Cause    string         `json:"cause"`      // unexpected, asked, planned, unknown
	Memory   *float64       `json:"memory_pct,omitempty"`
}

func (s *Server) apiStops(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	q := r.URL.Query()
	length := 7 * 24 * time.Hour
	if p := q.Get("period"); p != "" {
		i := slices.IndexFunc(stopPeriods, func(x stopPeriod) bool { return x.api == p })
		if i < 0 {
			apiFail(w, r, http.StatusBadRequest, "bad_request", "period : 24h, 7d, 30d ou 90d")
			return
		}
		length = stopPeriods[i].length
	}
	var list []metrics.Stop
	if ss, ok := s.Store.(metrics.StopStore); ok {
		var err error
		if list, err = ss.Stops(r.Context(), s.Now().Add(-length)); err != nil {
			s.apiUsageDown(w, r, err)
			return
		}
	}
	out := []stopOut{}
	for _, x := range list {
		o := stopOut{Ref: x.Ref, Kind: x.Kind, Name: x.Name, Host: x.Host, LastSeen: x.From, Seen: x.Seen, Cause: firstNonEmpty(string(x.Cause), "unknown"), Memory: x.Memory}
		if !x.Started.IsZero() {
			o.Started = &x.Started
		}
		if (q.Get("cause") == "" || q.Get("cause") == o.Cause) && (q.Get("machine") == "" || q.Get("machine") == x.Ref.String()) {
			out = append(out, o)
		}
	}
	pageOf(w, r, out)
}

// stopLines are what the assistant is told of the stops of some machines.
func (s *Server) stopLines(ctx context.Context, ix *index, about []explainTarget) (out []string) {
	if !ix.who.CanRead(store.PermInfra) {
		return nil
	}
	list, err := s.recurring(ctx, clueActions)
	if err != nil {
		s.Logf("web: assistant: %v", err)
		return nil
	}
	for _, x := range list {
		if x.Unexpected == 0 || !slices.ContainsFunc(about, func(t explainTarget) bool { return t.ref == x.Ref }) {
			continue
		}
		line := fmt.Sprintf("« %s » s'est arrêté au moins %d fois sans demande connue en 7 jours, la dernière fois le %s", firstNonEmpty(x.Name, x.Ref.ID), x.Unexpected, s.fmtTime(x.Last, "02/01/2006 15:04"))
		if x.MemoryFull > 0 {
			line += fmt.Sprintf(" ; mémoire presque pleine juste avant : %d fois", x.MemoryFull)
		}
		if x.Together > 0 {
			line += fmt.Sprintf(" ; en même temps que d'autres serveurs de la même machine : %d fois", x.Together)
		}
		out = append(out, line)
	}
	return out
}

func stopsURL(ref core.SourceRef) string {
	return stopsPath + "?machine=" + url.QueryEscape(ref.String())
}
