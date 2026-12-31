package monthly

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/growth"
	"github.com/kenyrb974/cairn/internal/sla"
	"github.com/kenyrb974/cairn/internal/status"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

var now = time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)

func day(y int, m time.Month, d int) finance.Date {
	return finance.Date{Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC)}
}

func fixture(t *testing.T) Source {
	t.Helper()
	ctx, st := context.Background(), memory.New()
	l := &finance.Ledger{Store: st, Now: func() time.Time { return now }, Actor: "test"}
	for _, e := range []finance.Entry{
		{Kind: finance.Receipt, Date: day(2026, 10, 31), Amount: 5000, Party: "Alice", Method: "card", Reference: "F1", Node: "eu1", Products: []string{"b:m:a"}},
		{Kind: finance.Receipt, Date: day(2026, 11, 1), Amount: 1000, Party: "=Alice", Method: "card", Reference: "F2", Node: "eu1", Products: []string{"b:m:a"}},
		{Kind: finance.Receipt, Date: day(2026, 11, 30), Amount: 700, Party: "Bob", Method: "card", Reference: "F3", Products: []string{"b:m:a", "b:m:b"}},
		{Kind: finance.Receipt, Date: day(2026, 11, 9), Amount: 300, Party: "Bob", Method: "card", Reference: "F4"},
		{Kind: finance.Receipt, Date: day(2026, 12, 1), Amount: 9999, Party: "Bob", Method: "card", Reference: "F5", Node: "eu1", Products: []string{"b:m:a"}},
		{Kind: finance.Purchase, Date: day(2026, 11, 5), Amount: 200, Party: "Editeur", Method: "card", Reference: "A1", Category: "logiciels"},
		{Kind: finance.Purchase, Date: day(2026, 11, 5), Amount: 400, Party: "Loueur", Method: "card", Reference: "A2", Planned: "eu1"},
	} {
		if _, err := l.Append(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	for month, who := range map[string][]growth.Item{"2026-10": {{ID: "1"}, {ID: "2"}}, "2026-11": {{ID: "1"}, {ID: "3"}, {ID: "4"}}, "2026-12": {{ID: "1"}}} {
		if err := st.SaveGrowthMark(ctx, growth.Mark{Month: month, Source: "b:m", TakenAt: now, Customers: who, Services: who}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.InsertBill(ctx, finance.Bill{ID: "x", Kind: finance.Receipt, Party: "Chloé", Label: "Devis", Amount: 1500, Due: day(2026, 11, 22)}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStatusComponent(ctx, status.Component{ID: "c", Name: "Panel"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSLACommitment(ctx, sla.Commitment{ID: "s", Name: "Jeux", Target: 9990, Components: []string{"c"}, Since: now.AddDate(0, -3, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertPeriod(ctx, status.Period{Component: "c", State: status.Operational, From: now.AddDate(0, 0, -20), To: now}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 12, 20, 0, 0, 0, time.UTC)
	closed := at.Add(75 * time.Minute)
	for _, n := range []status.Notice{
		{ID: "n1", Kind: status.KindIncident, Title: "Panel lent", StartsAt: at, ClosedAt: &closed},
		{ID: "n2", Kind: status.KindMaintenance, Title: "Travaux", StartsAt: at},
		{ID: "n3", Kind: status.KindIncident, Title: "Plus tard", StartsAt: now},
	} {
		if err := st.InsertNotice(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	rate := 20.0
	return Source{Store: st, Loc: time.UTC, Now: now, Inv: &core.Inventory{}, Settings: &finance.Settings{Regime: "micro", Activity: "bic_services", RateOverride: &rate, CreationDate: day(2026, 1, 1),
		Nodes:  []finance.NodeCost{{Name: "eu1", Rent: 400}},
		Offers: []finance.Offer{{Name: "A", Products: []string{"b:m:a"}}, {Name: "B", Products: []string{"b:m:b"}}}}}
}

func load(t *testing.T, src Source, month string) *Month {
	t.Helper()
	first, err := Parse(month, src.Now, src.Loc)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Load(context.Background(), src, first)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSections(t *testing.T) {
	m := load(t, fixture(t), "")
	if m.First.Format("2006-01") != "2026-11" || m.Running {
		t.Fatalf("default month: %v running %v", m.First, m.Running)
	}
	c := func(n finance.Cents) string { return n.String() }
	want := map[string][][]string{
		"offers":    {{"A", "1", c(1000)}, {"Plusieurs offres à la fois", "1", c(700)}, {"Offre inconnue", "1", c(300)}},
		"machines":  {{"eu1", c(1000), c(400), c(400)}, {"Machine inconnue", c(1000), "—", "—"}},
		"purchases": {{"logiciels", "1", c(200)}},
		"customers": {{"Clients", "3", "2", "1"}, {"Services", "3", "2", "1"}},
		"debtors":   {{"Chloé", "10 j", c(1500)}, {"Total", "", c(1500)}},
		"incidents": {{"Panel lent", "12/11/2026 20:00", "1 h 15"}},
	}
	for _, s := range m.Sections(Everything().Sections) {
		if w, ok := want[s.Key]; ok && !slices.EqualFunc(s.Rows, w, slices.Equal) {
			t.Errorf("%s = %q, want %q", s.Key, s.Rows, w)
		}
		switch s.Key {
		case "result":
			// 2025: nothing was kept yet, and a zero would say otherwise.
			if !slices.Equal(s.Rows[0], []string{"Chiffre d'affaires", c(2000), c(5000), "—"}) ||
				!slices.Equal(s.Rows[len(s.Rows)-1], []string{"Résultat", c(1000), c(3600), "—"}) {
				t.Errorf("result = %q", s.Rows)
			}
		case "sla":
			if len(s.Rows) != 1 || s.Rows[0][0] != "Jeux · Panel" || !strings.HasPrefix(s.Rows[0][2], "100") || strings.HasPrefix(s.Rows[0][3], "100") {
				t.Errorf("sla = %q", s.Rows)
			}
		}
	}
	if m = load(t, fixture(t), "2026-12"); !m.Running {
		t.Error("the current month is said to be over")
	}
}

func TestZipHoldsTheChoice(t *testing.T) {
	m := load(t, fixture(t), "2026-11")
	files := func(c Choice) map[string]string {
		raw, err := m.Bytes(c)
		if err != nil {
			t.Fatal(err)
		}
		z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, f := range z.File {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			out[f.Name] = string(b)
		}
		return out
	}
	all := files(Everything())
	if len(all) != 6 {
		t.Fatalf("%d files", len(all))
	}
	if b := all["recettes.csv"]; strings.Count(b, "\n") != 4 || strings.Contains(b, "F1;") || strings.Contains(b, "F5;") || !strings.Contains(b, "'=Alice") {
		t.Errorf("receipts:\n%s", b)
	}
	if b := all["impayes.csv"]; !strings.Contains(b, "Chloé;Devis;2026-11-22;10;15,00;") {
		t.Errorf("debtors:\n%s", b)
	}
	if b := all["rentabilite.csv"]; strings.Count(b, "\n") != 13 {
		t.Errorf("year:\n%s", b)
	}
	if b := all["rapport.html"]; !strings.Contains(b, "Dossier de novembre 2026") || !strings.Contains(b, "Panel lent") {
		t.Errorf("report:\n%s", b)
	}
	if some := files(Choice{Sections: []string{"offers"}}); len(some) != 1 || strings.Contains(some["rapport.html"], "Panel lent") {
		t.Errorf("only the offers: %v", some)
	}
}

func TestChoiceAndMonth(t *testing.T) {
	c := Choice{Sections: []string{"offers", "result", "offers"}}
	if err := c.Validate(); err != nil || !slices.Equal(c.Sections, []string{"result", "offers"}) {
		t.Errorf("%v %v", c, err)
	}
	for _, c := range []Choice{{}, {Files: []string{"../x"}}} {
		if c.Validate() == nil {
			t.Errorf("%v accepted", c)
		}
	}
	for _, v := range []string{"2027-01", "1999-01", "novembre", "2026-13"} {
		if _, err := Parse(v, now, time.UTC); err == nil {
			t.Errorf("%s accepted", v)
		}
	}
}
