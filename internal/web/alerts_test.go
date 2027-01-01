package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
)

type alertSink struct {
	mu     sync.Mutex
	events []alert.Event
}

func (a *alertSink) Name() string          { return "sink" }
func (a *alertSink) Wants(alert.Kind) bool { return true }
func (a *alertSink) Send(_ context.Context, e alert.Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, e)
	return nil
}

// wait returns the first event whose title contains want; alerts are
// sent in the background.
func (a *alertSink) wait(t *testing.T, want string) alert.Event {
	t.Helper()
	for range 200 {
		a.mu.Lock()
		for _, e := range a.events {
			if strings.Contains(e.Title, want) {
				a.mu.Unlock()
				return e
			}
		}
		a.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no alert %q", want)
	return alert.Event{}
}

func TestAlertsFromConsole(t *testing.T) {
	s, _, f, h := liveServer(t)
	sink := &alertSink{}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{sink}, Now: s.Now, Line: FindingLine, Words: s.AlertWords}

	// A partial action (billing done, panel not) is an alert.
	f.propagate = false
	page := "/facturation/services/" + url.PathEscape("clientxcms:main:101")
	compta := &browser{t: t, h: h}
	compta.login("compta", testPassword)
	compta.post(page+"/suspendre", page+"/suspendre", url.Values{"confirm_service": {"101"}})
	e := sink.wait(t, "action échouée : Suspendre un service « ")
	if !strings.Contains(e.Text(), "Par : compta") || !strings.Contains(e.Title, " » n° 101") {
		t.Errorf("alert text: %s", e.Text())
	}

	// A refresh feeds the monitor: the panel did not follow, so D02 is a
	// high anomaly now.
	keny := &browser{t: t, h: h}
	keny.login("keny", testPassword)
	if res, _ := keny.post("/infra/nodes", "/infra/actualiser", url.Values{"back": {"/infra/nodes"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("refresh: %d", res.StatusCode)
	}
	e = sink.wait(t, "anomalie")
	if e.Kind != alert.KindDrift || !strings.Contains(strings.Join(e.Lines, "\n"), "serveur toujours actif : service « ") {
		t.Errorf("drift alert: %+v", e)
	}
}
