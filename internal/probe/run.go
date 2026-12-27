package probe

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/status"
)

// Every is the time between two looks.
const Every = time.Minute

const parallel = 20

// Runner looks at every check and remembers the last results.
type Runner struct {
	Prober Prober
	Checks func() []Check
	Now    func() time.Time

	mu      sync.Mutex
	results map[string]Result
	seen    map[string]Check // what each result is about
}

// Results are the last ones, by check. One whose check changed since, or
// that is too old to speak for the present, is left out.
func (r *Runner) Results() map[string]Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]Result{}
	for _, c := range r.Checks() {
		if x, ok := r.results[c.ID]; ok && r.seen[c.ID] == c && r.Now().Sub(x.At) <= status.MaxGap {
			out[c.ID] = x
		}
	}
	return out
}

// Round looks at everything once.
func (r *Runner) Round(ctx context.Context) {
	checks := r.Checks()
	got := make([]Reading, len(checks))
	each(len(checks), func(i int) { got[i] = r.Prober.Probe(ctx, checks[i]) })
	if ctx.Err() != nil {
		return // stopped in the middle: the failures mean nothing
	}
	r.offline(ctx, checks, got)
	if ctx.Err() != nil {
		return
	}
	now := r.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	next, seen := map[string]Result{}, map[string]Check{}
	for i, c := range checks {
		var last Result
		if r.seen[c.ID] == c {
			last = r.results[c.ID]
		}
		next[c.ID], seen[c.ID] = last.Next(c, got[i], now), c
	}
	r.results, r.seen = next, seen
}

// offline tells an outage of the checks from one of Cairn's own network.
// Only when none of those on the Internet answers is there a doubt.
func (r *Runner) offline(ctx context.Context, checks []Check, got []Reading) {
	outside := make([]bool, len(checks))
	failed := map[int]bool{}
	for i := range checks {
		if !got[i].OK {
			failed[i] = true
		}
	}
	if len(failed) == 0 {
		return
	}
	each(len(checks), func(i int) { outside[i] = r.Prober.Outside(ctx, checks[i]) })
	for i := range checks {
		if outside[i] && !failed[i] {
			return
		}
	}
	maps.DeleteFunc(failed, func(i int, _ bool) bool { return !outside[i] })
	if len(failed) == 0 || r.Prober.Online(ctx) {
		return
	}
	for i := range failed {
		got[i] = Reading{Reason: ReasonOffline}
	}
}

func each(n int, do func(int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallel)
	for i := range n {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			do(i)
		})
	}
	wg.Wait()
}
