package tasks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestMonthlyFile(t *testing.T) {
	ctx, st, dir, out := context.Background(), memory.New(), t.TempDir(), &sink{}
	now := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	l := &finance.Ledger{Store: st, Now: func() time.Time { return now }, Actor: "test"}
	if _, err := l.Append(ctx, finance.Entry{Kind: finance.Receipt, Date: finance.Date{Time: now.AddDate(0, 0, -9)}, Amount: 4321, Party: "Alice", Method: "card", Reference: "F1"}); err != nil {
		t.Fatal(err)
	}
	c := &Config{Loc: time.UTC, ReportsDir: dir, MonthlyFile: &Spec{Schedule: "monthly 2 07:00"}}
	list, err := Build(c, Deps{Store: st, Now: func() time.Time { return now }, Alerts: &alert.Monitor{Notifiers: []alert.Notifier{out}},
		Finance: func() (*finance.Settings, error) {
			return &finance.Settings{Regime: "micro", Activity: "bic_services"}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if sum, err := (&Scheduler{Store: st, Tasks: list}).RunNow(ctx, NameMonthlyFile); err != nil || sum != "dossier de novembre 2026 prêt" {
		t.Fatalf("%q %v", sum, err)
	}
	f, err := os.Stat(filepath.Join(dir, "cairn-dossier-2026-11.zip"))
	if err != nil || f.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("archive: %v %v", f, err)
	}
	rep, err := st.TaskReport(ctx, NameMonthlyFile)
	if err != nil || strings.Contains(rep.Text, "43") || strings.Contains(rep.Text, "Alice") {
		t.Errorf("report %q %v", rep.Text, err)
	}
	if len(out.lines) == 0 {
		t.Error("no alert")
	}
}
