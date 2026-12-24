package finance

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

type listSource []Payment

func (listSource) Name() string { return "clientxcms:main" }
func (l listSource) Payments(context.Context, time.Time) ([]Payment, error) {
	return l, nil
}

// A free invoice (0 €) is paid but is no receipt: it must not stop the
// import of the payments that follow.
func TestSyncSkipsZeroAmounts(t *testing.T) {
	day := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	pay := func(id string, n int, amount Cents) Payment {
		return Payment{Source: "clientxcms:main", ExternalID: id, Date: day.AddDate(0, 0, n), Amount: amount, Party: "A", Method: "card", Reference: "F" + id}
	}
	m := &MemoryLedger{}
	l := &Ledger{Store: m, Now: time.Now, Actor: "t"}
	res := Sync(context.Background(), l, []PaymentSource{listSource{pay("1", 0, 500), pay("2", 1, 0), pay("3", 2, 700)}}, &core.Inventory{}, &Settings{}, time.Time{}, time.UTC)
	if res[0].Err != nil || res[0].Added != 2 {
		t.Fatalf("%+v", res[0])
	}
}

// slowLedger widens the window between reading the book and writing.
type slowLedger struct{ *MemoryLedger }

func (s slowLedger) Entries(ctx context.Context, f EntryFilter) ([]Entry, error) {
	e, err := s.MemoryLedger.Entries(ctx, f)
	time.Sleep(20 * time.Millisecond)
	return e, err
}

func TestCancelOnlyOnceWhenConcurrent(t *testing.T) {
	m := &MemoryLedger{}
	l := &Ledger{Store: slowLedger{m}, Now: time.Now, Actor: "t"}
	ctx := context.Background()
	if _, err := l.Append(ctx, Entry{Kind: Receipt, Date: Date{time.Now()}, Amount: 100, Party: "A", Method: "card", Reference: "F1"}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); l.Cancel(ctx, 1, "double clic") }()
	}
	wg.Wait()
	all, _ := m.Entries(ctx, EntryFilter{})
	if len(all) != 2 {
		t.Fatalf("%d entries, want the entry and one cancellation", len(all))
	}
	if err := Verify(all); err != nil {
		t.Fatal(err)
	}
}

func TestParseEURRefusesOddSigns(t *testing.T) {
	for _, s := range []string{"--5", "12.-5", "+-3", "-+3", "1.+5", "99999999999999999"} {
		if v, err := ParseEUR(s); err == nil {
			t.Errorf("%q accepted as %s", s, v)
		}
	}
}
