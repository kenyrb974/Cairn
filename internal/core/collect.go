package core

import (
	"context"
	"fmt"
	"log"
	"runtime/debug"
	"sort"
	"sync"
	"time"
)

// maxReserve is the most Collect keeps of the caller's deadline.
const maxReserve = 10 * time.Second

// Collect runs every collector in parallel and merges the results.
// A source that fails or panics is recorded in Errors and does not stop
// the others. When ctx has a deadline, the sources are cut a little before
// it, so that the caller still has time to save what was read.
func Collect(ctx context.Context, collectors []Collector, mapping Mapping, now func() time.Time) *Inventory {
	type result struct {
		idx int
		p   *Partial
		err error
	}
	results := make([]result, len(collectors))
	cctx, cancel := ctx, context.CancelFunc(func() {})
	if end, ok := ctx.Deadline(); ok {
		cctx, cancel = context.WithDeadline(ctx, end.Add(-min(time.Until(end)/5, maxReserve)))
	}
	defer cancel()
	var wg sync.WaitGroup
	for i, c := range collectors {
		wg.Add(1)
		go func(i int, c Collector) {
			defer wg.Done()
			p, err := collectOne(cctx, c)
			results[i] = result{i, p, err}
		}(i, c)
	}
	wg.Wait()

	inv := &Inventory{CollectedAt: now()}
	for i, c := range collectors {
		r := results[i]
		info := SourceInfo{Name: c.Name(), System: c.System(), Kind: c.Kind(), OK: r.err == nil, Unreachable: unreachable(r.err)}
		if m, ok := c.(BackupSource); ok {
			info.MaxAge = m.MaxAge()
		}
		if r.err == nil && r.p != nil {
			info.Tickets = r.p.Tickets
		}
		inv.Sources = append(inv.Sources, info)
		if r.err != nil {
			inv.Errors = append(inv.Errors, CollectError{Source: c.Name(), Err: r.err.Error()})
			continue
		}
		if r.p == nil {
			continue
		}
		inv.Customers = append(inv.Customers, r.p.Customers...)
		inv.Services = append(inv.Services, r.p.Services...)
		inv.Servers = append(inv.Servers, r.p.Servers...)
		inv.Nodes = append(inv.Nodes, r.p.Nodes...)
		inv.IPs = append(inv.IPs, r.p.IPs...)
		inv.Records = append(inv.Records, r.p.Records...)
		for _, w := range r.p.Warnings {
			inv.Warnings = append(inv.Warnings, CollectError{Source: c.Name(), Err: w})
		}
		inv.Zones = append(inv.Zones, r.p.Zones...)
		inv.Tunnels = append(inv.Tunnels, r.p.Tunnels...)
		inv.VMs = append(inv.VMs, r.p.VMs...)
		inv.Backups = append(inv.Backups, r.p.Backups...)
	}
	inv.Links = LinkServices(inv.Services, inv.Servers, mapping)
	sort.Slice(inv.Links, func(a, b int) bool {
		return inv.Links[a].Service.String() < inv.Links[b].Service.String()
	})
	LinkBackups(inv)
	return inv
}

// collectOne turns a panic in an adapter into an error of its source.
func collectOne(ctx context.Context, c Collector) (p *Partial, err error) {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("source %s: panic: %v\n%s", c.Name(), v, debug.Stack())
			p, err = nil, fmt.Errorf("internal error in the %s adapter: %v", c.System(), v)
		}
	}()
	return c.Collect(ctx)
}
