package tasks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestDuesReminder(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "tasks.json")
	if err := os.WriteFile(cfg, []byte(`{"time_zone": "UTC", "dues_reminder": {"schedule": "daily 08:00"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c.ReportsDir = filepath.Join(dir, "r")
	now := time.Date(2026, 3, 10, 8, 0, 0, 0, time.UTC)
	st := memory.New()
	ctx := context.Background()
	add := func(id string, kind finance.Kind, days int) {
		if err := st.InsertBill(ctx, finance.Bill{ID: id, Kind: kind, Party: "P" + id, Amount: 1000, Due: finance.DayIn(now.AddDate(0, 0, days), time.UTC)}); err != nil {
			t.Fatal(err)
		}
	}
	add("three", finance.Purchase, 3)
	add("five", finance.Purchase, 5)   // reminded on day 3
	add("late1", finance.Purchase, -1) // first day late
	add("late4", finance.Purchase, -4) // next one on day 8
	add("late8", finance.Purchase, -8)
	add("far", finance.Purchase, 50)
	add("owed", finance.Receipt, -3) // a customer's, not mine
	out := &sink{}
	list, err := Build(c, Deps{Store: st, Now: func() time.Time { return now }, FinancePath: filepath.Join(dir, "none.json"),
		Collect: func(context.Context) *core.Inventory { return nil }, Resolve: func(string) (any, bool) { return nil, false },
		Alerts: &alert.Monitor{Notifiers: []alert.Notifier{out}}})
	if err != nil {
		t.Fatal(err)
	}
	sum, err := (&Scheduler{Store: st, Tasks: list}).RunNow(ctx, NameDuesReminder)
	if err != nil {
		t.Fatal(err)
	}
	if sum != "5 échéance(s) à payer, 3 rappel(s) envoyé(s), 1 client(s) en retard" {
		t.Errorf("summary = %q", sum)
	}
	lines := strings.Join(out.lines, "\n")
	for _, id := range []string{"Pthree", "Plate1", "Plate8"} {
		if !strings.Contains(lines, id) {
			t.Errorf("no reminder for %s in %q", id, lines)
		}
	}
	if len(out.lines) != 3 {
		t.Errorf("reminders = %q", out.lines)
	}
}
