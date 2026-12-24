package tasks

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/expiry"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

type datesProber struct{ at time.Time }

func (p datesProber) Domain(context.Context, string) (expiry.Reading, error) {
	return expiry.Reading{Expires: p.at}, nil
}
func (p datesProber) Certificate(context.Context, string, int, bool) (expiry.Reading, error) {
	return expiry.Reading{Expires: p.at}, nil
}

type inbox struct{ got []alert.Event }

func (b *inbox) Name() string          { return "inbox" }
func (b *inbox) Wants(alert.Kind) bool { return true }
func (b *inbox) Send(_ context.Context, e alert.Event) error {
	b.got = append(b.got, e)
	return nil
}

func TestExpiryTask(t *testing.T) {
	c, err := ParseConfig([]byte(`{"expiry":{"schedule":"daily 07:30","domains":["example.org"]}}`), "t")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 7, 30, 0, 0, time.UTC)
	st, box := memory.New(), &inbox{}
	ctx := context.Background()
	if err := st.SaveInventory(ctx, &core.Inventory{Zones: []core.Zone{{Name: "example.net"}}}); err != nil {
		t.Fatal(err)
	}
	c.NoFiles = true
	list, err := Build(c, Deps{Store: st, Now: func() time.Time { return now }, Expiry: datesProber{now.Add(5 * 24 * time.Hour)},
		Alerts:  &alert.Monitor{Notifiers: []alert.Notifier{box}},
		Collect: func(context.Context) *core.Inventory { t.Error("the sources were read"); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	// The sources are busy with something else: this task does not wait.
	busy := &sync.Mutex{}
	busy.Lock()
	s := &Scheduler{Tasks: list, Store: st, Lock: busy, Runs: st}
	for range 2 {
		if sum, err := s.RunNow(ctx, NameExpiry); err != nil || sum != "0 expiré(s), 2 bientôt, 0 sans date, 0 en règle" {
			t.Fatalf("%q, %v", sum, err)
		}
	}
	if len(box.got) != 1 || box.got[0].Kind != alert.KindExpiry || len(box.got[0].Lines) != 2 {
		t.Errorf("alerts = %+v", box.got)
	}
	if rep, err := st.TaskReport(ctx, NameExpiry); err != nil || !strings.Contains(rep.Text, "Domaine example.net : expire dans 5 jours, le 29/12/2026") {
		t.Errorf("report: %+v, %v", rep, err)
	}
}

func TestExpiryConfig(t *testing.T) {
	for _, raw := range []string{`{"expiry":{"schedule":"daily 07:30","domain_days":-1}}`, `{"expiry":{"schedule":"daily 07:30","hosts":["a b"]}}`} {
		if _, err := ParseConfig([]byte(raw), "t"); err == nil {
			t.Errorf("accepted: %s", raw)
		}
	}
}
