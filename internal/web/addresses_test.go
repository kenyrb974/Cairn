package web

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

func mustRange(t testing.TB, s *Server, name, prefix string) string {
	t.Helper()
	id, err := s.Settings.SaveRange(t.Context(), "", settings.IPRange{Name: name, Prefix: netip.MustParsePrefix(prefix), Gateway: netip.MustParsePrefix(prefix).Addr().Next()}, 0, "keny")
	if err != nil {
		t.Fatal(err)
	}
	return rangesPath + "/" + id
}

// Declare a range, reserve in it, meet the refusals, release, remove.
func TestReserveAnAddress(t *testing.T) {
	s, st, b := settingsBrowser(t)
	if _, body := b.get(addressesPath); !strings.Contains(body, "Aucune plage") || !strings.Contains(body, "203.0.113.0/24") {
		t.Error("the empty page must propose the network seen in the inventory")
	}
	res, body := b.post(rangesPath+"/nouvelle", rangesPath+"/nouvelle", url.Values{"name": {"Paris"}, "prefix": {"203.0.113.0/24"}, "gateway": {"203.0.113.1"}})
	page := res.Header.Get("Location")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(page, rangesPath+"/") {
		t.Fatalf("range: %d %s", res.StatusCode, body)
	}
	if _, body = b.get(page); !strings.Contains(body, "ip=203.0.113.2\"") || !strings.Contains(body, "survie-alice") && !strings.Contains(body, "Passerelle") {
		t.Error("range page: next free address or gateway missing")
	}
	if _, body = b.get(page + "?q=alice"); !strings.Contains(body, "survie-alice") || !strings.Contains(body, "Alice Martin") {
		t.Error("the user of 203.0.113.10 is not shown")
	}

	post := func(v url.Values) (int, string) {
		t.Helper()
		res, body := b.post(reservePath, reservePath, v)
		return res.StatusCode, body
	}
	bob := "clientxcms:main:2"
	if code, body := post(url.Values{"ip": {"203.0.113.2"}, "label": {"VPS commandé"}, "customer": {bob}, "until": {"2026-12-13"}}); code != 303 {
		t.Fatalf("reserve: %d %s", code, body)
	}
	for name, c := range map[string]struct {
		v    url.Values
		want string
	}{
		"twice":    {url.Values{"ip": {"203.0.113.2"}, "label": {"x"}}, "déjà réservée"},
		"in use":   {url.Values{"ip": {"203.0.113.10"}, "label": {"x"}, "customer": {bob}}, "déjà utilisée"},
		"gateway":  {url.Values{"ip": {"203.0.113.1"}, "label": {"x"}}, "passerelle"},
		"outside":  {url.Values{"ip": {"198.51.100.4"}, "label": {"x"}}, "aucune de tes plages"},
		"garbage":  {url.Values{"ip": {"203.0.113"}, "label": {"x"}}, "illisible"},
		"customer": {url.Values{"ip": {"203.0.113.3"}, "label": {"x"}, "customer": {"clientxcms:main:99"}}, "n&#39;existe plus"},
		"date":     {url.Values{"ip": {"203.0.113.3"}, "label": {"x"}, "until": {"demain"}}, "date"},
	} {
		if code, body := post(c.v); code != 422 || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d, or no %q", name, code, c.want)
		}
	}
	// For the customer who already uses it, it is fine.
	if code, _ := post(url.Values{"ip": {"203.0.113.10"}, "label": {"IP d'Alice"}, "customer": {"clientxcms:main:1"}}); code != 303 {
		t.Errorf("own address: %d", code)
	}

	// Found by address, by reason and by customer.
	for _, q := range []string{"203.0.113.2", "vps command", "bob@", "203.0.113.0/30"} {
		if _, body := b.get("/recherche?q=" + url.QueryEscape(q)); q != "bob@" && !strings.Contains(body, "VPS commandé") {
			t.Errorf("search %q misses the reservation", q)
		}
	}
	if _, body := b.get("/recherche?q=Bob+Leroy"); !strings.Contains(body, "VPS commandé") {
		t.Error("not found by its customer")
	}
	// Two days later the reservation is over, and the address is offered again.
	now := s.Now()
	s.Now = func() time.Time { return now.AddDate(0, 0, 2) }
	b.login("keny", testPassword)
	if _, body := b.get(addressesPath); !strings.Contains(body, "Réservations terminées") {
		t.Error("the end of the reservation is not shown")
	}
	if _, body := b.get(page); !strings.Contains(body, "reserver?ip=203.0.113.2\"") {
		t.Error("not free again")
	}

	b.post(reservePath, releasePath, url.Values{"ip": {"203.0.113.2"}})
	if len(s.Settings.State().Reservations) != 2 {
		t.Error("released without confirmation")
	}
	b.post(page, page+"/retirer", url.Values{"confirm": {"1"}})
	if len(s.Settings.State().Ranges) != 1 {
		t.Error("a range with reservations was removed")
	}
	for _, ip := range []string{"203.0.113.2", "203.0.113.10"} {
		b.post(reservePath, releasePath, url.Values{"ip": {ip}, "confirm": {"1"}})
	}
	b.post(page+"/modifier", page+"/retirer", url.Values{"confirm": {"1"}})
	if x := s.Settings.State(); len(x.Reservations)+len(x.Ranges) != 0 {
		t.Error("something stays")
	}
	log := auditText(t, st)
	for _, act := range []string{"ip.range", "ip.reserve", "ip.release", "ip.range.remove"} {
		if !strings.Contains(log, act) {
			t.Errorf("%s not audited", act)
		}
	}
}

// A conflict shows on the page and among the anomalies.
func TestAddressConflictIsShown(t *testing.T) {
	s, _, b := settingsBrowser(t)
	page := mustRange(t, s, "Paris", "203.0.113.0/24")
	if _, err := s.Settings.SaveService(t.Context(), "", settings.ManualService{Name: "VPS de David", Customer: "clientxcms:main:4", Status: "active",
		IPs: []netip.Addr{netip.MustParseAddr("203.0.113.10")}}, 0, "keny"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{addressesPath, page} {
		if _, body := b.get(p); !strings.Contains(body, "Deux clients différents ont cette adresse") || !strings.Contains(body, "VPS de David") || !strings.Contains(body, "survie-alice") {
			t.Errorf("%s: conflict missing", p)
		}
	}
	if _, body := b.get("/anomalies?code=D14"); !strings.Contains(body, "/recherche?q=203.0.113.10") {
		t.Error("anomaly missing")
	}
}

// The technician reserves without seeing the customers, and does not erase
// the one that was chosen.
func TestReserveWithoutCustomers(t *testing.T) {
	s, st, b := settingsBrowser(t)
	mustRange(t, s, "Paris", "203.0.113.0/24")
	ip := netip.MustParseAddr("203.0.113.50")
	if err := s.Settings.Reserve(t.Context(), ip, settings.IPReservation{Label: "VPS", Customer: "clientxcms:main:2"}, 0, "keny"); err != nil {
		t.Fatal(err)
	}
	addUser(t, st, "tech", store.RoleTech)
	tech := &browser{t: t, h: b.h}
	tech.login("tech", testPassword)
	form := reservePath + "?ip=203.0.113.50"
	if res, body := tech.get(form); res.StatusCode != 200 || strings.Contains(body, `name="customer"`) {
		t.Errorf("form: %d, or lists the customers", res.StatusCode)
	}
	if res, _ := tech.post(form, reservePath, url.Values{"ip": {ip.String()}, "label": {"VPS 2"}, "version": {"1"}}); res.StatusCode != 303 {
		t.Fatalf("save: %d", res.StatusCode)
	}
	if e, _ := s.Settings.State().Reservation(ip); e.V.Label != "VPS 2" || e.V.Customer != "clientxcms:main:2" {
		t.Errorf("reservation: %+v", e.V)
	}
	if _, body := tech.get("/recherche?q=Bob+Leroy"); strings.Contains(body, "VPS 2") {
		t.Error("the search tells who is behind a customer's name")
	}
}

// A whole /8 or /64 answers at once, and lists only what is known.
func TestLargeRanges(t *testing.T) {
	s, _, b := settingsBrowser(t)
	for name, prefix := range map[string]string{"dix": "10.0.0.0/8", "six": "2001:db8::/64"} {
		page := mustRange(t, s, name, prefix)
		if res, body := b.get(page); res.StatusCode != 200 || !strings.Contains(body, "Cette plage est grande") {
			t.Errorf("%s: %d", prefix, res.StatusCode)
		}
	}
	if res, body := b.get(addressesPath); res.StatusCode != 200 || !strings.Contains(body, "Trop grande pour être comptée") {
		t.Error("list")
	}
}

func TestAddressesInEnglish(t *testing.T) {
	s, _, b := settingsBrowser(t)
	page := mustRange(t, s, "Main", "203.0.113.0/24")
	if err := s.Settings.Reserve(t.Context(), netip.MustParseAddr("203.0.113.9"), settings.IPReservation{Label: "router"}, 0, "keny"); err != nil {
		t.Fatal(err)
	}
	s.Lang = "en"
	for _, p := range []string{addressesPath, page, page + "/modifier", rangesPath + "/nouvelle", reservePath + "?ip=203.0.113.9", reservePath + "?ip=203.0.113.10"} {
		_, body := b.get(p)
		for _, l := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if l = strings.TrimSpace(l); isFrench(l) {
				t.Errorf("%s: French left: %q", p, l)
			}
		}
	}
}
