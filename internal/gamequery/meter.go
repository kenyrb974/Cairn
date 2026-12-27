package gamequery

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Meter counts the players of the servers of the panels. It remembers how
// each one answers, and tries again from time to time those that do not.
type Meter struct {
	Servers func(ctx context.Context) ([]core.Server, error)
	Now     func() time.Time

	ask func(context.Context, Protocol, netip.AddrPort) (Answer, error) // tests; nil: Ask

	mu    sync.Mutex
	known map[string]*state // by reference
}

type state struct {
	way  *way
	next time.Time // of the next search
	wait time.Duration
}

type way struct {
	protocol Protocol
	addr     netip.AddrPort
}

const (
	// atOnce servers are asked at the same time.
	atOnce = 32
	// maxPorts are tried on each server: many games answer on a port next to
	// the one of the game.
	maxPorts = 4
	// A server that does not answer is searched again after firstWait, then
	// after twice as long, up to lastWait.
	firstWait = 5 * time.Minute
	lastWait  = time.Hour
	// enough leaves the recorder time to save.
	enough = 90 * time.Second
)

// ports gives the addresses to try, the main one first.
func ports(s core.Server) []netip.AddrPort {
	var out []netip.AddrPort
	seen := map[uint16]int{}
	for _, ep := range s.Endpoints {
		if !Allowed(ep) || seen[ep.Port()] == 0 && len(seen) == maxPorts || seen[ep.Port()] >= 2 {
			continue
		}
		seen[ep.Port()]++
		out = append(out, ep)
	}
	return out
}

// Usage implements core.Meter. A server that does not answer has no measure:
// it may be off, or not be a game.
func (m *Meter) Usage(ctx context.Context) ([]core.Usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	servers, err := m.Servers(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, enough)
	defer cancel()
	now, before := m.Now(), m.known
	m.known = map[string]*state{}
	type job struct {
		server core.Server
		state  *state
		out    *core.Usage
	}
	var jobs []*job
	for _, s := range servers {
		// An extension chooses the addresses of its servers: asking them would
		// lend it the network of Cairn.
		if s.Suspended || s.Ref.System == core.SystemExtension || len(ports(s)) == 0 {
			continue
		}
		key := s.Ref.String()
		st := before[key]
		if st == nil {
			st = &state{}
		}
		if st.way != nil && !slices.Contains(ports(s), st.way.addr) {
			*st = state{}
		}
		m.known[key] = st
		if st.way != nil || !now.Before(st.next) {
			jobs = append(jobs, &job{server: s, state: st})
		}
	}
	// Those that answer first, then those waiting the longest.
	slices.SortStableFunc(jobs, func(a, b *job) int {
		if (a.state.way != nil) != (b.state.way != nil) {
			if a.state.way != nil {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.state.next.UnixNano(), b.state.next.UnixNano())
	})
	var wg sync.WaitGroup
	turn := make(chan struct{}, atOnce)
	for _, j := range jobs {
		select {
		case turn <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break // the others come first next time
		}
		wg.Go(func() {
			defer func() { <-turn }()
			if a, ok := m.count(ctx, j.server, j.state, now); ok {
				players := float64(a.Players)
				j.out = &core.Usage{Ref: j.server.Ref, Kind: core.UsageServer, Name: j.server.Name, Players: &players, PlayersMax: a.Max, Extra: true}
			}
		})
	}
	wg.Wait()
	var out []core.Usage
	for _, j := range jobs {
		if j.out != nil {
			out = append(out, *j.out)
		}
	}
	return out, nil
}

func (m *Meter) count(ctx context.Context, s core.Server, st *state, now time.Time) (Answer, bool) {
	ask := m.ask
	if ask == nil {
		ask = Ask
	}
	if st.way != nil {
		if a, err := ask(ctx, st.way.protocol, st.way.addr); err == nil {
			st.next, st.wait = time.Time{}, 0
			return a, true
		}
		if now.Before(st.next) {
			return Answer{}, false
		}
	}
	for _, addr := range ports(s) {
		answers := make([]*Answer, len(Protocols))
		var wg sync.WaitGroup
		for i, p := range Protocols {
			wg.Go(func() {
				if a, err := ask(ctx, p, addr); err == nil {
					answers[i] = &a
				}
			})
		}
		wg.Wait()
		for i, a := range answers {
			if a != nil {
				*st = state{way: &way{Protocols[i], addr}}
				return *a, true
			}
		}
	}
	if ctx.Err() == nil {
		st.wait = min(max(2*st.wait, firstWait), lastWait)
		st.next = now.Add(st.wait)
	}
	return Answer{}, false
}
