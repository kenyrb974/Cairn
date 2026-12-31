package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/monthly"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tasks"
)

func init() {
	register(command{
		name:    "tasks",
		summary: "scheduled tasks: inventory, payments, drift and weekly reports, expiry dates, overdue suspension (see cairn tasks help)",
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
	fs.StringVar(&f.tasks, "tasks", defaultTasks, "tasks file (model: tasks.example.json); tasks set in the console win")
	fs.StringVar(&f.settings, "finance", "finance.json", "finance settings file, for finance_sync")
	fs.DurationVar(&f.settle, "settle", 3*time.Second, "wait before checking that the panel followed a suspension")
}

// scheduler loads tasks.json and cairn.json, opens the store and builds
// the tasks. The caller closes the store.
func (f *tasksFlags) scheduler(ctx context.Context, env Env, cfg *tasks.Config, simulate, oneShot bool, logf func(string, ...any)) (*tasks.Scheduler, store.Store, error) {
	s, err := f.open(env)
	if err != nil {
		return nil, nil, err
	}
	st, err := openStore(ctx, env, s.cfg)
	if err != nil {
		return nil, nil, err
	}
	if err := s.attach(ctx, st, env, settingsFiles{tasks: cfg, finance: f.settings}); err != nil {
		st.Close(ctx)
		return nil, nil, err
	}
	if s.settings != nil {
		state := s.settings.State()
		if state.TasksOrigin == settings.Console && !oneShot {
			st.Close(ctx)
			return nil, nil, errConsoleTasks
		}
		if cfg == nil && s.dist.Tasks() != nil && !oneShot {
			st.Close(ctx)
			return nil, nil, errDistributionTasks
		}
		cfg = state.Tasks
	}
	if cfg == nil {
		st.Close(ctx)
		return nil, nil, fmt.Errorf("no %s, and no task set in the console", f.tasks)
	}
	if simulate && cfg.Overdue != nil {
		cp, o := *cfg, *cfg.Overdue
		o.Mode, o.Policy.Apply = tasks.ModeSimulation, false
		cp.Overdue = &o
		cfg = &cp
	}
	alerts := s.monitor(logf)
	deps := sessionDeps(s, st, alerts, f.settings, f.settle)
	deps.OneShot = oneShot
	if saver := s.selfBackupService(env, st, selfBackupFlags{config: f.config, finance: f.settings, tasks: f.tasks}); saver != nil {
		deps.SelfBackup = saver.Run
		deps.RestoreTest = func(ctx context.Context) (string, error) { return saver.Test(ctx, nil) }
	}
	list, err := tasks.Build(cfg, deps)
	if err != nil {
		st.Close(ctx)
		return nil, nil, err
	}
	runs, _ := st.(store.TaskRunStore)
	return &tasks.Scheduler{Tasks: list, Store: st, Lock: sharedTurn(st, logf), Timeout: f.timeout, Logf: logf, Alerts: alerts, Runs: runs}, st, nil
}

// errConsoleTasks: tasks set in the console are run by cairn web. A second
// process would run them twice.
var errConsoleTasks = errors.New("the tasks are set in the console: cairn web runs them, cairn tasks serve is not needed any more")

var errDistributionTasks = errors.New("the tasks come from the distribution: cairn web runs them, cairn tasks serve is not needed")

// file reads tasks.json; nil when the default one does not exist, since
// the tasks may be set in the console.
func (f *tasksFlags) file() (*tasks.Config, error) {
	cfg, err := tasks.LoadConfig(f.tasks)
	if errors.Is(err, os.ErrNotExist) && f.tasks == defaultTasks {
		return nil, nil
	}
	return cfg, err
}

const defaultTasks = "tasks.json"

// sessionDeps gives the tasks the adapters of cairn.json.
func sessionDeps(s *session, st store.Store, alerts *alert.Monitor, financePath string, settle time.Duration) tasks.Deps {
	op := liveOperator{s}
	d := tasks.Deps{
		Store: st, Collect: op.Collect, Resolve: op.Adapter, PaymentSources: op.PaymentSources, AllSources: s.books != nil,
		FinancePath: financePath, Settle: settle, Take: sharedKeys(st, log.Printf).Take, Alerts: alerts,
	}
	if s.settings != nil {
		d.Finance = s.settings.Finance
		d.MonthlyFile = func() monthly.Choice { return s.settings.State().Monthly }
	}
	return d
}

func tasksList(fs *flag.FlagSet) func(Env) error {
	var f tasksFlags
	f.bind(fs)
	return func(env Env) error {
		cfg, err := f.file()
		if err != nil {
			return err
		}
		if s, err := f.open(env); err == nil {
			ctx, cancel := f.context()
			defer cancel()
			defer s.withConsole(ctx, env, settingsFiles{tasks: cfg})()
			if s.settings != nil {
				cfg = s.settings.State().Tasks
			}
		}
		if cfg == nil {
			return fmt.Errorf("no %s, and no task set in the console", f.tasks)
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
			fmt.Fprintln(env.Out, "Aucune tâche active")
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
		if cfg.NoFiles {
			fmt.Fprintln(env.Out, "Rapports à lire dans la console")
		} else {
			fmt.Fprintf(env.Out, "Rapports dans %s\n", cfg.ReportsDir)
		}
		return nil
	}
}

func tasksRun(fs *flag.FlagSet) func(Env) error {
	var f tasksFlags
	f.bind(fs)
	name := fs.String("name", "", "task to run: inventory, finance_sync, drift_report, weekly_report, monthly_file, dues_reminder, expiry, self_backup, restore_test, backup_check, overdue (required)")
	simulate := fs.Bool("simulate", false, "overdue: report what would be suspended, whatever the mode in tasks.json")
	return func(env Env) error {
		if *name == "" {
			return errors.New("-name is required")
		}
		cfg, err := f.file()
		if err != nil {
			return err
		}
		ctx, cancel := f.context()
		defer cancel()
		s, st, err := f.scheduler(ctx, env, cfg, *simulate, true, func(format string, args ...any) {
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
		if *name != tasks.NameInventory && *name != tasks.NameFinanceSync && *name != tasks.NameSelfBackup && *name != tasks.NameRestoreTest {
			if cfg != nil {
				fmt.Fprintf(env.Out, "Rapport écrit dans %s\n", cfg.ReportsDir)
			} else {
				fmt.Fprintln(env.Out, "Rapport à lire dans la console, Tâches automatiques.")
			}
		}
		return nil
	}
}

func tasksServe(fs *flag.FlagSet) func(Env) error {
	var f tasksFlags
	f.bind(fs)
	return func(env Env) error {
		cfg, err := f.file()
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
		defer stop()
		s, st, err := f.scheduler(ctx, env, cfg, false, false, stampedLog(env))
		if errors.Is(err, errConsoleTasks) {
			fmt.Fprintln(env.Err, err) // not a failure: a service manager must not restart it
			return nil
		}
		if err != nil {
			return err
		}
		defer st.Close(context.Background())
		if len(s.Tasks) == 0 {
			return fmt.Errorf("no enabled task in %s", f.tasks)
		}
		turn := newDuty(st, s.Logf)
		defer keepBeat(st, turn, s.Logf)()
		defer turn.release()
		if !turn.take(ctx) {
			return nil
		}
		reportInterrupted(st, s.Alerts, s.Logf)
		s.Logf("tâches planifiées lancées (Ctrl-C pour arrêter)")
		var keep sync.WaitGroup
		keep.Go(func() {
			turn.keep(ctx)
			stop() // lost, or already stopping
		})
		s.Loop(ctx)
		keep.Wait()
		select {
		case <-turn.lost:
			return errDutyLost
		default:
			return nil
		}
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
