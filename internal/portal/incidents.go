package portal

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The public incidents and maintenances that reach the services of a
// customer. The machines behind them are never shown.

const (
	incidentsKey  = "incidents"
	incidentsPath = "/incidents"
	incidentKeep  = 90 * 24 * time.Hour
)

type incidentRow struct {
	ID, Title, Body string // written by the hoster
	Kind            string // label
	State, Tone     string
	Impact          string // label, "" for a maintenance
	Open            bool   // in progress, or to come
	Start           time.Time
	End             *time.Time // planned when it is not over
	Services        []tenant.Service
	Updates         []incidentUpdate // newest first

	notice status.Notice
}

type incidentUpdate struct {
	At          time.Time
	Stage, Body string
}

// Last is what was said most recently, nil when nothing followed.
func (i incidentRow) Last() *incidentUpdate {
	if len(i.Updates) == 0 {
		return nil
	}
	return &i.Updates[0]
}

var stageLabels = map[status.Stage]string{
	status.Investigating: "En cours d'analyse",
	status.Identified:    "Cause identifiée",
	status.Monitoring:    "Sous surveillance",
	status.Resolved:      "Résolu",
}

// hitBy lists the services of this visit that a notice reaches. nil for an
// announcement, or when the hoster does not say it.
func hitBy(v *visit, n status.Notice) []tenant.Service {
	if !v.set.Incidents || n.Kind == status.KindAnnouncement || !v.access.Can(tenant.SecServices) {
		return nil
	}
	return v.view.Hit(n.Machines, n.End())
}

func serviceNames(list []tenant.Service) string {
	names := make([]string, len(list))
	for i, sv := range list {
		names[i] = sv.Name
	}
	return strings.Join(names, ", ")
}

func serviceIDs(list []tenant.Service) []string {
	var out []string
	for _, sv := range list {
		out = append(out, sv.ID)
	}
	return out
}

// incidentsOf lists those of a visit, of one service when it is given:
// what is not over first, then the newest.
func (s *Server) incidentsOf(ctx context.Context, v *visit, service string) ([]incidentRow, error) {
	if !v.set.Incidents || !v.access.Can(tenant.SecServices) {
		return nil, nil
	}
	p, err := s.Store.StatusPage(ctx)
	if err != nil || !p.Public {
		return nil, err
	}
	all, err := s.Store.Notices(ctx)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	var out []incidentRow
	for _, n := range all {
		phase := n.Phase(now)
		if !n.Public || phase == status.Cancelled || phase == status.Finished && now.Sub(*n.End()) > incidentKeep {
			continue
		}
		hit := hitBy(v, n)
		if len(hit) == 0 || service != "" && !slices.ContainsFunc(hit, func(sv tenant.Service) bool { return sv.ID == service }) {
			continue
		}
		out = append(out, incident(n, phase, hit))
	}
	slices.SortStableFunc(out, func(a, b incidentRow) int {
		if a.Open != b.Open {
			if a.Open {
				return -1
			}
			return 1
		}
		return b.Start.Compare(a.Start)
	})
	return out, nil
}

func incident(n status.Notice, phase status.Phase, hit []tenant.Service) incidentRow {
	row := incidentRow{ID: n.ID, Title: n.Title, Body: n.Body, Open: phase != status.Finished, Start: n.StartsAt, End: n.End(), Services: hit, notice: n}
	for _, u := range slices.Backward(n.Updates) {
		row.Updates = append(row.Updates, incidentUpdate{u.At, stageLabels[u.Stage], u.Body})
	}
	if n.Kind == status.KindMaintenance {
		row.Kind, row.State, row.Tone = "Maintenance", "En cours", "warn"
		switch phase {
		case status.Scheduled:
			row.State, row.Tone = "Prévue", "info"
		case status.Finished:
			row.State, row.Tone = "Terminée", "ok"
		}
		return row
	}
	row.Kind, row.State, row.Tone, row.Impact = "Incident", stageLabels[n.Stage], "warn", "Perturbation"
	if n.Impact == status.Down {
		row.Tone, row.Impact = "bad", "Panne"
	}
	if phase == status.Finished {
		row.State, row.Tone = stageLabels[status.Resolved], "ok"
	}
	return row
}

type incidentsData struct {
	Rows     []incidentRow
	Readable bool // false: silence proves nothing
}

func (s *Server) incidents(w http.ResponseWriter, r *http.Request, v *visit) {
	if !v.set.Incidents {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	rows, err := s.incidentsOf(r.Context(), v, "")
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	s.render(w, r, http.StatusOK, "incidents", v, page{Title: "Incidents", Desc: "Les incidents et les maintenances qui touchent vos services, et leur suivi.", Nav: incidentsKey,
		Data: incidentsData{rows, v.view != nil && !v.view.Partial}})
}

type apiIncident struct {
	ID       string              `json:"id"`
	Kind     status.Kind         `json:"kind"`
	Title    string              `json:"title"`
	Body     string              `json:"body,omitempty"`
	Open     bool                `json:"open"`
	Impact   status.State        `json:"impact,omitempty"`
	Stage    status.Stage        `json:"stage,omitempty"`
	Start    time.Time           `json:"starts_at"`
	End      *time.Time          `json:"ends_at,omitempty"`
	Services []string            `json:"services"`
	Updates  []apiIncidentUpdate `json:"updates"`
}

type apiIncidentUpdate struct {
	At    time.Time    `json:"at"`
	Stage status.Stage `json:"stage,omitempty"`
	Body  string       `json:"body"`
}

func (s *Server) apiIncidents(w http.ResponseWriter, r *http.Request, c *apiCall) {
	if !c.set.Incidents {
		refuse(w, http.StatusNotFound, "not_found", "the hoster does not tell which services an incident reaches")
		return
	}
	rows, err := s.incidentsOf(r.Context(), &visit{set: c.set, access: c.access, view: c.view}, "")
	if err != nil {
		s.Logf("portal: api: %v", err)
		refuse(w, http.StatusServiceUnavailable, "unavailable", "try again later")
		return
	}
	out := []apiIncident{}
	for _, x := range rows {
		n := x.notice
		i := apiIncident{n.ID, n.Kind, n.Title, n.Body, x.Open, n.Impact, n.Stage, x.Start, x.End, serviceIDs(x.Services), []apiIncidentUpdate{}}
		for _, u := range n.Updates { // without who wrote them
			i.Updates = append(i.Updates, apiIncidentUpdate{u.At, u.Stage, u.Body})
		}
		out = append(out, i)
	}
	reply(w, c, out)
}
