package web

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/sla"
	"github.com/kenyrb974/cairn/internal/status"
)

// The figures of the status page: availability since a year, promise of the
// month, size of the hoster and load of its machines. Like the rest of the
// page they carry the names written for visitors, never those of the systems.

// statusLoadTTL: machines are measured every five minutes, and a month of
// measures is long to read.
const statusLoadTTL = metrics.Every

// publicPromise is a commitment shown to visitors.
type publicPromise struct {
	Name     string
	Target   string
	Measured string // the worst component this month; "" when nothing was measured
	Verdict  sla.Verdict
	Ongoing  bool
}

type publicFigure struct {
	Icon, Label string
	Value       int
	Of          int // 0: not said
}

// publicLoad is how busy the machine behind a component is.
type publicLoad struct {
	Name    string
	Rows    []loadLine
	In, Out *float64 // bytes per second
}

// loadLine is one resource, in percent.
type loadLine struct {
	Label      string
	Now        int
	Tone       string
	Day, Month *metrics.Value
}

// readFigures adds to the board what the page asks for.
func (s *Server) readFigures(ctx context.Context, st status.Store, b *statusBoard, periods []status.Period) error {
	var shown []status.Component
	var ids []string
	for _, c := range b.Components {
		if c.Public {
			shown, ids = append(shown, c), append(ids, c.ID)
		}
	}
	if !b.Page.HideAvailability && len(ids) > 0 {
		times, err := st.Times(ctx, status.Windows[len(status.Windows)-1].Start(b.At))
		if err != nil {
			return err
		}
		b.Outages = status.Outages(ids, periods, b.At.Add(-statusYear), b.At)
		b.Availability = status.Availability(ids, periods, ofComponents(times, shown), b.At)
		if b.Promises, err = s.promises(ctx, b, periods); err != nil {
			return err
		}
	}
	if b.Page.Figures {
		inv := b.Inventory
		if inv == nil {
			var err error
			if inv, _, err = s.loadInventory(ctx); err != nil {
				return err
			}
		}
		b.Figures = hosterFigures(shown, b.States, inv, b.At, s.statusMaxAge())
	}
	if b.Page.Machines {
		var of strings.Builder // a component renamed or hidden changes at once
		for _, c := range shown {
			fmt.Fprintf(&of, "%s %s %q\n", c.ID, c.Target, c.Name)
		}
		if !b.At.Before(s.status.loadsUntil) || s.status.loadsOf != of.String() {
			loads, err := s.machineLoads(ctx, shown, b.Inventory, b.At)
			if err != nil {
				return err
			}
			s.status.loads, s.status.loadsUntil, s.status.loadsOf = loads, b.At.Add(statusLoadTTL), of.String()
		}
		b.Loads = s.status.loads
	}
	return nil
}

// ofComponents gives the response times of the checks to the components that
// use them.
func ofComponents(times []status.Times, components []status.Component) []status.Times {
	var out []status.Times
	for _, c := range components {
		if !strings.HasPrefix(c.Target, checkTarget) {
			continue
		}
		for _, t := range times {
			if t.Component == c.Target {
				t.Component = c.ID
				out = append(out, t)
			}
		}
	}
	return out
}

// promises counts the published commitments over the current month.
func (s *Server) promises(ctx context.Context, b *statusBoard, periods []status.Period) ([]publicPromise, error) {
	ss, ok := s.Store.(sla.Store)
	if !ok {
		return nil, nil
	}
	list, err := ss.SLACommitments(ctx)
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(c sla.Commitment) bool {
		return !c.Public || c.Since.After(b.At) || c.Until != nil && !c.Until.After(b.At)
	})
	if len(list) == 0 {
		return nil, nil
	}
	book := &slaBook{Commitments: list, Notices: b.Notices, Periods: periods}
	if book.Exclusions, err = ss.SLAExclusions(ctx); err != nil {
		return nil, err
	}
	st, _ := s.statusStore()
	if book.Components, err = st.StatusComponents(ctx); err != nil {
		return nil, err
	}
	month, _ := sla.Month(b.At, s.Loc)
	var out []publicPromise
	for _, c := range list {
		rows := book.count(c, month, b.At, s.Loc)
		p := publicPromise{Name: c.Name, Target: sla.Percent(c.Target)}
		p.Verdict, p.Ongoing = overall(rows)
		worst := sla.Full + 1
		for _, r := range rows {
			if v, ok := r.Result.Availability(); ok {
				worst = min(worst, v)
			}
		}
		if worst <= sla.Full {
			p.Measured = sla.Percent(worst)
		}
		out = append(out, p)
	}
	return out, nil
}

// hosterFigures counts from the inventory. An old one says nothing of now.
func hosterFigures(shown []status.Component, states map[string]status.State, inv *core.Inventory, now time.Time, maxAge time.Duration) []publicFigure {
	var out []publicFigure
	up, known := 0, 0
	for _, c := range shown {
		switch states[c.ID] {
		case status.Operational:
			up, known = up+1, known+1
		case status.Unknown:
		default:
			known++
		}
	}
	if known > 0 {
		out = append(out, publicFigure{Icon: "check", Label: "Services opérationnels", Value: up, Of: known})
	}
	if inv == nil || inv.CollectedAt.IsZero() || now.Sub(inv.CollectedAt) > maxAge {
		return out
	}
	servers := 0
	for _, x := range inv.Servers {
		if !x.Suspended {
			servers++
		}
	}
	if servers > 0 {
		out = append(out, publicFigure{Icon: "server", Label: "Serveurs hébergés", Value: servers})
	}
	online, hosts := 0, 0
	for _, n := range inv.Nodes {
		switch n.Status { // hypervisors only: a panel does not say it of its nodes
		case "online":
			online, hosts = online+1, hosts+1
		case "offline":
			hosts++
		}
	}
	if hosts > 0 {
		out = append(out, publicFigure{Icon: "cpu", Label: "Machines en ligne", Value: online, Of: hosts})
	}
	return out
}

// measuredMachine is the machine whose measures tell about a component, ""
// when there is none.
func measuredMachine(target string, inv *core.Inventory) string {
	kind, ref, _ := strings.Cut(target, ":")
	switch kind {
	case "vm":
		return ref
	case "node":
		if inv == nil {
			return ref
		}
		for _, n := range inv.Nodes {
			if n.Ref.String() == ref && n.Status == "" {
				if vm, ok := core.NodeVM(n, inv.VMs); ok {
					return vm.Ref.String()
				}
			}
		}
		return ref
	}
	return ""
}

func (s *Server) machineLoads(ctx context.Context, shown []status.Component, inv *core.Inventory, now time.Time) ([]publicLoad, error) {
	out := []publicLoad{}
	ms, ok := s.Store.(metrics.Store)
	if !ok {
		return out, nil
	}
	list, err := ms.UsageNow(ctx, now.Add(-3*metrics.Every))
	if err != nil {
		return nil, err
	}
	latest := map[string]metrics.Sample{}
	for _, x := range list {
		latest[x.Ref.String()] = x
	}
	day, month := now.Add(-24*time.Hour), now.AddDate(0, 0, -30)
	for _, c := range shown {
		ref := measuredMachine(c.Target, inv)
		x, ok := latest[ref]
		if ref == "" || !ok {
			continue
		}
		points, err := ms.UsageHistory(ctx, ref, month, true)
		if err != nil {
			return nil, err
		}
		l := publicLoad{Name: c.Name, In: x.NetIn, Out: x.NetOut}
		for _, r := range []struct {
			label string
			now   *float64
			of    func(metrics.Point) *metrics.Value
		}{
			{"Processeur", x.CPU, func(p metrics.Point) *metrics.Value { return p.CPU }},
			{"Mémoire", x.Memory, func(p metrics.Point) *metrics.Value { return p.Memory }},
			{"Stockage", x.Disk, func(p metrics.Point) *metrics.Value { return p.Disk }},
		} {
			if r.now == nil {
				continue
			}
			line := loadLine{Label: r.label, Now: min(100, max(0, int(math.Round(*r.now)))), Tone: "ok", Day: sumUp(points, day, r.of), Month: sumUp(points, month, r.of)}
			if line.Now >= 90 {
				line.Tone = "bad"
			} else if line.Now >= 75 {
				line.Tone = "warn"
			}
			l.Rows = append(l.Rows, line)
		}
		if len(l.Rows) > 0 || l.In != nil && l.Out != nil {
			out = append(out, l)
		}
	}
	return out, nil
}

// sumUp gives the average and the peak since a time; nil without a measure.
func sumUp(points []metrics.Point, since time.Time, of func(metrics.Point) *metrics.Value) *metrics.Value {
	var out metrics.Value
	n := 0
	for _, p := range points {
		if v := of(p); v != nil && !p.At.Before(since) {
			out.Avg += v.Avg
			out.Max = max(out.Max, v.Max)
			n++
		}
	}
	if n == 0 {
		return nil
	}
	out.Avg /= float64(n)
	return &out
}

var windowLabels = map[string]string{"24h": "24 heures", "7d": "7 jours", "30d": "30 jours", "90d": "90 jours", "12m": "12 mois"}

// publicSpan is a row of the availability table.
type publicSpan struct {
	status.Span
	Label    string
	Uptime   string // "" when nothing was measured
	TookMS   int    // 0: not measured
	Complete bool   // measured since the start of the window
}

// spanRows also tells whether a response time is known somewhere.
func spanRows(list []status.Span) (rows []publicSpan, timed bool) {
	for _, x := range list {
		r := publicSpan{Span: x, Label: windowLabels[x.Window.Key], Complete: x.Since == nil}
		if x.Measured > 0 {
			r.Uptime = sla.Percent(x.Uptime)
		}
		if x.Took > 0 {
			r.TookMS, timed = max(1, int(x.Took.Milliseconds())), true
		}
		rows = append(rows, r)
	}
	return rows, timed
}

// spanOut is a row of the table in the API.
type spanOut struct {
	Window     string     `json:"window"` // 24h, 7d, 30d, 90d or 12m
	Uptime     *float64   `json:"uptime,omitempty"`
	Up         int64      `json:"up_seconds"`
	Down       int64      `json:"down_seconds"`
	Outages    int        `json:"outages"`
	MeanOutage int64      `json:"mean_outage_seconds"`
	Since      *time.Time `json:"measured_since,omitempty"` // when it is after the start of the window
	ResponseMS int        `json:"response_ms,omitempty"`
}

func spansOut(list []status.Span) []spanOut {
	var out []spanOut
	for _, x := range list {
		o := spanOut{Window: x.Window.Key, Up: int64(x.Up.Seconds()), Down: int64(x.Down.Seconds()), Outages: x.Outages, MeanOutage: int64(x.Mean.Seconds()), Since: x.Since, ResponseMS: int(x.Took.Milliseconds())}
		if x.Measured > 0 {
			v := float64(x.Uptime) / 1000
			o.Uptime = &v
		}
		out = append(out, o)
	}
	return out
}
