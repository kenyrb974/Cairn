package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/kenyrb974/cairn/internal/assistant"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
)

// What the assistant uses: every request sent is logged with its tokens,
// and a monthly budget can stop the next ones.
//
// A request is written before it leaves, with a guess of what it will read.
// So one that is running, or cut by a stop of Cairn, counts too. Only the
// answer can go over the budget: its length is not known in advance.

const (
	assistantUsage = assistantSettings + "/consommation"
	budgetWarn     = 80 // percent
	usageMonths    = 6
	aiUseRows      = 100
)

var errNotSent = errors.New("not sent")

func (s *Server) monthStart(t time.Time) time.Time {
	y, m, _ := t.In(s.Loc).Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, s.Loc)
}

func (s *Server) aiUsage() (store.AIUsage, error) {
	if log, ok := s.Store.(store.AIUsage); ok {
		return log, nil
	}
	return nil, errors.New("this store keeps no log of the assistant")
}

// aiBudget is where the month stands.
type aiBudget struct {
	Used, Limit int // Limit 0: none
	Pct         int
}

func (b aiBudget) Set() bool  { return b.Limit > 0 }
func (b aiBudget) Near() bool { return b.Set() && b.Pct >= budgetWarn && !b.Over() }
func (b aiBudget) Over() bool { return b.Set() && b.Used >= b.Limit }

func (b aiBudget) Bar() barData {
	switch {
	case b.Over():
		return barData{Pct: 100, Tone: "bad"}
	case b.Near():
		return barData{Pct: b.Pct, Tone: "warn"}
	}
	return barData{Pct: b.Pct, Tone: "accent"}
}

func (s *Server) aiBudget(ctx context.Context, cfg assistant.Config) (aiBudget, error) {
	b := aiBudget{Limit: cfg.Monthly}
	log, err := s.aiUsage()
	if err != nil {
		return b, err
	}
	from := s.monthStart(s.Now())
	totals, err := log.AITotals(ctx, from, from.AddDate(0, 1, 0))
	for _, t := range totals {
		b.Used += t.In + t.Out
	}
	if b.Limit > 0 {
		b.Pct = int(min(100, int64(b.Used)*100/int64(b.Limit)))
	}
	return b, err
}

// startAIUse logs a request about to leave. Without a log, nothing leaves.
func (s *Server) startAIUse(ctx context.Context, cfg assistant.Config, p assistant.Prompt, account, target string, test bool) (store.AIUse, error) {
	u := store.AIUse{ID: randomToken()[:20], At: s.Now().UTC(), Account: account, Provider: cfg.Provider, Model: cfg.Model, Test: test, Target: target,
		State: store.AIRunning, In: assistant.Guess(p.System + p.User), Guessed: true}
	log, err := s.aiUsage()
	if err != nil {
		return u, err
	}
	return u, log.AddAIUse(ctx, u)
}

// endAIUse writes what a request used. It returns the line as saved.
func (s *Server) endAIUse(u store.AIUse, reply assistant.Reply, failure error) store.AIUse {
	var refused *httpx.StatusError
	switch {
	case reply.Usage.Known():
		u.In, u.Out, u.Guessed = reply.Usage.In, reply.Usage.Out, false
	case errors.Is(failure, errNotSent), errors.As(failure, &refused): // the model read nothing
		u.In, u.Guessed = 0, false
	default:
		u.Out = assistant.Guess(reply.Text)
	}
	u.State = store.AIDone
	if failure != nil {
		u.State = store.AIFailed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	log, err := s.aiUsage()
	if err == nil {
		err = log.EndAIUse(ctx, u.ID, u.State, u.In, u.Out, u.Guessed)
	}
	if err != nil {
		s.Logf("web: assistant: usage log: %v", err)
	}
	return u
}

// --- page -----------------------------------------------------------------------

type aiMonth struct {
	Start    time.Time
	Requests int
	In, Out  int
}

type aiUseLine struct {
	store.AIUse
	Lost bool // no end was ever written: Cairn stopped meanwhile
}

type assistantUsageData struct {
	On      bool
	Budget  aiBudget
	Month   aiMonth
	Guessed int
	Totals  []store.AITotal
	Months  []aiMonth // the ones before, newest first
	Last    []aiUseLine
}

func (s *Server) assistantUsagePage(w http.ResponseWriter, r *http.Request) {
	log, err := s.aiUsage()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var d assistantUsageData
	cfg := s.assistantConfig()
	d.On = cfg != nil
	if cfg == nil {
		cfg = &assistant.Config{}
	}
	if d.Budget, err = s.aiBudget(r.Context(), *cfg); err != nil {
		s.fail(w, r, err)
		return
	}
	from := s.monthStart(s.Now())
	for i := range usageMonths {
		m := aiMonth{Start: from.AddDate(0, -i, 0)}
		totals, err := log.AITotals(r.Context(), m.Start, m.Start.AddDate(0, 1, 0))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, t := range totals {
			m.Requests, m.In, m.Out = m.Requests+t.Requests, m.In+t.In, m.Out+t.Out
		}
		if i > 0 {
			if m.Requests > 0 {
				d.Months = append(d.Months, m)
			}
			continue
		}
		d.Month, d.Totals = m, totals
		for _, t := range totals {
			d.Guessed += t.Guessed
		}
	}
	last, err := log.AIUses(r.Context(), aiUseRows)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, u := range last {
		d.Last = append(d.Last, aiUseLine{u, u.State == store.AIRunning && s.Now().Sub(u.At) > assistant.Timeout+time.Minute})
	}
	s.render(w, r, http.StatusOK, "assistant_usage", s.settingsView(r, "Consommation", d, crumb{"Assistant IA", assistantSettings}))
}
