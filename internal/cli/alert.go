package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"sort"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
)

func init() {
	register(command{
		name:    "alert",
		summary: "alerts to Discord, Telegram, e-mail or a webhook (see cairn alert help)",
		sub: map[string]command{
			"test": {name: "test", summary: "send a test message to every channel of the \"alerts\" section", setup: alertTest},
		},
	})
}

// monitor builds the alert monitor of cairn.json; nil when there is no
// "alerts" section, which every caller accepts.
func (s *session) monitor(logf func(string, ...any)) *alert.Monitor {
	if s.cfg.Alerts == nil || len(s.cfg.Alerts.Channels) == 0 {
		return nil
	}
	return &alert.Monitor{Notifiers: s.cfg.Alerts.Notifiers(), Repeat: s.cfg.Alerts.RepeatEvery, Now: time.Now, Logf: logf}
}

func stderrLog(env Env) func(string, ...any) {
	return func(format string, args ...any) { fmt.Fprintf(env.Err, format+"\n", args...) }
}

func alertTest(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	return func(env Env) error {
		s, err := f.open(env)
		if err != nil {
			return err
		}
		m := s.monitor(stderrLog(env))
		if m == nil {
			return errors.New(`no channel: add an "alerts" section to cairn.json (see cairn.example.json)`)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		res := m.Test(ctx)
		names := make([]string, 0, len(res))
		for n := range res {
			names = append(names, n)
		}
		sort.Strings(names)
		failed := 0
		for _, n := range names {
			if err := res[n]; err != nil {
				failed++
				fmt.Fprintf(env.Out, "%-16s échec : %v\n", n, err)
			} else {
				fmt.Fprintf(env.Out, "%-16s envoyé\n", n)
			}
		}
		if failed > 0 {
			return &ExitError{Code: 1}
		}
		return nil
	}
}
