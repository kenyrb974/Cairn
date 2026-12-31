package web

import (
	"cmp"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"

	"github.com/kenyrb974/cairn/internal/finance"
)

// What each offer, category and service really leaves, its share of the
// machine paid. The computing is in finance.ByOffer.

const offerProfitPath = "/facturation/par-offre"

type offerRow struct {
	finance.GroupResult
	URL string
	Pct string // left, over what is paid
}

type offerService struct {
	finance.ServiceResult
	URL string
}

type offerProfitData struct {
	Problem, Hint string
	Setup         bool
	KPIs          []kpi
	Rows          []offerRow
	Categories    []offerRow
	Unsold        []finance.Unsold
	Unshared      int
	One           *offerRow
	Services      []offerService
}

func marginText(e finance.Earned) string {
	if e.Income <= 0 {
		return "—"
	}
	return fmt.Sprintf("%d %%", int(math.Round(float64(e.Net)*100/float64(e.Income))))
}

func (s *Server) offerResults(w http.ResponseWriter, r *http.Request) {
	inv, snap, err := s.loadInventory(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var d offerProfitData
	title := "Par offre"
	show := func() {
		s.render(w, r, http.StatusOK, "offerprofit", view{Title: title, Nav: "offers", Snapshot: snap, Data: d})
	}
	b, err := s.loadBilling(r.Context(), inv)
	if err != nil {
		var ok bool
		if d.Problem, d.Hint, ok = financeProblem(err); !ok {
			s.fail(w, r, err)
			return
		}
		d.Setup = s.Settings != nil
		show()
		return
	}
	rep := finance.ByOffer(b.Inv, b.Settings, b.Subs, s.today())
	rows := func(list []finance.GroupResult) (out []offerRow) {
		for _, g := range list {
			out = append(out, offerRow{GroupResult: g, Pct: marginText(g.Earned), URL: offerProfitPath + "?" + url.Values{"offre": {g.Offer}}.Encode()})
		}
		return out
	}
	d.Rows, d.Unsold = rows(rep.Offers), rep.Unsold
	if q := r.URL.Query(); q.Has("offre") {
		i := slices.IndexFunc(d.Rows, func(x offerRow) bool { return x.Offer == q.Get("offre") })
		if i < 0 {
			s.notFound(w, r)
			return
		}
		d.One, title = &d.Rows[i], cmp.Or(d.Rows[i].Offer, "Sans offre connue")
		for _, x := range rep.Services {
			if x.Offer == d.One.Offer {
				x.Name = cmp.Or(x.Name, x.Service)
				d.Services = append(d.Services, offerService{x, servicesPath + "/" + url.PathEscape(x.Service)})
			}
		}
		show()
		return
	}
	// Without any category, the table would say the total once more.
	if len(rep.Categories) > 1 || len(rep.Categories) == 1 && rep.Categories[0].Category != "" {
		d.Categories = rows(rep.Categories)
	}
	losing := 0
	for _, g := range rep.Offers {
		if g.Net < 0 {
			losing++
		}
		d.Unshared += g.Unshared
	}
	var unsold finance.Cents
	for _, u := range rep.Unsold {
		if u.Unshared == 0 { // else nobody knows what is really unsold
			unsold += u.Cost
		}
	}
	total := kpi{Label: "Tes services te laissent", Value: rep.Total.Net.String(), Sub: "par mois, leur part des machines payée", Icon: "chart", Tone: "ok"}
	if rep.Total.Net < 0 {
		total.Tone = "bad"
	}
	lose := kpi{Label: "Offres qui perdent de l'argent", Value: num(losing), Sub: fmt.Sprintf("sur %d", len(rep.Offers)), Icon: "alert"}
	if losing > 0 {
		lose.Tone = "warn"
	}
	d.KPIs = []kpi{total, {Label: "Place non vendue", Value: unsold.String(), Sub: "par mois, payée pour rien", Icon: "cpu"}, lose}
	show()
}

func (s *Server) apiOfferResults(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	if b := s.apiBilling(w, r); b != nil {
		writeAPI(w, r, http.StatusOK, finance.ByOffer(b.Inv, b.Settings, b.Subs, s.today()))
	}
}
