package extension

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

type channel struct {
	kind alert.Kind
	err  error
}

func (c channel) Name() string                            { return "test" }
func (c channel) Wants(k alert.Kind) bool                 { return k == c.kind }
func (c channel) Send(context.Context, alert.Event) error { return c.err }

// The journal says an alert was sent only when a channel took it, and the
// extension is told the same.
func TestAlertJournal(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		alerts *alert.Monitor
		want   string // in the journal
	}{
		"no channel":       {&alert.Monitor{}, "aucun canal n'est réglé"},
		"no alerts at all": {nil, "aucun canal n'est réglé"},
		"not subscribed":   {&alert.Monitor{Notifiers: []alert.Notifier{channel{kind: alert.KindDrift}}}, "aucun canal ne l'a prise"},
		"channel down":     {&alert.Monitor{Notifiers: []alert.Notifier{channel{alert.KindExtension, errors.New("down")}}}, "aucun canal ne l'a prise"},
		"one of two":       {&alert.Monitor{Notifiers: []alert.Notifier{channel{alert.KindExtension, errors.New("down")}, channel{kind: alert.KindExtension}}}, "alerte envoyée : Sample"},
	} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(logPath(dir, probeID)), 0o700); err != nil {
			t.Fatal(err)
		}
		ses := &session{r: &runner{s: &Supervisor{Now: time.Now, Alerts: c.alerts}, log: &logFile{path: logPath(dir, probeID)}}, m: probeManifest(), alerts: newBucket(alertRate, alertBurst)}
		err := ses.publishAlert(t.Context(), protocol.AlertParams{Title: "Sample"})
		lines, _ := ReadLog(dir, probeID, 10)
		journal := strings.Join(lines, "\n")
		sent := strings.Contains(c.want, "envoyée : ")
		if !strings.Contains(journal, c.want) || strings.Contains(journal, "alerte envoyée") != sent {
			t.Errorf("%s: journal %q", name, journal)
		}
		if sent != (err == nil) || err != nil && err.Code != protocol.CodeUnavailable {
			t.Errorf("%s: %v", name, err)
		}
	}
}
