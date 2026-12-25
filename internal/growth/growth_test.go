package growth

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func svc(id, customer string, st core.ServiceStatus, created string) core.Service {
	s := core.Service{Ref: core.SourceRef{System: "clientxcms", Instance: "main", ID: id}, CustomerID: customer, Status: st}
	if created != "" {
		s.CreatedAt = day(created)
	}
	return s
}

func inventory(at time.Time, ok bool, services ...core.Service) *core.Inventory {
	return &core.Inventory{CollectedAt: at, Services: services,
		Sources: []core.SourceInfo{{Name: "main", System: "clientxcms", Kind: core.KindBilling, OK: ok}, {Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: true}}}
}

func TestMarks(t *testing.T) {
	inv := inventory(day("2026-11-30").Add(23*time.Hour+30*time.Minute), true,
		svc("1", "7", core.StatusCancelled, "2025-01-10"), svc("2", "7", core.StatusActive, "2026-02-01"),
		svc("3", "8", core.StatusSuspended, ""), svc("4", "9", core.StatusExpired, "2026-01-01"))
	byMail := svc("5", "", core.StatusActive, "2026-03-01")
	byMail.CustomerEmail = "Known@example.com"
	unknown := svc("6", "", core.StatusActive, "")
	unknown.CustomerEmail = "secret@example.com"
	inv.Services = append(inv.Services, byMail, unknown)
	inv.Customers = []core.Customer{{Ref: core.SourceRef{System: "clientxcms", Instance: "main", ID: "12"}, Email: "known@example.com"}}

	paris := time.FixedZone("Paris", 3600)
	marks := Marks(inv, paris)
	if len(marks) != 1 || marks[0].Source != "clientxcms:main" || marks[0].Month != "2026-12" {
		t.Fatalf("marks = %+v (the panel sells nothing; it is already December in Paris)", marks)
	}
	got := map[string]time.Time{}
	for _, c := range marks[0].Customers {
		got[c.ID] = c.Since
	}
	if len(got) != 4 || !got["7"].Equal(day("2025-01-10")) || !got["12"].Equal(day("2026-03-01")) {
		t.Errorf("customers = %v", got)
	}
	if _, ok := got["9"]; ok {
		t.Error("a customer whose only service expired is not live")
	}
	if len(marks[0].Services) != 4 {
		t.Errorf("services = %+v", marks[0].Services)
	}
	raw, _ := json.Marshal(marks)
	if strings.Contains(string(raw), "@") || strings.Contains(string(raw), "secret") {
		t.Errorf("an address is kept: %s", raw)
	}
	if m := Marks(inventory(day("2026-11-30"), false), time.UTC); len(m) != 0 {
		t.Errorf("a failed source gave %+v", m)
	}
}

func mark(month, source string, ids ...string) Mark {
	m := Mark{Month: month, Source: source, TakenAt: day(month + "-28")}
	for _, id := range ids {
		id, since, _ := strings.Cut(id, "@")
		it := Item{ID: id}
		if since != "" {
			it.Since = day(since)
		}
		m.Customers = append(m.Customers, it)
		m.Services = append(m.Services, it)
	}
	return m
}

func TestBuild(t *testing.T) {
	o := Options{Now: day("2026-12-15"), Loc: time.UTC, Months: 6, Sources: []string{"a:x", "b:y"}}
	rep := Build([]Mark{
		mark("2026-08", "a:x", "1@2025-08-28", "2", "3@2026-07-28"),
		mark("2026-09", "a:x", "1", "2", "4@2026-09-08"),
		// October: not read.
		mark("2026-11", "a:x", "1", "4", "5@2026-11-18"),
		mark("2026-12", "a:x", "1", "4", "5"),
		mark("2026-12", "b:y", "1", "2"), // connected in December
	}, o)
	if len(rep.Months) != 6 || rep.Months[0].Known || !rep.First.Equal(day("2026-08-01")) {
		t.Fatalf("months = %+v", rep.Months)
	}
	aug, sep, oct, nov, dec := rep.Months[1], rep.Months[2], rep.Months[3], rep.Months[4], rep.Months[5]
	if !aug.Known || aug.Compared || aug.Customers != 3 || aug.LostPct() != -1 || len(aug.Joined) != 0 {
		t.Errorf("first month: nothing is new: %+v", aug)
	}
	if sep.NewCustomers != 1 || sep.LostCustomers != 1 || sep.LostPct() < 33 || sep.LostPct() > 34 {
		t.Errorf("september = %+v", sep)
	}
	if oct.Known || oct.Customers != 0 {
		t.Errorf("a hole must stay empty: %+v", oct)
	}
	if nov.NewCustomers != 1 || nov.LostCustomers != 1 || !nov.Since.Equal(day("2026-09-01")) {
		t.Errorf("november = %+v", nov)
	}
	if dec.NewCustomers != 0 || dec.LostCustomers != 0 || dec.Customers != 5 || len(dec.Joined) != 1 || !dec.Current {
		t.Errorf("a source just connected brings no new customer: %+v", dec)
	}
	if k := rep.Kept; k.Base != 3 || k.Kept != 1 || k.Pct() != 33 || !k.From.Equal(day("2026-08-01")) {
		t.Errorf("kept = %+v", k)
	}
	if len(rep.Departures) != 2 || rep.Departures[0].ID != "2" || rep.Departures[0].Stayed != -1 || rep.Departures[1].Stayed != 31 || rep.LeftMedian != 31 {
		t.Errorf("departures = %+v, median %d", rep.Departures, rep.LeftMedian)
	}
	// 1 since 2025-08-28 (487 days), 4 since 2026-09-08 (111), 5 (40); b:y says nothing.
	if rep.Dated != 3 || rep.Median != 111 || rep.Bands[1].Count != 1 || rep.Bands[2].Count != 1 || rep.Bands[4].Count != 1 {
		t.Errorf("dated %d, median %d, bands %+v", rep.Dated, rep.Median, rep.Bands)
	}
}

// A source taken away is not a mass departure, and one that stopped
// answering is a hole, not a drop.
func TestBuildSourcesGone(t *testing.T) {
	marks := []Mark{mark("2026-10", "a:x", "1"), mark("2026-10", "b:y", "1", "2"), mark("2026-11", "a:x", "1")}
	rep := Build(marks, Options{Now: day("2026-11-20"), Loc: time.UTC, Months: 6, Sources: []string{"a:x"}})
	if m := rep.Months[5]; !m.Known || m.LostCustomers != 0 || m.Customers != 1 {
		t.Errorf("removed source: %+v", m)
	}
	rep = Build(marks, Options{Now: day("2026-11-20"), Loc: time.UTC, Months: 6, Sources: []string{"a:x", "b:y"}})
	if rep.Months[5].Known || !rep.Last.Month.Equal(day("2026-10-01")) {
		t.Errorf("silent source: %+v", rep.Months[5])
	}
	if rep = Build(nil, Options{Now: day("2026-11-20"), Loc: time.UTC, Months: 6}); rep.Last != nil {
		t.Error("nothing recorded: nothing known")
	}
}

type past []*core.Inventory

func (p past) InventoryAt(_ context.Context, t time.Time) (*core.Inventory, error) {
	for i := len(p) - 1; i >= 0; i-- {
		if !p[i].CollectedAt.After(t) {
			return p[i], nil
		}
	}
	if len(p) == 0 {
		return nil, store.ErrNotFound
	}
	return p[0], nil
}

func TestCatchUp(t *testing.T) {
	st := &Memory{}
	h := past{inventory(day("2026-08-20"), true, svc("1", "1", core.StatusActive, "")),
		inventory(day("2026-08-30"), true, svc("1", "1", core.StatusActive, ""), svc("2", "2", core.StatusActive, "")),
		inventory(day("2026-10-31"), true, svc("2", "2", core.StatusActive, "")), inventory(day("2026-12-01"), true)}
	saved := mark("2026-10", "clientxcms:main", "9")
	if err := st.SaveGrowthMark(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	if err := CatchUp(t.Context(), st, h, day("2026-12-10"), time.UTC); err != nil {
		t.Fatal(err)
	}
	marks, _ := st.GrowthMarks(t.Context())
	if len(marks) != 2 || marks[0].Month != "2026-08" || len(marks[0].Customers) != 2 || marks[1].Customers[0].ID != "9" {
		t.Errorf("marks = %+v, want the end of August, nothing for the empty months, October untouched", marks)
	}
	if err := CatchUp(t.Context(), &Memory{}, past{}, day("2026-12-10"), time.UTC); err != nil {
		t.Error(err)
	}
}

func TestRevenues(t *testing.T) {
	var book []finance.Entry
	add := func(date string, amount finance.Cents, ext string, cancels int64, services ...string) {
		book = append(book, finance.Entry{Seq: int64(len(book) + 1), Kind: finance.Receipt, Date: finance.Date{Time: day(date)}, Amount: amount,
			Source: "clientxcms:main", ExternalID: ext, Cancels: cancels, Services: services})
	}
	add("2026-03-01", 100, "1", 0, "old")        // ran long before the book
	add("2026-03-02", 200, "2", 0, "fresh")      // began with the book
	add("2026-03-03", 400, "3", 0, "mystery")    // nobody knows
	add("2026-04-02", 200, "4", 0, "fresh")      // renewed
	add("2026-04-05", 1000, "5", 0, "new")       // first payment, no date known
	add("2026-04-06", 50, "", 0)                 // no service
	add("2026-04-07", 7, "7", 0, "new", "later") // both at once
	add("2026-05-01", -1000, "5-refund", 0, "new")
	add("2026-05-02", 30, "8", 0, "error")
	add("2026-05-02", -30, "", 9, "error") // cancels entry 9
	add("2026-05-03", 31, "9", 0, "error") // so this one is the first
	book = append(book, finance.Entry{Seq: 99, Kind: finance.Purchase, Date: finance.Date{Time: day("2026-05-01")}, Amount: 5000})
	got := Revenues(book, map[string]time.Time{"old": day("2025-01-01"), "fresh": day("2026-02-27"), "later": day("2026-04-07")})
	for month, want := range map[string]Revenue{
		"2026-03-01": {Renewal: 100, First: 200, Other: 400},
		"2026-04-01": {Renewal: 200, First: 1000, Other: 57},
		"2026-05-01": {First: -1000 + 31},
	} {
		want.Month = day(month)
		if got[want.Month] != want {
			t.Errorf("%s = %+v, want %+v", month, got[want.Month], want)
		}
	}
	if len(got) != 3 {
		t.Errorf("months = %v", got)
	}
}
