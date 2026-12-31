package extension

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kenyrb974/cairn/internal/extension/sandbox"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// session is one run of an extension's program.
type session struct {
	r         *runner
	m         *Manifest
	proc      *sandbox.Process
	conn      *conn
	customer  string                      // the only one it knows, when it draws their page
	view      atomic.Pointer[tenant.View] // what this customer has
	acting    atomic.Bool                 // it handles a form of theirs
	sender    tenant.Rights               // of who sent this form, set before acting
	granted   []string
	config    map[string]string
	tokenHash [sha256.Size]byte
	revoked   atomic.Bool // the token no longer works
	cut       atomic.Bool // because an administrator said so
	ready     atomic.Bool
	alerts    *bucket
	events    *bucket // sent to other extensions
	hooks     *bucket // received from other programs
	starts    *bucket // long works
	notices   *bucket // to the customers
}

// explain adds what is known about the end of the program.
func (ses *session) explain(err error) error {
	select {
	case <-ses.proc.Done():
		why := "le programme s'est arrêté"
		if e := ses.proc.Err(); e != nil {
			why += " (" + e.Error() + ")"
		}
		// Its last words may still be on their way.
		for i := 0; i < 20 && ses.r.log.lastLine() == ""; i++ {
			time.Sleep(5 * time.Millisecond)
		}
		if l := ses.r.log.lastLine(); l != "" {
			why += ". Dernière ligne de son journal : " + cut(l, 200)
		}
		return errors.New(why)
	case <-time.After(200 * time.Millisecond):
		return err
	}
}

func (ses *session) serve(ctx context.Context) error {
	r, t := ses.r, ses.r.s.Timing
	bg, cancel := context.WithCancel(ses.conn.ctx)
	var work sync.WaitGroup
	defer work.Wait()
	defer cancel()
	work.Go(func() { r.box.deliver(bg, ses) })
	work.Go(func() { r.box.runTasks(bg, ses) })
	work.Go(func() { ses.readSource(bg) })

	health := make(chan error, 1)
	asking := false
	missed := 0
	healthTick, watch, beat, trial := time.NewTicker(t.Health), time.NewTicker(t.Watch), time.NewTicker(Stale/6), time.NewTimer(t.Trial)
	defer healthTick.Stop()
	defer watch.Stop()
	defer beat.Stop()
	defer trial.Stop()
	cpu := cpuMeter{window: t.CPUWindow}

	for {
		select {
		case <-ctx.Done():
			ses.ready.Store(false)
			r.setState(ctx, StateStopping, "")
			cancel()
			ses.stop()
			return ctx.Err()
		case <-ses.proc.Done():
			return ses.explain(errClosed)
		case <-ses.conn.ctx.Done():
			return ses.explain(context.Cause(ses.conn.ctx))
		case <-healthTick.C:
			if asking {
				continue
			}
			asking = true
			work.Go(func() {
				c, cancel := context.WithTimeout(bg, t.HealthTimeout)
				defer cancel()
				var h protocol.HealthResult
				err := ses.conn.call(c, protocol.MethodHealth, struct{}{}, &h)
				if err == nil && !h.OK {
					err = fmt.Errorf("elle se déclare en panne : %s", cut(h.Detail, 200))
				}
				health <- err
			})
		case err := <-health:
			asking = false
			if err == nil {
				missed = 0
			} else if missed++; missed >= maxMissedHealth {
				return ses.explain(fmt.Errorf("elle ne répond plus correctement : %w", err))
			}
		case <-watch.C:
			u, err := ses.proc.Usage()
			if err != nil {
				continue // it is ending
			}
			pct := cpu.add(r.s.Now(), u.CPU)
			r.mu.Lock()
			r.st.MemoryBytes, r.st.CPUPercent = u.MemoryBytes, pct
			r.mu.Unlock()
			if u.MemoryBytes > ses.m.MemoryBytes() {
				return fmt.Errorf("elle a dépassé sa limite de mémoire : %d Mo utilisés, %d permis", u.MemoryBytes>>20, ses.m.MemoryBytes()>>20)
			}
			if cpu.full() && pct > float64(ses.m.CPUPercent()) {
				return fmt.Errorf("elle a dépassé sa limite de processeur : %.0f %% d'un cœur en moyenne, %d %% permis", pct, ses.m.CPUPercent())
			}
		case <-beat.C:
			r.publish(ctx)
		case <-trial.C:
			if r.ext.Trial && missed == 0 {
				if _, err := change(ctx, r.s.Store, r.ext.ID, func(e *store.Extension) error {
					if e.Version == r.ext.Version {
						e.Trial = false
					}
					return nil
				}); err == nil {
					r.ext.Trial = false
				}
			}
			if r.ext.Trial { // not healthy just now, or the database was away
				trial.Reset(t.Health)
			}
		}
	}
}

// stop asks politely, then not.
func (ses *session) stop() {
	wait := ses.r.s.Timing.Stop
	c, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	_ = ses.conn.call(c, protocol.MethodShutdown, struct{}{}, nil)
	_ = ses.proc.Stdin.Close()
	select {
	case <-ses.proc.Done():
	case <-time.After(wait):
		ses.r.log.add(ses.r.s.Now(), "cairn", "elle ne s'est pas arrêtée à temps : arrêt forcé")
	}
}

// cpuMeter averages the processor use over a window.
type cpuMeter struct {
	window time.Duration
	points []cpuPoint
}

type cpuPoint struct {
	at  time.Time
	cpu time.Duration
}

func (c *cpuMeter) add(at time.Time, cpu time.Duration) float64 {
	c.points = append(c.points, cpuPoint{at, cpu})
	for len(c.points) > 2 && at.Sub(c.points[1].at) >= c.window {
		c.points = c.points[1:]
	}
	first := c.points[0]
	if d := at.Sub(first.at); d > 0 {
		return 100 * float64(cpu-first.cpu) / float64(d)
	}
	return 0
}

// full reports whether the window is covered: a busy start is allowed.
func (c *cpuMeter) full() bool {
	return len(c.points) > 1 && c.points[len(c.points)-1].at.Sub(c.points[0].at) >= c.window
}
