package web

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// listener keeps what a channel is sent.
type listener struct {
	kinds []alert.Kind
	mu    sync.Mutex
	got   []alert.Event
}

func (l *listener) Name() string            { return "test" }
func (l *listener) Wants(k alert.Kind) bool { return slices.Contains(l.kinds, k) }
func (l *listener) Send(_ context.Context, e alert.Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, e)
	return nil
}

func (l *listener) take() (texts []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.got {
		texts = append(texts, e.Text())
	}
	l.got = nil
	return texts
}

func TestTransferNews(t *testing.T) {
	l := &listener{kinds: []alert.Kind{alert.KindTransfer, alert.KindProgress}}
	s, st, _, from, to, wait := moveServer(t, func(s *Server, _ *memory.Store) { s.Alerts = &alert.Monitor{Notifiers: []alert.Notifier{l}} })
	ops := loginAs(t, st, handler(t, s), "ops")
	const form = transfersPath + "/nouveau"
	start := func() string {
		res, _ := ops.post(form, form, url.Values{"source": {from.Ref.String()}, "target": {to.Ref.String()}, "confirm": {to.Ref.ID}})
		page := res.Header.Get("Location")
		wait(page)
		return page
	}
	check := func(got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %q, want %q", got, want)
		}
		for i := range want {
			if !strings.HasPrefix(got[i], want[i]) || !strings.Contains(got[i], to.Name) {
				t.Errorf("got %q, want %q", got[i], want[i])
			}
		}
	}

	page := start()
	got := l.take()
	check(got, "⏳ Cairn : copie de serveur commencée", "⚠️ Cairn : copie de serveur prête, à valider")
	if !strings.Contains(got[1], "Fichiers : 2 identiques") || !strings.Contains(got[1], "Envoyés : 1,") || !strings.Contains(got[1], "Durée : ") {
		t.Errorf("no summary: %q", got[1])
	}
	ops.post(page, page+"/revenir", url.Values{"confirm": {to.Ref.ID}})
	wait(page)
	check(l.take(), "✅ Cairn : retour en arrière terminé")

	page = start()
	l.take()
	ops.post(page, page+"/garder", url.Values{})
	check(l.take(), "✅ Cairn : copie de serveur gardée")
}

func TestCopyNews(t *testing.T) {
	now := time.Date(2026, 12, 31, 8, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var got []string
	c := &copyNews{now: func() time.Time { return now }, total: 100 * mega, first: -1, tell: func(lines []string) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, strings.Join(lines, "|"))
	}}
	step := func(d time.Duration, n int64) {
		now = now.Add(d)
		c.at(n * mega)
		c.wait()
	}
	step(0, 0)
	step(time.Minute, 30) // a quarter, but too soon
	step(8*time.Minute, 40)
	step(time.Minute, 40)
	step(20*time.Minute, 49) // no new quarter
	step(10*time.Minute, 80)
	step(time.Hour, 100) // the next step says it
	want := []string{"Fichiers : 40 %, 40 Mo sur 100 Mo|Vitesse : 69 Ko/s|Encore environ 15 min", "Fichiers : 80 %, 80 Mo sur 100 Mo|Vitesse : 35 Ko/s|Encore environ 10 min"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
