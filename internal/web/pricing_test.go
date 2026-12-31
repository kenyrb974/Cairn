package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/finance"
)

// The form keeps every price setting, and saving tells which calculated
// prices moved.
func TestPricingSettings(t *testing.T) {
	s, st, _, _ := liveServer(t)
	withConsoleSettings(t, s, st)
	b := &browser{t: t, h: handler(t, s)}
	b.login("keny", testPassword)
	form := func() url.Values {
		return url.Values{"activity": {"bic_services"}, "creation": {"2026-01-10"}, "acre_rate": {"10,6"}, "acre_until": {"2027-06-30"}, "variable": {"1"},
			"margin": {"30"}, "payment_fee": {"0,20"}, "rounding": {"49_99"},
			"node_name": {"eu1", ""}, "node_rent": {"50", ""}, "node_capacity": {"60", ""},
			"offer_name": {"Minecraft 6", "FiveM", ""}, "offer_node": {"eu1", "eu1", ""}, "offer_size": {"6", "8", ""},
			"offer_mode": {"calculated", "", ""}, "offer_price": {"", "9,99", ""}, "offer_margin": {"", "0", ""}, "offer_extra": {"", "1", ""}, "offer_category": {"", "Jeux", ""}}
	}
	if res, body := b.post(financePath, financePath, form()); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", res.StatusCode, body)
	}
	f, err := s.Settings.Finance()
	if err != nil {
		t.Fatal(err)
	}
	if o := f.Offers[1]; o.Size != 8 || o.Extra != 100 || o.Category != "Jeux" || o.Margin == nil || *o.Margin != 0 || o.Price != 999 {
		t.Errorf("offer: %+v", o)
	}
	again, err := financeFromForm(financeValues(f), nil)
	if err != nil || again.Pricing == nil || *again.Pricing != *f.Pricing || again.Nodes[0].Capacity != 60 || again.Offers[0].PriceMode != finance.PriceCalculated {
		t.Errorf("the form does not give the settings back: %+v, %v", again, err)
	}
	if _, body := b.get("/facturation/prix"); !strings.Contains(body, "7,99 €") || !strings.Contains(body, "avant arrondi 7,58 €") {
		t.Error("calculated price missing")
	}

	// A lower ACRE moves the calculated price, and the console says so.
	v := form()
	v.Set("acre_rate", "15,9")
	v.Set("version", "1")
	if res, body := b.post(financePath, financePath, v); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("second save: %d\n%s", res.StatusCode, body)
	}
	if _, body := b.get("/facturation/prix"); !strings.Contains(body, "Minecraft 6 passe de 7,99 € à 8,49 €.") || strings.Contains(body, "FiveM passe") {
		t.Error("price change not announced")
	}

	for name, change := range map[string]func(url.Values){
		"besoin de la marge":    func(v url.Values) { v.Del("margin"); v.Del("payment_fee") },
		"taille de l&#39;offre": func(v url.Values) { v["offer_size"][0] = "" },
		"taille en Go":          func(v url.Values) { v["node_capacity"][0] = "NaN" },
		"marge est illisible":   func(v url.Values) { v.Set("margin", "-3") },
	} {
		v := form()
		change(v)
		if res, body := b.post(financePath, financePath, v); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, name) {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
}

// A trial shows other prices and saves nothing.
func TestPriceTrial(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	_, before := get(t, h, "/facturation/prix")
	if _, body := get(t, h, "/facturation/prix?marge=200&taux=50"); !strings.Contains(body, "Ceci est un essai") || body == before {
		t.Error("no trial")
	}
	for _, q := range []string{"marge=-1", "marge=NaN", "taux=101", "taux=abc"} {
		if res, body := get(t, h, "/facturation/prix?"+q); res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Essai refusé") {
			t.Errorf("%s: %d", q, res.StatusCode)
		}
	}
	if _, body := get(t, h, "/facturation/prix"); body != before {
		t.Error("a trial changed the prices")
	}
}
