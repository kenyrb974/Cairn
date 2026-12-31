package memory

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/metrics"
)

func (s *Store) SaveUsage(_ context.Context, list []metrics.Sample) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usage = append(s.usage, list...)
	return nil
}

func (s *Store) UsageNow(_ context.Context, since time.Time) ([]metrics.Sample, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	last := map[string]metrics.Sample{}
	for _, x := range s.usage {
		if k := x.Ref.String(); !x.At.Before(since) && !x.At.Before(last[k].At) {
			last[k] = x
		}
	}
	var out []metrics.Sample
	for _, x := range last {
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b metrics.Sample) int { return strings.Compare(a.Ref.String(), b.Ref.String()) })
	return out, nil
}

func (s *Store) UsageHistory(_ context.Context, ref string, since time.Time, hourly bool) ([]metrics.Point, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hourly {
		since = since.Truncate(time.Hour)
	}
	var out []metrics.Point
	for _, x := range s.usage {
		if x.Ref.String() == ref && !x.At.Before(since) {
			out = append(out, x.Point())
		}
	}
	slices.SortStableFunc(out, func(a, b metrics.Point) int { return a.At.Compare(b.At) })
	if hourly {
		out = metrics.Reduce(out, since, time.Hour)
	}
	return out, nil
}

func (s *Store) SaveStops(_ context.Context, list []metrics.Stop) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range list {
		i := slices.IndexFunc(s.stops, func(y metrics.Stop) bool { return x.Ref == y.Ref && x.From.Equal(y.From) })
		if i < 0 {
			s.stops = append(s.stops, x)
		} else {
			s.stops[i] = x
		}
	}
	return nil
}

func (s *Store) Stops(_ context.Context, since time.Time) ([]metrics.Stop, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []metrics.Stop
	for _, x := range s.stops {
		if !x.Seen.Before(since) {
			out = append(out, x)
		}
	}
	slices.SortStableFunc(out, func(a, b metrics.Stop) int { return b.Seen.Compare(a.Seen) })
	return out, nil
}
