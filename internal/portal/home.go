package portal

import (
	"net/http"
	"slices"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// The first page: what needs the customer, then their services. It shows
// nothing that another page of the same access does not.

const (
	homeNotices  = 5
	homeServices = 6
)

type homeData struct {
	Notices  []notice // what is not over
	More     int      // how many are left out
	Readable bool     // false: silence proves nothing
	Stats    stats
	LastOK   *time.Time       // newest good backup of all
	Services []tenant.Service // those with a problem first
	Rest     bool             // there are others

	Blocks []extensionData

	CanServices, CanBackups bool
}

func (s *Server) home(w http.ResponseWriter, r *http.Request, v *visit) {
	all, err := s.notices(r.Context(), v)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	d := homeData{Readable: v.view != nil && !v.view.Partial, CanServices: v.access.Can(tenant.SecServices), CanBackups: v.access.Can(tenant.SecBackups)}
	slices.SortStableFunc(all, func(a, b notice) int { return toneRank(a) - toneRank(b) })
	for _, n := range all {
		if n.Tone == "ok" {
			continue
		}
		if len(d.Notices) == homeNotices {
			d.More++
			continue
		}
		d.Notices = append(d.Notices, n)
	}
	if d.CanServices || d.CanBackups {
		d.Stats = statsOf(v.list(), s.Now())
	}
	if d.CanBackups {
		for _, sv := range v.list() {
			if at := sv.Backups.LastOK; at != nil && (d.LastOK == nil || at.After(*d.LastOK)) {
				d.LastOK = at
			}
		}
	}
	if d.CanServices {
		d.Services = slices.Clone(v.list())
		slices.SortStableFunc(d.Services, func(a, b tenant.Service) int { return homeRank(a) - homeRank(b) })
		if len(d.Services) > homeServices {
			d.Services, d.Rest = d.Services[:homeServices], true
		}
	}
	d.Blocks = s.extensionBlocks(r.Context(), v, s.langOf(r))
	s.render(w, r, http.StatusOK, "home", v, page{Title: "Accueil", Desc: "L'essentiel de vos services, d'un coup d'œil.", Nav: "home", Data: d})
}

// toneRank: problems before announcements.
func toneRank(n notice) int {
	switch n.Tone {
	case "bad":
		return 0
	case "warn":
		return 1
	}
	return 2
}

// homeRank: stopped services, then running ones, then those of the past.
func homeRank(sv tenant.Service) int {
	switch sv.Status {
	case core.StatusSuspended, core.StatusExpired:
		return 0
	case core.StatusCancelled:
		return 2
	}
	return 1
}
