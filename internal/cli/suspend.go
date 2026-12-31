package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/action"
	"github.com/kenyrb974/cairn/internal/core"
)

func init() {
	for _, op := range []action.Op{action.Suspend, action.Unsuspend} {
		register(command{
			name:    string(op),
			summary: map[action.Op]string{action.Suspend: "suspend a service and its server (asks for confirmation)", action.Unsuspend: "reactivate a service and its server (asks for confirmation)"}[op],
			setup:   actionSetup(op),
		})
	}
}

func actionSetup(op action.Op) func(fs *flag.FlagSet) func(Env) error {
	return func(fs *flag.FlagSet) func(Env) error {
		var f collectFlags
		f.bind(fs)
		service := fs.String("service", "", "service to act on, e.g. clientxcms:main:1234 (required)")
		actor := fs.String("actor", "", "who runs the action, for the audit log (default: system user)")
		settle := fs.Duration("settle", 3*time.Second, "wait before checking that the panel followed")
		return func(env Env) error {
			if *service == "" {
				return errors.New("-service is required")
			}
			who := *actor
			if who == "" {
				who = firstNonEmpty(env.Getenv("USER"), env.Getenv("USERNAME"))
			}
			if who == "" {
				return errors.New("cannot tell who you are: pass -actor")
			}
			s, err := f.open(env)
			if err != nil {
				return err
			}
			ctx, cancel := f.context()
			defer cancel()

			st, err := openStore(ctx, env, s.cfg)
			if err != nil {
				return err
			}
			defer st.Close(ctx)
			if err := s.attach(ctx, st, env, settingsFiles{}); err != nil {
				return err
			}

			inv := s.collectServices(ctx)
			printErrors(env.Out, inv)
			plan, err := action.NewPlan(inv, op, *service, func(name string) (any, bool) {
				a, ok := s.sources().adapters[name]
				return a, ok
			})
			if err != nil {
				return err
			}
			plan.Describe(env.Out)

			in := bufio.NewReader(env.In)
			r := &action.Runner{
				Store: st, Actor: who, Out: env.Out, Now: time.Now, Settle: *settle,
				// The place is taken after the confirmation: nobody waits for a
				// person who is reading.
				Take: func(ctx context.Context, names ...string) (func(), error) {
					done, err := myTurn(ctx, env, st)
					if err != nil {
						return nil, err
					}
					release, err := sharedKeys(st, stderrLog(env)).Take(ctx, names...)
					if err != nil {
						done()
						return nil, err
					}
					return func() { release(); done() }, nil
				},
				// Someone may have acted while this command waited.
				Still: func(svc core.Service) error {
					if svc.Status != plan.Service.Status {
						return fmt.Errorf("the service is now %q, it was %q: nothing was done, start again", svc.Status, plan.Service.Status)
					}
					return nil
				},
				Confirm: func(prompt, expected string) bool {
					fmt.Fprint(env.Out, prompt)
					// The second question is asked while others wait: not for ever.
					typed := make(chan string, 1)
					go func() {
						line, _ := in.ReadString('\n')
						typed <- strings.TrimSpace(line)
					}()
					select {
					case line := <-typed:
						return line == expected
					case <-ctx.Done():
						fmt.Fprintln(env.Out)
						return false
					}
				},
			}
			if err := r.Run(ctx, plan); err != nil {
				if !errors.Is(err, action.ErrAborted) {
					s.monitor(stderrLog(env)).ActionFailed(context.WithoutCancel(ctx), who, string(op), *service, err.Error())
				}
				return err
			}
			fmt.Fprintln(env.Out, "Terminé. L'opération est dans le journal d'audit (cairn audit).")
			return nil
		}
	}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
