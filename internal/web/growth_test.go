package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/growth"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// demoGrowth invents a year of marks for the demo hoster: 1 to 4 are its
// customers of today, the others came and left. One month was not read.
func demoGrowth(t testing.TB, st *memory.Store, now time.Time) {
	t.Helper()
	month := time.Date(now.Year(), now.Month(), 1, 12, 0, 0, 0, time.UTC)
	stay := []struct {
		id       string
		from, to int // months ago
	}{{"1", 22, 0}, {"2", 13, 0}, {"3", 7, 0}, {"4", 2, 0}, {"51", 15, 9}, {"52", 12, 11}, {"53", 11, 6}, {"54", 10, 3}, {"55", 8, 5}, {"56", 6, 1}, {"57", 5, 2}, {"58", 4, 1}, {"59", 3, 1}}
	for ago := 13; ago > 0; ago-- {
		if ago == 8 {
			continue
		}
		at := month.AddDate(0, 1-ago, 0).Add(-13 * time.Hour) // the last evening of that month
		m := growth.Mark{Month: at.Format("2006-01"), Source: "clientxcms:main", TakenAt: at}
		for _, c := range stay {
			if c.from >= ago && c.to < ago {
				it := growth.Item{ID: c.id, Since: month.AddDate(0, -c.from, 3)}
				m.Customers = append(m.Customers, it)
				if c.to == 0 {
					it.ID = "10" + c.id // the services of demoInventory
				}
				m.Services = append(m.Services, it)
			}
		}
		if err := st.SaveGrowthMark(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGrowthPage(t *testing.T) {
	s, st := demoServer(t)
	demoGrowth(t, st, demoNow)
	h := handler(t, s)
	for _, q := range []string{"", "?months=6", "?months=24", "?months=x"} {
		res, body := get(t, h, "/facturation/croissance"+q)
		if res.StatusCode != http.StatusOK || strings.Contains(body, "<script") {
			t.Errorf("%s: status %d", q, res.StatusCode)
		}
		for _, want := range []string{"Clients arrivés et partis", "Renouvellements", "Revenu récurrent", "Derniers départs", "bar-loss", "bar-turnover"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing %q", q, want)
			}
		}
	}
	s.Lang = "en"
	h = handler(t, s)
	for _, q := range []string{"", "?months=24"} {
		_, body := get(t, h, "/facturation/croissance"+q)
		if !strings.Contains(body, "Customers who came and left") {
			t.Error("not in English")
		}
		for _, line := range strings.Split(tagRe.ReplaceAllString(body, "\n"), "\n") {
			if isFrench(line) {
				t.Errorf("%s: French left: %q", q, strings.TrimSpace(line))
			}
		}
	}
}

// What was never counted is said, not invented.
func TestGrowthBeginnings(t *testing.T) {
	if _, body := get(t, handler(t, &Server{Store: memory.New(), Version: "test"}), "/facturation/croissance"); !strings.Contains(body, "Aucun relevé de clients") {
		t.Error("empty store")
	}
	s, _ := demoServer(t)
	_, body := get(t, handler(t, s), "/facturation/croissance")
	for _, want := range []string{"depuis déc. 2026", "à partir du mois suivant", "au moins deux mois relevés"} {
		if !strings.Contains(body, want) {
			t.Errorf("one month: missing %q", want)
		}
	}
}

func TestGrowthAmountsNeedFinance(t *testing.T) {
	s, st, _, h := liveServer(t)
	demoGrowth(t, st, s.Now())
	for role, sees := range map[string]bool{store.RoleCEO: true, store.RoleAccountant: true, store.RoleStaff: false} {
		addUser(t, st, "g-"+role, role)
		b := &browser{t: t, h: h}
		b.login("g-"+role, testPassword)
		_, body := b.get("/facturation/croissance")
		if !strings.Contains(body, "Mois par mois") {
			t.Errorf("%s: page missing", role)
		}
		if got := strings.Contains(body, "€") || strings.Contains(body, "Revenu"); got != sees {
			t.Errorf("%s: amounts shown = %v, want %v", role, got, sees)
		}
	}
}

func TestRecordGrowth(t *testing.T) {
	s, st := demoServer(t)
	handler(t, s) // sets the defaults
	old := demoInventory()
	old.CollectedAt = demoNow.AddDate(0, -1, 0)
	old.Services = append(old.Services, core.Service{Ref: ref("clientxcms", "main", "99"), CustomerID: "99", Status: core.StatusActive})
	if err := st.SaveInventory(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveInventory(t.Context(), demoInventory()); err != nil {
		t.Fatal(err)
	}
	if !s.recordGrowth(t.Context(), st, true) {
		t.Fatal("not recorded")
	}
	marks, _ := st.GrowthMarks(t.Context())
	if len(marks) != 2 || marks[0].Month != "2026-11" || len(marks[0].Customers) != 5 || len(marks[1].Customers) != 4 {
		t.Fatalf("marks = %+v", marks)
	}
	if _, body := get(t, handler(t, s), "/facturation/croissance"); !strings.Contains(body, ">#99<") {
		t.Error("the departure does not show")
	}
}

func TestStayLabel(t *testing.T) {
	for d, want := range map[int]string{-1: "—", 0: "0 jour", 1: "1 jour", 45: "45 jours", 92: "3 mois", 365: "12 mois", 730: "2 ans", 830: "2 ans et 3 mois"} {
		if got := stayLabel(d); got != want {
			t.Errorf("stayLabel(%s) = %q, want %q", strconv.Itoa(d), got, want)
		}
	}
}
