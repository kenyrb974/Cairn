package pterodactyl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// The panels give the measures of one server per request, and refuse more
// than 256 requests a minute for an account by default. That account may
// also be the one of a person: Cairn stays far below.
const (
	usagePace = 600 * time.Millisecond // between two requests
	// usageRound is how many servers are measured each time. With more, those
	// measured the longest ago come first.
	usageRound   = 180
	usageTimeout = 10 * time.Second // for one server
	// usageFailures is how many failures in a row make Cairn leave a node
	// alone until the next time.
	usageFailures = 3
)

type stats struct {
	Attributes struct {
		State     string `json:"current_state"`
		Resources struct {
			Memory int64   `json:"memory_bytes"`
			CPU    float64 `json:"cpu_absolute"` // 100: one whole core
			Disk   int64   `json:"disk_bytes"`
			NetRx  int64   `json:"network_rx_bytes"` // since the container started
			NetTx  int64   `json:"network_tx_bytes"`
			Uptime int64   `json:"uptime"` // milliseconds
		} `json:"resources"`
	} `json:"attributes"`
}

// Usage measures the servers with the client key; without one, nothing.
// GET /api/client/servers/{uuid}/resources for each. A node that does not
// answer does not stop the others.
func (a *Adapter) Usage(ctx context.Context) ([]core.Usage, error) {
	if a.power == nil {
		return nil, nil
	}
	servers, err := fetchAll[server](ctx, a, "/api/application/servers", nil)
	if err != nil {
		return nil, fmt.Errorf("servers: %w", err)
	}
	servers = slices.DeleteFunc(servers, func(s server) bool {
		return s.UUID == "" || s.Suspended || s.Status != nil && *s.Status != "" // suspended, being installed or moved
	})
	names := map[int]string{}
	if nodes, err := fetchAll[node](ctx, a, "/api/application/nodes", nil); err == nil {
		for _, n := range nodes {
			names[n.ID] = n.Name
		}
	}

	asked := map[string]time.Time{} // forgets the servers that are gone
	for _, s := range servers {
		asked[s.UUID] = a.asked[s.UUID]
	}
	a.asked = asked
	slices.SortStableFunc(servers, func(x, y server) int { return asked[x.UUID].Compare(asked[y.UUID]) })
	servers = servers[:min(len(servers), usageRound)]

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		out     []core.Usage
		first   error
		stop    bool
		failing = map[int]int{} // by node
		slots   = make(chan struct{}, 4)
		tick    = time.NewTicker(a.pace)
	)
	defer tick.Stop()
	for i, s := range servers {
		if i > 0 {
			select {
			case <-tick.C:
			case <-ctx.Done():
			}
		}
		slots <- struct{}{}
		mu.Lock()
		skip, end := failing[s.Node] >= usageFailures, stop || ctx.Err() != nil
		mu.Unlock()
		if end {
			break
		}
		a.asked[s.UUID] = time.Now()
		if skip {
			<-slots
			continue
		}
		wg.Go(func() {
			defer func() { <-slots }()
			u, err := a.measure(ctx, s)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if first == nil {
					first = fmt.Errorf("server %d: %w", s.ID, err)
				}
				failing[s.Node]++
				var se *httpx.StatusError
				if errors.As(err, &se) {
					switch se.Code {
					case http.StatusTooManyRequests:
						stop = true
					case http.StatusUnauthorized, http.StatusForbidden: // the key, not the server
						stop = len(out) == 0
					}
				}
				return
			}
			failing[s.Node] = 0
			u.Host = names[s.Node]
			out = append(out, u)
		})
	}
	wg.Wait()
	if len(out) == 0 && first != nil {
		return nil, first
	}
	return out, nil
}

func (a *Adapter) measure(ctx context.Context, s server) (core.Usage, error) {
	ctx, cancel := context.WithTimeout(ctx, usageTimeout)
	defer cancel()
	u := core.Usage{Ref: a.ref(s.ID), Kind: core.UsageServer, Name: s.Name}
	to, err := a.clientURL(core.Server{UUID: s.UUID}, "/resources")
	if err != nil {
		return u, err
	}
	var x stats
	if err := a.power.GetJSON(ctx, to, &x); err != nil {
		return u, err
	}
	u.At = time.Now()
	r := x.Attributes.Resources
	u.Uptime, u.Down = time.Duration(max(r.Uptime, 0))*time.Millisecond, x.Attributes.State == "offline"
	if u.Down {
		u.Uptime = 0
	}
	const mib = 1 << 20
	if s.Limits != nil {
		u.DiskUsed, u.DiskTotal = r.Disk, s.Limits.Disk*mib
	}
	if x.Attributes.State != "running" {
		return u, nil // its files still take room
	}
	if s.Limits != nil {
		u.MemUsed, u.MemTotal = r.Memory, s.Limits.Memory*mib
		if s.Limits.CPU > 0 { // without a limit, a share means nothing
			v := r.CPU / float64(s.Limits.CPU)
			u.CPU = &v
		}
	}
	u.NetInTotal, u.NetOutTotal = &r.NetRx, &r.NetTx
	return u, nil
}
