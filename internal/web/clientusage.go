package web

import (
	"context"
	"errors"
	"time"

	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/tenant"
)

// PublishUsage prepares what each customer sees of their servers' measures.
// Call it after a round of measures.
func (s *Server) PublishUsage(ctx context.Context) {
	if err := s.publishUsage(ctx); err != nil && ctx.Err() == nil {
		s.Logf("espace client : mesures non préparées : %v", err)
	}
}

func (s *Server) publishUsage(ctx context.Context) error {
	ts, ok := s.portalStore()
	ms, measured := s.Store.(metrics.Store)
	if !ok || !measured {
		return nil
	}
	set, err := ts.PortalSettings(ctx)
	if err != nil || !set.Open {
		return err
	}
	now := s.Now().UTC().Truncate(time.Millisecond)
	list, err := ms.UsageNow(ctx, now.Add(-3*metrics.Every))
	if err != nil || len(list) == 0 {
		return err
	}
	latest := map[string]metrics.Sample{}
	for _, x := range list {
		latest[x.Ref.String()] = x
	}
	customers, err := ts.OwnedCustomers(ctx, now)
	if err != nil {
		return err
	}
	inv, _, err := s.loadInventory(ctx)
	if err != nil {
		return err
	}
	ix := tenant.NewIndex(inv, nil, nil)
	for _, c := range customers {
		view, err := ix.View(tenant.Access{Customer: c, Rights: tenant.OwnerRights()}, now)
		if errors.Is(err, tenant.ErrNoCustomer) {
			continue
		}
		if err != nil {
			return err
		}
		for _, sv := range view.Services {
			server := view.ServerOf(inv, sv.ID) // "" when shared with someone else
			x, ok := latest[server]
			if server == "" || !ok {
				continue
			}
			u := tenant.Usage{Customer: c, Service: sv.ID, At: x.At, CPU: x.CPU, Memory: x.Memory, Disk: x.Disk,
				MemoryUsed: x.MemoryUsed, MemoryTotal: x.MemoryTotal, DiskUsed: x.DiskUsed, DiskTotal: x.DiskTotal, ExpiresAt: x.At.Add(tenant.UsageTTL)}
			for _, p := range tenant.UsagePeriods {
				start := p.Start(now)
				points, err := ms.UsageHistory(ctx, server, start, p.Hourly)
				if err != nil {
					return err
				}
				u.Curves = append(u.Curves, tenant.UsageCurve{Period: p.Key, Start: start, Points: metrics.Reduce(points, start, p.Slice)})
			}
			if err := ts.SaveClientUsage(ctx, u); err != nil {
				return err
			}
		}
	}
	return nil
}
