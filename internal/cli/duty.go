package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/mongostore"
	"github.com/kenyrb974/cairn/internal/turn"
	"github.com/kenyrb974/cairn/internal/webkit"
)

// duty is the right to do the background work of a database: tasks,
// extensions, automations, measures. Two Cairn doing it would suspend,
// warn and import twice. The second one waits, its console open.
type duty struct {
	st    holder // nil: this store has a single user
	logf  func(string, ...any)
	who   string
	host  string
	retry time.Duration
	beat  time.Duration
	// lost is closed when another Cairn took the place, after this one
	// could not reach the database for a while.
	lost chan struct{}
	held atomic.Bool
	// after is the machine that had the place before, when this Cairn waited
	// for it.
	after string
}

// errDutyLost ends the program: a service manager starts it again, and it
// then waits for its turn.
var errDutyLost = errors.New("un autre Cairn utilise cette base : arrêt, pour ne rien faire en double")

type holder interface {
	Hold(ctx context.Context, who, host string) (ok bool, holder string, err error)
	Release(ctx context.Context, who string) error
}

func newDuty(st store.Store, logf func(string, ...any)) *duty {
	h, _ := st.(holder)
	host, _ := os.Hostname()
	return &duty{st: h, logf: logf, who: webkit.Token()[:16], host: host, retry: 10 * time.Second, beat: mongostore.BeatEvery, lost: make(chan struct{})}
}

func (d *duty) hold(ctx context.Context) (bool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return d.st.Hold(ctx, d.who, d.host)
}

// Active tells whether the background work is done here.
func (d *duty) Active() bool { return d.held.Load() }

// take waits for the place; false when ctx ended first.
func (d *duty) take(ctx context.Context) bool {
	if d.st == nil {
		return ctx.Err() == nil
	}
	told := false
	for ctx.Err() == nil {
		ok, host, err := d.hold(ctx)
		switch {
		case ok:
			if told {
				d.logf("les tâches de fond commencent ici")
			}
			d.held.Store(true)
			return true
		case ctx.Err() != nil:
			return false
		case err != nil:
			d.logf("tâches de fond en attente, base illisible : %v", err)
		case !told:
			told, d.after = true, host
			d.logf("un autre Cairn (%s) utilise cette base, ou vient d'être coupé : les tâches, extensions et automatisations attendent ici qu'il s'arrête, %s au plus après une coupure",
				host, mongostore.HoldFor)
		}
		select {
		case <-ctx.Done():
		case <-time.After(d.retry):
		}
	}
	return false
}

// keep holds the place until ctx ends, or the place is lost.
func (d *duty) keep(ctx context.Context) {
	if d.st == nil {
		<-ctx.Done()
		return
	}
	t := time.NewTicker(d.beat)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		ok, host, err := d.hold(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			d.logf("signe de vie non écrit : %v", err)
			continue
		}
		if !ok {
			d.logf("un autre Cairn (%s) a repris les tâches de fond pendant que la base ne répondait pas ici", host)
			d.held.Store(false)
			close(d.lost)
			return
		}
	}
}

// release lets another Cairn start at once. Call it once the work ended.
func (d *duty) release() {
	d.held.Store(false)
	if d.st == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := d.st.Release(ctx, d.who); err != nil {
		d.logf("place non libérée : %v", err)
	}
}

// sharedTurn is the lock of what touches the connected systems.
func sharedTurn(st store.Store, logf func(string, ...any)) turn.Lock {
	p, _ := st.(turn.Place)
	return &turn.Shared{Place: p, Beat: mongostore.BeatEvery, Logf: logf}
}

// myTurn waits until no console, task or other command acts on the connected
// systems. release must be called once.
func myTurn(ctx context.Context, env Env, st store.Store) (release func(), err error) {
	l := sharedTurn(st, stderrLog(env))
	if l.TryLock() {
		return l.Unlock, nil
	}
	fmt.Fprintln(env.Out, "Une autre action est en cours : j'attends qu'elle se termine…")
	if !turn.Wait(ctx, l) {
		return nil, errors.New("another action is still running, nothing was done: try again in a moment, or wait longer with -timeout")
	}
	return l.Unlock, nil
}

// sharedKeys reserves the servers that operations work on.
func sharedKeys(st store.Store, logf func(string, ...any)) *turn.Keys {
	p, _ := st.(turn.Places)
	return &turn.Keys{Places: p, Beat: mongostore.BeatEvery, Logf: logf}
}
