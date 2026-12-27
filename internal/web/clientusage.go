package web

import (
	"context"
	"errors"
	"slices"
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

// lastCurve gives a long curve made less than an hour ago, for the same server:
// reading a year for every service at each round would cost too much.
func lastCurve(before []tenant.Usage, u tenant.Usage, p tenant.UsagePeriod, start, now time.Time) *tenant.UsageCurve {
	i := slices.IndexFunc(before, func(x tenant.Usage) bool { return x.Service == u.Service && x.Server == u.Server })
	if i < 0 || !p.Hourly {
		return nil
	}
	c := before[i].Curve(p.Key)
	if c == nil || !c.Start.Equal(start) || now.Sub(c.Made) >= time.Hour || c.Made.After(now) {
		return nil
	}
	return c
}

// withoutPlayers takes out what the hoster does not show.
func withoutPlayers(c tenant.UsageCurve, hide bool) tenant.UsageCurve {
	if hide {
		c.Points = slices.Clone(c.Points)
		for i := range c.Points {
			c.Points[i].Players = nil
		}
	}
	return c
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
	born := map[string]time.Time{}
	for _, sv := range inv.Services {
		born[tenant.ID(sv.Ref.String())] = sv.CreatedAt
	}
	players := s.countsPlayers()
	show := players.Count && players.Show
	ix := tenant.NewIndex(inv, nil, nil)
	for _, c := range customers {
		view, err := ix.View(tenant.Access{Customer: c, Rights: tenant.OwnerRights()}, now)
		if errors.Is(err, tenant.ErrNoCustomer) {
			continue
		}
		if err != nil {
			return err
		}
		before, err := ts.ClientUsage(ctx, c)
		if err != nil {
			return err
		}
		for _, sv := range view.Services {
			server := view.ServerOf(inv, sv.ID) // "" when shared with someone else
			x, ok := latest[server]
			if server == "" || !ok {
				continue
			}
			u := tenant.Usage{Customer: c, Server: tenant.Hash(server), Service: sv.ID, At: x.At, CPU: x.CPU, Memory: x.Memory, Disk: x.Disk,
				MemoryUsed: x.MemoryUsed, MemoryTotal: x.MemoryTotal, DiskUsed: x.DiskUsed, DiskTotal: x.DiskTotal, ExpiresAt: x.At.Add(tenant.UsageTTL)}
			if show {
				u.Players, u.PlayersMax = x.Players, x.PlayersMax
			}
			for _, p := range tenant.UsagePeriods {
				start := p.Start(now)
				if c := lastCurve(before, u, p, start, now); c != nil {
					u.Curves = append(u.Curves, withoutPlayers(*c, !show))
					continue
				}
				points, err := ms.UsageHistory(ctx, server, start, p.Hourly)
				if err != nil {
					return err
				}
				// The server may have been someone else's before this service.
				points = slices.DeleteFunc(points, func(x metrics.Point) bool { return x.At.Before(born[sv.ID]) })
				u.Curves = append(u.Curves, withoutPlayers(tenant.UsageCurve{Period: p.Key, Start: start, Points: metrics.Reduce(points, start, p.Slice), Made: now}, !show))
			}
			if err := ts.SaveClientUsage(ctx, u); err != nil {
				return err
			}
		}
	}
	return nil
}
