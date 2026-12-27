package web

import (
	"cmp"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

const performancePath = "/infra/performances"

// The performance pages show what machines consume, from the measures
// `cairn web` takes every few minutes (package metrics).

// usagePeriods are the stretches of time a chart can show. Slice is the
// length of one point.
var usagePeriods = []usagePeriod{
	{"24h", "24 heures", 24 * time.Hour, 10 * time.Minute, false},
	{"7j", "7 jours", 7 * 24 * time.Hour, time.Hour, false},
	{"30j", "30 jours", 30 * 24 * time.Hour, 4 * time.Hour, true},
	{"1an", "1 an", 365 * 24 * time.Hour, 48 * time.Hour, true},
}

type usagePeriod struct {
	Key, Label string
	Length     time.Duration
	Slice      time.Duration
	Hourly     bool
}

func usagePeriodOf(key string) (usagePeriod, bool) {
	if i := slices.IndexFunc(usagePeriods, func(p usagePeriod) bool { return p.Key == key }); i >= 0 {
		return usagePeriods[i], true
	}
	return usagePeriods[0], key == ""
}

type usageGauge struct {
	Known       bool
	Pct         int
	Bar         barData
	Used, Total int64 // bytes; 0: not said
}

func newUsageGauge(v *float64, used, total int64) usageGauge {
	if v == nil {
		return usageGauge{}
	}
	p := int(math.Round(*v))
	return usageGauge{Known: true, Pct: p, Bar: barData{Pct: p, Tone: capacityTone(p)}, Used: used, Total: total}
}

type usageRow struct {
	metrics.Sample
	CPUGauge, MemoryGauge, DiskGauge usageGauge
	Stale                            bool // no recent measure
	worst                            float64
}

func (s *Server) usageRow(x metrics.Sample) usageRow {
	r := usageRow{Sample: x, CPUGauge: newUsageGauge(x.CPU, 0, 0), MemoryGauge: newUsageGauge(x.Memory, x.MemoryUsed, x.MemoryTotal),
		DiskGauge: newUsageGauge(x.Disk, x.DiskUsed, x.DiskTotal), Stale: s.Now().Sub(x.At) > 3*metrics.Every}
	memory := x.Memory
	if x.Kind == core.UsageServer {
		memory = nil // a Java server takes all it is given from the start
	}
	for _, v := range []*float64{x.CPU, memory, x.Disk} {
		if v != nil {
			r.worst = max(r.worst, *v)
		}
	}
	return r
}

type usageGroup struct {
	Title   string
	Total   int // before the cut
	Storage bool
	Heat    bool // one of them gives a temperature
	Power   bool // one of them gives its consumption
	Players bool // one of them counts its players
	Rows    []usageRow
}

// usageRows is how many machines of a kind the page shows. The API gives them
// all, and the page of a server links to its measures.
const usageRows = 100

// faultRow is one thing that the hardware of a machine says is wrong.
type faultRow struct {
	Ref  core.SourceRef
	Name string
	core.Fault
}

type performanceData struct {
	KPIs          []kpi
	Watch         []metrics.Warning
	Faults        []faultRow
	Groups        []usageGroup
	Online        *settings.Players // nil: this account may not change it
	OnlineVersion int
}

func (s *Server) performance(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	var d performanceData
	if ms, ok := s.Store.(metrics.Store); ok {
		list, err := ms.UsageNow(r.Context(), s.Now().Add(-24*time.Hour))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		d = s.performanceData(list)
		d.Watch = slices.DeleteFunc(s.usageWarnings(r), func(x metrics.Warning) bool { return x.Kind == core.UsageServer })
	}
	if s.Settings != nil && viewerOf(r).CanWrite(store.PermSettings) {
		st := s.Settings.State()
		d.Online, d.OnlineVersion = &st.Players, st.PlayersMeta.Version
	}
	s.render(w, r, http.StatusOK, "performance", view{Title: "Performances", Nav: "performance", Snapshot: snap, Data: d})
}

func (s *Server) performanceData(list []metrics.Sample) performanceData {
	groups := []usageGroup{{Title: "Hôtes"}, {Title: "Machines virtuelles et conteneurs"}, {Title: "Stockages", Storage: true}, {Title: "Serveurs des clients"},
		{Title: "Onduleurs, prises et switchs"}}
	var newest time.Time
	var top usageRow
	high, watts, drawing := 0, 0.0, 0
	var faults []faultRow
	for _, x := range list {
		row := s.usageRow(x)
		i := 1
		switch x.Kind {
		case core.UsageNode:
			i = 0
		case core.UsageStorage:
			i = 2
		case core.UsageServer:
			i = 3
		case core.UsageDevice:
			i = 4
		}
		groups[i].Power = groups[i].Power || x.Power != nil
		groups[i].Heat = groups[i].Heat || x.CPUTemp != nil || x.DiskTemp != nil
		groups[i].Players = groups[i].Players || x.Players != nil
		groups[i].Rows = append(groups[i].Rows, row)
		if x.At.After(newest) {
			newest = x.At
		}
		if row.Stale || i == 3 { // the figures above are about your own machines
			continue
		}
		for _, f := range x.Faults {
			faults = append(faults, faultRow{x.Ref, x.Name, f})
		}
		if i == 0 && x.Power != nil { // a power strip counts the same watts again
			watts += *x.Power
			drawing++
		}
		if capacityTone(int(math.Round(row.worst))) == "bad" {
			high++
		}
		if row.worst > top.worst {
			top = row
		}
	}
	d := performanceData{Faults: faults}
	for _, g := range groups {
		if len(g.Rows) == 0 {
			continue
		}
		slices.SortFunc(g.Rows, func(a, b usageRow) int {
			if a.Stale != b.Stale {
				if a.Stale {
					return 1
				}
				return -1
			}
			return cmp.Or(cmp.Compare(b.worst, a.worst), strings.Compare(a.Name, b.Name), strings.Compare(a.Ref.String(), b.Ref.String()))
		})
		g.Total = len(g.Rows)
		g.Rows = g.Rows[:min(g.Total, usageRows)]
		d.Groups = append(d.Groups, g)
	}
	if len(d.Groups) == 0 {
		return d
	}
	tone := ""
	if high > 0 {
		tone = "bad"
	}
	d.KPIs = []kpi{
		{Label: "Mesurés", Value: num(len(list)), Sub: "hôtes, machines, stockages et serveurs", Icon: "cpu"},
		{Label: "Presque pleins", Value: num(high), Sub: "à 90 % ou plus en ce moment", Icon: "alert", Tone: tone},
		{Label: "Dernière mesure", Value: s.fmtTime(newest, "15:04"), Sub: "une mesure toutes les 5 minutes", Icon: "clock"},
	}
	if drawing > 0 {
		sub := "l'hôte qui la donne, en ce moment"
		if drawing > 1 {
			sub = fmt.Sprintf("les %d hôtes qui la donnent, en ce moment", drawing)
		}
		d.KPIs = append(d.KPIs, kpi{Label: "Consommation", Value: wattsText(watts), Sub: sub, Icon: "pulse"})
	}
	if top.Name != "" {
		d.KPIs = append(d.KPIs, kpi{Label: "Le plus chargé", Value: num(int(math.Round(top.worst))) + " %", Sub: top.Name, Icon: "chart",
			URL: performancePath + "/" + refURL(top.Ref)})
	}
	return d
}

// --- one machine ---------------------------------------------------------------

type usageDetail struct {
	Machine usageRow
	Watch   []metrics.Warning
	Periods []option
	KPIs    []kpi
	Charts  []usageChart
	Began   time.Time // first measure, when the period starts before it
	Soon    []metrics.Forecast
	Limits  *machineLimits // nil when the viewer cannot change them
}

type machineLimits struct {
	Fields  []limitField
	Own     bool
	Version int
}

type usageChart struct {
	Title  string
	Legend []lineSeries
	Chart  lineChart
}

// usageOf reads one machine. ok is false when the answer is already sent.
func (s *Server) usageOf(r *http.Request, p usagePeriod) (m metrics.Sample, points []metrics.Point, found bool, err error) {
	ms, ok := s.Store.(metrics.Store)
	if !ok {
		return m, nil, false, nil
	}
	ref := r.PathValue("ref")
	if m, found, err = s.lastUsage(r, ref); err != nil || !found {
		return m, nil, false, err
	}
	start := usageStart(s.Now(), p)
	points, err = ms.UsageHistory(r.Context(), ref, start, p.Hourly)
	return m, metrics.Reduce(points, start, p.Slice), true, err
}

// lastUsage gives the last measure of a machine.
func (s *Server) lastUsage(r *http.Request, ref string) (m metrics.Sample, found bool, err error) {
	ms, ok := s.Store.(metrics.Store)
	if !ok {
		return m, false, nil
	}
	list, err := ms.UsageNow(r.Context(), s.Now().Add(-metrics.KeepRecent))
	if err != nil {
		return m, false, err
	}
	i := slices.IndexFunc(list, func(x metrics.Sample) bool { return x.Ref.String() == ref })
	if i < 0 {
		return m, false, nil
	}
	return list[i], true, nil
}

// usageStart begins on a whole slice, so that a reload moves nothing.
func usageStart(now time.Time, p usagePeriod) time.Time {
	return now.UTC().Truncate(p.Slice).Add(p.Slice - p.Length)
}

func (s *Server) performanceOf(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	p, _ := usagePeriodOf(r.URL.Query().Get("periode"))
	m, points, found, err := s.usageOf(r, p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !found {
		s.notFound(w, r)
		return
	}
	d := usageDetail{Machine: s.usageRow(m), Watch: warningsOf(s.usageWarnings(r), m)}
	if w := s.usageWatcher(); w != nil && m.Kind != core.UsageServer {
		warned := map[string]bool{} // those are in a banner already
		for _, x := range d.Watch {
			warned[x.What] = true
		}
		d.Soon = slices.DeleteFunc(w.Forecasts(m.Ref.String()), func(f metrics.Forecast) bool { return warned[f.What] })
	}
	if s.Settings != nil && viewerOf(r).CanWrite(store.PermSettings) {
		own, ok := s.Settings.State().OwnLimits[m.Ref.String()]
		d.Limits = &machineLimits{Fields: limitFieldsOf(m.Kind, s.usageLimits().For(m.Ref.String())), Own: ok, Version: own.Meta.Version}
	}
	for _, x := range usagePeriods {
		d.Periods = append(d.Periods, option{Value: x.Key, Label: x.Label, Selected: x.Key == p.Key})
	}
	start := usageStart(s.Now(), p)
	if len(points) > 0 && points[0].At.Sub(start) > 2*p.Slice {
		d.Began = points[0].At
	}
	all := metrics.Reduce(points, start, 2*p.Length) // one point: the whole period
	if len(all) == 1 {
		for _, v := range []struct {
			label, icon string
			v           *metrics.Value
		}{{"Processeur", "cpu", all[0].CPU}, {"Mémoire", "chart", all[0].Memory}, {"Disque", "archive", all[0].Disk}} {
			if v.v != nil {
				d.KPIs = append(d.KPIs, kpi{Label: v.label, Value: pctText(v.v.Avg), Sub: "en moyenne, " + pctText(v.v.Max) + " au plus haut", Icon: v.icon, Tone: kpiTone(v.v.Max)})
			}
		}
		for _, v := range []struct {
			label string
			v     *metrics.Value
		}{{"Température", all[0].CPUTemp}, {"Température des disques", all[0].DiskTemp}} {
			if v.v != nil {
				d.KPIs = append(d.KPIs, kpi{Label: v.label, Value: celsiusText(v.v.Avg), Sub: "en moyenne, " + celsiusText(v.v.Max) + " au plus haut", Icon: "pulse"})
			}
		}
		if v := all[0].Power; v != nil {
			d.KPIs = append(d.KPIs, kpi{Label: "Consommation", Value: wattsText(v.Avg), Sub: "en moyenne, " + kWhText(energy(points, p.Slice, s.Now())) + " sur les heures mesurées", Icon: "pulse"})
		}
		if v := all[0].Players; v != nil {
			d.KPIs = append(d.KPIs, kpi{Label: "Joueurs", Value: decimalText(v.Avg), Sub: "en moyenne, " + countText(v.Max) + " au plus haut", Icon: "users"})
		}
		if in, out := all[0].NetIn, all[0].NetOut; in != nil && out != nil {
			d.KPIs = append(d.KPIs, kpi{Label: "Réseau", Value: rateText(in.Avg + out.Avg), Sub: "reçu et envoyé, en moyenne", Icon: "globe"})
		}
	}
	avg := func(f func(metrics.Point) *metrics.Value) func(metrics.Point) *float64 {
		return func(p metrics.Point) *float64 {
			if v := f(p); v != nil {
				return &v.Avg
			}
			return nil
		}
	}
	peak := func(f func(metrics.Point) *metrics.Value) func(metrics.Point) *float64 {
		return func(p metrics.Point) *float64 {
			if v := f(p); v != nil {
				return &v.Max
			}
			return nil
		}
	}
	cpu := func(p metrics.Point) *metrics.Value { return p.CPU }
	for _, c := range []struct {
		title string
		unit  lineUnit
		list  []lineSeries
	}{
		{"Processeur", inPercent, []lineSeries{{Name: "Pic", Class: "peak", value: peak(cpu)}, {Name: "Moyenne", Class: "a", value: avg(cpu)}}},
		{"Mémoire et disque", inPercent, []lineSeries{{Name: "Mémoire", Class: "b", value: avg(func(p metrics.Point) *metrics.Value { return p.Memory })},
			{Name: "Disque", Class: "c", value: avg(func(p metrics.Point) *metrics.Value { return p.Disk })}}},
		{"Réseau", inBytes, []lineSeries{{Name: "Reçu", Class: "a", value: avg(func(p metrics.Point) *metrics.Value { return p.NetIn })},
			{Name: "Envoyé", Class: "c", value: avg(func(p metrics.Point) *metrics.Value { return p.NetOut })}}},
		{"Températures", inCelsius, []lineSeries{{Name: "Processeur", Class: "a", value: avg(func(p metrics.Point) *metrics.Value { return p.CPUTemp })},
			{Name: "Disque le plus chaud", Class: "c", value: avg(func(p metrics.Point) *metrics.Value { return p.DiskTemp })}}},
		{"Consommation électrique", inWatts, []lineSeries{{Name: "Pic", Class: "peak", value: peak(func(p metrics.Point) *metrics.Value { return p.Power })},
			{Name: "Moyenne", Class: "a", value: avg(func(p metrics.Point) *metrics.Value { return p.Power })}}},
		{"Joueurs", inCount, []lineSeries{{Name: "Pic", Class: "peak", value: peak(func(p metrics.Point) *metrics.Value { return p.Players })},
			{Name: "Moyenne", Class: "a", value: avg(func(p metrics.Point) *metrics.Value { return p.Players })}}},
	} {
		list := slices.DeleteFunc(c.list, func(l lineSeries) bool {
			return !slices.ContainsFunc(points, func(p metrics.Point) bool { return l.value(p) != nil })
		})
		if len(list) > 0 {
			d.Charts = append(d.Charts, usageChart{Title: c.title, Legend: list, Chart: s.drawLines(points, list, start, p, c.unit)})
		}
	}
	s.render(w, r, http.StatusOK, "performance_machine", view{Title: firstNonEmpty(m.Name, m.Ref.ID), Nav: "performance", Snapshot: snap,
		Crumbs: []crumb{{"Performances", performancePath}}, Data: d})
}

// energy adds up the consumption in kilowatt-hours, over the slices that were
// measured only.
func energy(points []metrics.Point, slice time.Duration, now time.Time) float64 {
	sum := 0.0
	for _, p := range points {
		if p.Power != nil {
			sum += p.Power.Avg / 1000 * min(slice, max(now.Sub(p.At), 0)).Hours()
		}
	}
	return sum
}

func wattsText(v float64) string { return num(int(math.Round(v))) + " W" }

func kWhText(v float64) string {
	if v >= 100 {
		return num(int(math.Round(v))) + " kWh"
	}
	return decimalText(v) + " kWh"
}

func kpiTone(v float64) string {
	if t := capacityTone(int(math.Round(v))); t != "ok" {
		return t
	}
	return ""
}

func pctText(v float64) string { return num(int(math.Round(v))) + " %" }

func countText(v float64) string { return num(int(math.Round(v))) }

// decimalText keeps one decimal of an average.
func decimalText(v float64) string {
	if r := math.Round(v*10) / 10; r != math.Trunc(r) {
		return strings.Replace(strconv.FormatFloat(r, 'f', 1, 64), ".", ",", 1)
	}
	return countText(v)
}

func rateText(v float64) string { return sizeLabel(int64(v)) + "/s" }

// --- chart ------------------------------------------------------------------------

// lineChart is a server-drawn SVG: values over time. A line stops where
// nothing was measured.
type lineChart struct {
	W, H, Left, Top, PlotH int
	Bottom, LabelY         int
	Ticks                  []chartTick
	Marks                  []lineMark
	Lines                  []linePath
	Dots                   []lineDot
	Slots                  []lineSlot
}

type lineUnit int

const (
	inPercent lineUnit = iota
	inBytes            // per second
	inCelsius
	inCount
	inWatts
)

type lineSeries struct {
	Name, Class string
	value       func(metrics.Point) *float64
}

type lineMark struct {
	X     int
	Label string
}

type linePath struct{ Class, Points string }

// lineDot is a measure alone between two gaps.
type lineDot struct {
	Class string
	X, Y  int
}

type lineSlot struct {
	X, W   int
	At     time.Time
	Values []lineValue
}

type lineValue struct{ Name, Text string }

func (s *Server) drawLines(points []metrics.Point, list []lineSeries, start time.Time, p usagePeriod, unit lineUnit) lineChart {
	c := lineChart{W: 960, H: 220, Left: 72, Top: 12}
	c.PlotH = c.H - c.Top - 30
	c.Bottom, c.LabelY = c.Top+c.PlotH, c.H-8
	top, step := int64(100), int64(25)
	label := func(v int64) string { return num(int(v)) + " %" }
	text := pctText
	if unit == inCelsius {
		step = 30
		top = 120
		label, text = func(v int64) string { return celsiusText(float64(v)) }, celsiusText
	}
	if unit == inBytes || unit == inCount || unit == inWatts {
		var hi float64
		for _, pt := range points {
			for _, l := range list {
				if v := l.value(pt); v != nil {
					hi = max(hi, *v)
				}
			}
		}
		if unit == inWatts {
			step = countStep(int64(math.Ceil(hi)))
			label, text = func(v int64) string { return wattsText(float64(v)) }, wattsText
		} else if unit == inCount {
			step = countStep(int64(math.Ceil(hi)))
			label, text = func(v int64) string { return num(int(v)) }, decimalText
		} else {
			step = byteStep(int64(math.Ceil(hi)))
			label, text = func(v int64) string { return rateText(float64(v)) }, rateText
		}
		top = max(ceilTo(int64(math.Ceil(hi)), step), step)
	}
	slots := int(p.Length / p.Slice)
	width := float64(c.W - c.Left)
	x := func(i int) int { return c.Left + int((float64(i)+0.5)/float64(slots)*width) }
	y := func(v float64) int { return c.Bottom - int(math.Round(v/float64(top)*float64(c.PlotH))) }
	for v := int64(0); v <= top; v += step {
		c.Ticks = append(c.Ticks, chartTick{Y: y(float64(v)), Label: label(v)})
	}
	index := func(t time.Time) int { return int(t.Sub(start) / p.Slice) }
	for _, l := range list {
		var run []string
		var lastX, lastY int
		last := -2
		flush := func() {
			switch {
			case len(run) == 1:
				c.Dots = append(c.Dots, lineDot{l.Class, lastX, lastY})
			case len(run) > 1:
				c.Lines = append(c.Lines, linePath{l.Class, strings.Join(run, " ")})
			}
			run = nil
		}
		for _, pt := range points {
			v := l.value(pt)
			if v == nil {
				continue
			}
			i := index(pt.At)
			if i != last+1 {
				flush()
			}
			last, lastX, lastY = i, x(i), y(*v)
			run = append(run, fmt.Sprintf("%d,%d", lastX, lastY))
		}
		flush()
	}
	for _, pt := range points {
		i := index(pt.At)
		sl := lineSlot{X: c.Left + int(float64(i)/float64(slots)*width), At: pt.At}
		sl.W = max(1, c.Left+int(float64(i+1)/float64(slots)*width)-sl.X)
		for _, l := range list {
			if v := l.value(pt); v != nil {
				sl.Values = append(sl.Values, lineValue{l.Name, text(*v)})
			}
		}
		if len(sl.Values) > 0 {
			c.Slots = append(c.Slots, sl)
		}
	}
	for _, at := range axisTimes(start.In(s.Loc), start.Add(p.Length), p.Length) {
		m := lineMark{X: c.Left + int(float64(at.Sub(start))/float64(p.Length)*width), Label: at.Format("02/01")}
		if p.Length <= 24*time.Hour {
			m.Label = at.Format("15:04")
		}
		if m.X-c.Left > 16 && c.W-m.X > 16 { // the label would be cut
			c.Marks = append(c.Marks, m)
		}
	}
	return c
}

// axisTimes are the round moments of a period, in the zone of start: every
// four hours, every day, every five days or every other month.
func axisTimes(start, end time.Time, length time.Duration) []time.Time {
	at := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
	next := func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
	switch {
	case length <= 24*time.Hour:
		next = func(t time.Time) time.Time {
			return time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+4, 0, 0, 0, t.Location())
		}
	case length > 60*24*time.Hour:
		at = time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, start.Location())
		next = func(t time.Time) time.Time { return t.AddDate(0, 2, 0) }
	case length > 7*24*time.Hour:
		next = func(t time.Time) time.Time { return t.AddDate(0, 0, 5) }
	}
	var out []time.Time
	for ; at.Before(end); at = next(at) {
		if !at.Before(start) {
			out = append(out, at)
		}
	}
	return out
}

// byteStep is a round step in binary units, for about four lines.
func byteStep(hi int64) int64 {
	step := int64(1)
	for step*4 < hi {
		step *= 2
	}
	return step
}

// countStep gives at most five lines, on round numbers.
func countStep(hi int64) int64 {
	for step := int64(1); ; step *= 10 {
		for _, k := range []int64{1, 2, 5} {
			if step*k*5 >= hi {
				return step * k
			}
		}
	}
}

// --- API ----------------------------------------------------------------------

type usageOut struct {
	metrics.Sample
	Stale    bool              `json:"stale"`    // no recent measure: the values are old
	Warnings []metrics.Warning `json:"warnings"` // short of something, or soon
}

func (s *Server) usageOut(x metrics.Sample, warnings []metrics.Warning) usageOut {
	return usageOut{x, s.Now().Sub(x.At) > 3*metrics.Every, warningsOf(warnings, x)}
}

type usageHistoryOut struct {
	Machine      usageOut        `json:"machine"`
	From         time.Time       `json:"from"`
	SliceSeconds int             `json:"slice_seconds"`
	Points       []metrics.Point `json:"points"`
}

func (s *Server) apiUsageDown(w http.ResponseWriter, r *http.Request, err error) {
	s.Logf("api: %s: %v", r.URL.Path, err)
	apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "mesures indisponibles")
}

func (s *Server) apiUsage(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	var list []metrics.Sample
	if ms, ok := s.Store.(metrics.Store); ok {
		var err error
		if list, err = ms.UsageNow(r.Context(), s.Now().Add(-24*time.Hour)); err != nil {
			s.apiUsageDown(w, r, err)
			return
		}
	}
	kind := r.URL.Query().Get("kind")
	list = slices.DeleteFunc(list, func(x metrics.Sample) bool { return kind != "" && x.Kind != kind })
	warnings := s.usageWarnings(r)
	pageOf(w, r, mapSlice(list, func(x metrics.Sample) usageOut { return s.usageOut(x, warnings) }))
}

func (s *Server) apiUsageOf(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	key := map[string]string{"": "", "24h": "24h", "7d": "7j", "30d": "30j", "1y": "1an"}
	k, ok := key[r.URL.Query().Get("period")]
	if !ok {
		apiFail(w, r, http.StatusBadRequest, "bad_request", "period : 24h, 7d, 30d ou 1y")
		return
	}
	p, _ := usagePeriodOf(k)
	m, points, found, err := s.usageOf(r, p)
	switch {
	case err != nil:
		s.apiUsageDown(w, r, err)
	case !found:
		apiFail(w, r, http.StatusNotFound, "not_found", "aucune mesure pour cette machine")
	default:
		if points == nil {
			points = []metrics.Point{}
		}
		writeAPI(w, r, http.StatusOK, usageHistoryOut{Machine: s.usageOut(m, s.usageWarnings(r)), From: usageStart(s.Now(), p), SliceSeconds: int(p.Slice / time.Second), Points: points})
	}
}
