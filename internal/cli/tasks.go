package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os/signal"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
)

func init() {
	register(command{
		name:    "tasks",
		summary: "scheduled tasks: inventory, payments, drift and weekly reports, overdue suspension (see cairn tasks help)",
		sub: map[string]command{
			"list":  {name: "list", summary: "list the tasks of tasks.json and their next run", setup: tasksList},
			"run":   {name: "run", summary: "run one task now (overdue: -simulate forces the simulation)", setup: tasksRun},
			"serve": {name: "serve", summary: "run the tasks at their schedule until Ctrl-C (or use cairn web -tasks)", setup: tasksServe},
		},
	})
}

type tasksFlags struct {
	collectFlags
	tasks    string
	settings string
	settle   time.Duration
}

func (f *tasksFlags) bind(fs *flag.FlagSet) {
	f.collectFlags.bind(fs)
	fs.StringVar(&f.tasks, "tasks", "tasks.json", "tasks file (model: tasks.example.json)")
	fs.StringVar(&f.settings, "finance", "finance.json", "finance settings file, for finance_sync")
	fs.DurationVar(&f.settle, "settle", 3*time.Second, "wait before checking that the panel followed a suspension")
}

// scheduler loads tasks.json and cairn.json, opens the store and builds
// the tasks. The caller closes the store.
func (f *tasksFlags) scheduler(ctx context.Context, env Env, cfg *tasks.Config, oneShot bool, logf func(string, ...any)) (*tasks.Scheduler, store.Store, error) {
	s, err := f.open(env)
	if err != nil {
		return nil, nil, err
	}
	st, err := openStore(ctx, env, s.cfg)
	if err != nil {
		return nil, nil, err
	}
	s.attach(st, env)
	alerts := s.monitor(logf)
	deps := sessionDeps(s, st, alerts, f.settings, f.settle)
	deps.OneShot = oneShot
	list, err := tasks.Build(cfg, deps)
	if err != nil {
		st.Close(ctx)
		return nil, nil, err
	}
	return &tasks.Scheduler{Tasks: list, Store: st, Timeout: f.timeout, Logf: logf, Alerts: alerts}, st, nil
}

// sessionDeps gives the tasks the adapters of cairn.json.
func sessionDeps(s *session, st store.Store, alerts *alert.Monitor, financePath string, settle time.Duration) tasks.Deps {
	op := liveOperator{s}
	return tasks.Deps{
		Store: st, Collect: op.Collect, Resolve: op.Adapter, PaymentSources: op.PaymentSources(),
		FinancePath: financePath, Settle: settle, Alerts: alerts,
	}
}

func tasksList(fs *flag.FlagSet) func(Env) error {
	var f tasksFlags
	f.bind(fs)
	return func(env Env) error {
		cfg, err := tasks.LoadConfig(f.tasks)
		if err != nil {
			return err
		}
		// Listing needs no source and no store: build with empty deps.
		list, err := tasks.Build(cfg, tasks.Deps{})
		if err != nil {
			return err
		}
		plan := (&tasks.Scheduler{Tasks: list}).Plan()
		if f.json {
			return writeJSON(env.Out, plan)
		}
		if len(plan) == 0 {
			fmt.Fprintln(env.Out, "Aucune tâche active dans", f.tasks)
			return nil
		}
		tw := tabwriter.NewWriter(env.Out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "TÂCHE\tPLANNING\tPROCHAIN PASSAGE")
		for _, p := range plan {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", p.Name, p.Schedule, p.Next.In(cfg.Loc).Format("02/01/2006 15:04"))
		}
		tw.Flush()
		if o := cfg.Overdue; o != nil && !o.Disabled {
			fmt.Fprintf(env.Out, "\nSuspension des impayés : mode %s, %d jours de grâce, au plus %d par passage, arrêt au-delà de %d candidats.\n",
				o.Mode, o.GraceDays, o.MaxPerRun, o.AbortAbove)
		}
		fmt.Fprintf(env.Out, "Rapports dans %s\n", cfg.ReportsDir)
		return nil
	}
}

func tasksRun(fs *flag.FlagSet) func(Env) error {
	var f tasksFlags
	f.bind(fs)
	name := fs.String("name", "", "task to run: inventory, finance_sync, drift_report, weekly_report, dues_reminder, overdue (required)")
	simulate := fs.Bool("simulate", false, "overdue: report what would be suspended, whatever the mode in tasks.json")
	return func(env Env) error {
		if *name == "" {
			return errors.New("-name is required")
		}
		cfg, err := tasks.LoadConfig(f.tasks)
		if err != nil {
			return err
		}
		if *simulate && cfg.Overdue != nil {
			cfg.Overdue.Mode, cfg.Overdue.Policy.Apply = tasks.ModeSimulation, false
		}
		ctx, cancel := f.context()
		defer cancel()
		s, st, err := f.scheduler(ctx, env, cfg, true, func(format string, args ...any) {
			fmt.Fprintf(env.Err, format+"\n", args...)
		})
		if err != nil {
			return err
		}
		defer st.Close(context.Background())
		summary, err := s.RunNow(ctx, *name)
		if summary != "" {
			fmt.Fprintln(env.Out, summary)
		}
		if err != nil {
			return err
		}
		if *name != tasks.NameInventory && *name != tasks.NameFinanceSync {
			fmt.Fprintf(env.Out, "Rapport écrit dans %s\n", cfg.ReportsDir)
		}
		return nil
	}
}

func tasksServe(fs *flag.FlagSet) func(Env) error {
	var f tasksFlags
	f.bind(fs)
	return func(env Env) error {
		cfg, err := tasks.LoadConfig(f.tasks)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
		defer stop()
		s, st, err := f.scheduler(ctx, env, cfg, false, stampedLog(env))
		if err != nil {
			return err
		}
		defer st.Close(context.Background())
		if len(s.Tasks) == 0 {
			return fmt.Errorf("no enabled task in %s", f.tasks)
		}
		reportInterrupted(st, s.Alerts, s.Logf)
		s.Logf("tâches planifiées lancées (Ctrl-C pour arrêter)")
		s.Loop(ctx)
		return nil
	}
}

func stampedLog(env Env) func(string, ...any) {
	var mu sync.Mutex
	return func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(env.Err, "%s "+format+"\n", append([]any{time.Now().Format("2006-01-02 15:04:05")}, args...)...)
	}
}
