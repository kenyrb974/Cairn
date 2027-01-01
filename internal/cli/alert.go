package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"sort"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/web"
)

func init() {
	register(command{
		name:    "alert",
		summary: "alerts to Discord, Telegram, ntfy, e-mail or a webhook (see cairn alert help)",
		sub: map[string]command{
			"test": {name: "test", summary: "send a test message to every channel of the \"alerts\" section", setup: alertTest},
		},
	})
}

// monitor builds the alert monitor of the console and cairn.json; nil when
// there is no channel, which every caller accepts.
func (s *session) monitor(logf func(string, ...any)) *alert.Monitor {
	c := s.cfg.Alerts
	if s.settings != nil {
		c = s.settings.State().AlertConfig()
	}
	if c == nil || len(c.Channels) == 0 {
		return nil
	}
	return &alert.Monitor{Notifiers: c.Notifiers(), Repeat: c.RepeatEvery, Now: time.Now, Logf: logf, App: s.brand.Name, Line: web.FindingLine}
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
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		defer s.withConsole(ctx, env, settingsFiles{})()
		m := s.monitor(stderrLog(env))
		if m == nil {
			return errors.New(`no channel: add one in the console, or an "alerts" section in cairn.json (see cairn.example.json)`)
		}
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
