package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
)

type deaf struct{ err error }

func (*deaf) Name() string                              { return "discord-equipe" }
func (*deaf) Wants(alert.Kind) bool                     { return true }
func (d *deaf) Send(context.Context, alert.Event) error { return d.err }

func checkOf(t *testing.T, list []healthCheck, key string) healthCheck {
	t.Helper()
	for _, c := range list {
		if c.Key == key {
			return c
		}
	}
	t.Fatalf("no check %s", key)
	return healthCheck{}
}

func TestHealth(t *testing.T) {
	s, st, b := settingsBrowser(t)
	withSelfBackup(t, s)
	s.StaleAfter = 24 * time.Hour
	at := func(key string) healthCheck {
		t.Helper()
		return checkOf(t, s.health(httptest.NewRequest(http.MethodGet, healthPath, nil)), key)
	}
	for key, want := range map[string]string{"database": healthOK, "background": healthOK, "alerts": healthWarn, "backup": healthWarn} {
		if c := at(key); c.State != want {
			t.Errorf("%s = %+v, want %s", key, c, want)
		}
	}

	// A task that failed counts while it is on, and not after.
	ctx := context.Background()
	if err := s.Settings.SaveTasks(ctx, &tasks.Config{TimeZone: "UTC", DriftReport: &tasks.Spec{Schedule: "daily 06:00"}}, 0, "keny"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{tasks.NameDriftReport, tasks.NameDuesReminder} {
		if err := st.SaveTaskRun(ctx, store.TaskRun{Task: name, End: demoNow, Summary: "disque plein " + name}); err != nil {
			t.Fatal(err)
		}
	}
	if c := at("tasks"); c.State != healthBad || len(c.Lines) != 1 || !strings.HasPrefix(c.Lines[0], "Rapport d'anomalies : disque plein") {
		t.Errorf("tasks = %+v", c)
	}

	// A channel that no longer answers was only in the log.
	d := &deaf{errors.New("HTTP 404")}
	s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{d}, Now: s.Now}
	if c := at("alerts"); c.State != healthOK {
		t.Errorf("alerts = %+v", c)
	}
	s.Alerts.ActionFailed(ctx, "keny", "suspend", "x", "y")
	if c := at("alerts"); c.State != healthBad || !strings.Contains(c.Lines[0], "HTTP 404") {
		t.Errorf("alerts = %+v", c)
	}
	res, body := b.get(healthPath)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	hasTexts(t, "page", body, "Une partie de Cairn ne marche pas", "discord-equipe", "HTTP 404", "disque plein", "Place sur le disque")

	// A monitoring tool gets the states, and none of the texts.
	h, tok := b.h, newToken(t, st, store.PermStatus)
	code, out := apiGet(t, h, tok, "/api/v1/health")
	if code != http.StatusOK || out["state"] != healthBad {
		t.Errorf("api: %d %v", code, out)
	}
	req := local(httptest.NewRequest(http.MethodGet, "/api/v1/health?fail=bad", nil))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if raw := rec.Body.String(); rec.Code != http.StatusServiceUnavailable || strings.Contains(raw, "discord") || strings.Contains(raw, "disque") {
		t.Errorf("api: %d %s", rec.Code, raw)
	}

	s.StaleAfter = time.Nanosecond
	if c := at("reading"); c.State != healthBad {
		t.Errorf("old reading = %+v", c)
	}
}

func TestDiskState(t *testing.T) {
	for free, want := range map[int64]string{500 << 20: healthBad, 2 << 30: healthWarn, 50 << 30: healthOK} {
		if got := diskState(free); got != want {
			t.Errorf("%d: %s, want %s", free, got, want)
		}
	}
}
