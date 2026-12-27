package portal

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// What the servers consume, prepared by the console (tenant.Usage).

// usageOf gives the measures of the services of this view, by Service.ID. A
// failure hides them: the MongoDB account may date from before they existed.
func (s *Server) usageOf(ctx context.Context, customer string, view *tenant.View) map[string]tenant.Usage {
	out := map[string]tenant.Usage{}
	if view == nil {
		return out
	}
	list, err := s.Store.ClientUsage(ctx, customer)
	if err != nil {
		s.Logf("portal: measures (are the rights of deploy/mongo-portal.js up to date?): %v", err)
		return out
	}
	for _, u := range list {
		if _, ok := view.Service(u.Service); ok && s.Now().Before(u.ExpiresAt) {
			out[u.Service] = u
		}
	}
	return out
}

type usageData struct {
	tenant.Usage
	Service tenant.Service
	Period  string
	Periods []string
	Charts  []*protocol.Chart
	Alerts  []alertField // empty when the hoster does not offer them
	Mailed  bool         // warnings go by e-mail too
	CanMail bool
}

// alertField is a limit in the form; "" when there is none.
type alertField struct{ Kind, Label, Value string }

var alertLabels = map[string]string{tenant.AlertCPU: "Processeur", tenant.AlertMemory: "Mémoire", tenant.AlertDisk: "Disque"}

func (s *Server) serviceUsage(w http.ResponseWriter, r *http.Request, v *visit) {
	if v.view != nil {
		if sv, ok := v.view.Service(r.PathValue("id")); ok {
			d := usageData{Service: sv, Period: r.URL.Query().Get("periode")}
			for _, p := range tenant.UsagePeriods {
				d.Periods = append(d.Periods, p.Key)
			}
			if !slices.Contains(d.Periods, d.Period) {
				d.Period = d.Periods[0]
			}
			if d.Usage, ok = s.usageOf(r.Context(), v.access.Customer, v.view)[sv.ID]; ok {
				d.Charts = s.usageCharts(d.Usage, d.Period, s.langOf(r))
			}
			if v.set.UsageAlerts {
				limits := v.acc.AlertOf(sv.ID)
				for _, k := range tenant.AlertKinds {
					f := alertField{Kind: k, Label: alertLabels[k]}
					if n, ok := limits[k]; ok {
						f.Value = strconv.Itoa(n)
					}
					d.Alerts = append(d.Alerts, f)
				}
				d.CanMail, d.Mailed = s.mails(v.set), slices.Contains(v.acc.MailKinds, tenant.MailUsage)
			}
			s.render(w, r, http.StatusOK, "usage", v, page{Title: sv.Name, Literal: true, Nav: "statistics", Data: d})
			return
		}
	}
	s.render(w, r, http.StatusNotFound, "error", v, page{Title: "Page introuvable", Nav: "statistics", Data: "Ce service n'existe pas, ou n'est pas compris dans votre accès."})
}

func (s *Server) usageCharts(u tenant.Usage, period, lang string) []*protocol.Chart {
	i := slices.IndexFunc(tenant.UsagePeriods, func(p tenant.UsagePeriod) bool { return p.Key == period })
	c := u.Curve(period)
	if i < 0 || c == nil {
		return nil
	}
	p := tenant.UsagePeriods[i]
	slots := int(p.Length / p.Slice)
	format := "15:04"
	if p.Length > 24*time.Hour {
		format = "02/01 15:04"
	}
	if p.Slice > 24*time.Hour {
		format = "02/01/06"
	}
	labels, at := make([]string, slots), make([]*metrics.Point, slots)
	for i := range labels {
		labels[i] = c.Start.Add(time.Duration(i) * p.Slice).In(s.Loc).Format(format)
	}
	for i := range c.Points {
		if k := int(c.Points[i].At.Sub(c.Start) / p.Slice); k >= 0 && k < slots {
			at[k] = &c.Points[i]
		}
	}
	type line struct {
		name string
		get  func(*metrics.Point) *metrics.Value
		peak bool
	}
	draw := func(title, unit string, scale float64, lines ...line) *protocol.Chart {
		ch := &protocol.Chart{Kind: protocol.ChartLines, Title: translate(lang, title), Unit: unit, Labels: labels}
		for _, l := range lines {
			values, any := make([]*float64, slots), false
			for k, pt := range at {
				if pt == nil || l.get(pt) == nil {
					continue
				}
				x := l.get(pt).Avg
				if l.peak {
					x = l.get(pt).Max
				}
				x = math.Round(x/scale*10) / 10
				values[k], any = &x, true
			}
			if any {
				ch.Series = append(ch.Series, protocol.ChartSeries{Name: translate(lang, l.name), Values: values})
			}
		}
		return ch
	}
	in, out := func(p *metrics.Point) *metrics.Value { return p.NetIn }, func(p *metrics.Point) *metrics.Value { return p.NetOut }
	unit, scale := translate(lang, "Ko/s"), 1024.0
	if slices.ContainsFunc(c.Points, func(p metrics.Point) bool {
		return p.NetIn != nil && p.NetIn.Avg >= 1<<20 || p.NetOut != nil && p.NetOut.Avg >= 1<<20
	}) {
		unit, scale = translate(lang, "Mo/s"), 1<<20
	}
	cpu := func(p *metrics.Point) *metrics.Value { return p.CPU }
	players := func(p *metrics.Point) *metrics.Value { return p.Players }
	charts := []*protocol.Chart{
		draw("Processeur", "%", 1, line{"Moyenne", cpu, false}, line{"Pic", cpu, true}),
		draw("Mémoire et disque", "%", 1, line{"Mémoire", func(p *metrics.Point) *metrics.Value { return p.Memory }, false}, line{"Disque", func(p *metrics.Point) *metrics.Value { return p.Disk }, false}),
		draw("Joueurs", "", 1, line{"Pic", players, true}, line{"Moyenne", players, false}),
		draw("Réseau", unit, scale, line{"Reçu", in, false}, line{"Envoyé", out, false}),
	}
	return slices.DeleteFunc(charts, func(c *protocol.Chart) bool { return len(c.Series) == 0 })
}

// --- API ----------------------------------------------------------------------

type apiUsage struct {
	Service      string          `json:"service"`
	MeasuredAt   time.Time       `json:"measured_at"`
	CPU          *float64        `json:"cpu_pct"`
	Memory       *float64        `json:"memory_pct"`
	Disk         *float64        `json:"disk_pct"`
	MemoryUsed   int64           `json:"memory_used_bytes,omitempty"`
	MemoryTotal  int64           `json:"memory_total_bytes,omitempty"`
	DiskUsed     int64           `json:"disk_used_bytes,omitempty"`
	DiskTotal    int64           `json:"disk_total_bytes,omitempty"`
	Players      *float64        `json:"players"`
	PlayersMax   int             `json:"players_max,omitempty"`
	From         time.Time       `json:"from"`
	SliceSeconds int             `json:"slice_seconds"`
	Points       []metrics.Point `json:"points"`
}

func (s *Server) apiServiceUsage(w http.ResponseWriter, r *http.Request, c *apiCall) {
	key := r.URL.Query().Get("period")
	if key == "" {
		key = tenant.UsagePeriods[0].Key
	}
	i := slices.IndexFunc(tenant.UsagePeriods, func(p tenant.UsagePeriod) bool { return p.Key == key })
	if i < 0 {
		refuse(w, http.StatusBadRequest, "bad_request", "period: 24h, 7d, 30d or 1y")
		return
	}
	u, ok := s.usageOf(r.Context(), c.access.Customer, c.view)[r.PathValue("id")]
	curve := u.Curve(key)
	if !ok || curve == nil {
		refuse(w, http.StatusNotFound, "not_found", "unknown service, or no measure of its server")
		return
	}
	reply(w, c, apiUsage{u.Service, u.At, u.CPU, u.Memory, u.Disk, u.MemoryUsed, u.MemoryTotal, u.DiskUsed, u.DiskTotal, u.Players, u.PlayersMax,
		curve.Start, int(tenant.UsagePeriods[i].Slice / time.Second), append([]metrics.Point{}, curve.Points...)}, withoutCount(u)...)
}

// withoutCount names the players among what is not measured, unless one of
// these servers has its own counted.
func withoutCount(list ...tenant.Usage) []string {
	if slices.ContainsFunc(list, tenant.Usage.CountsPlayers) {
		return nil
	}
	return []string{"players"}
}
