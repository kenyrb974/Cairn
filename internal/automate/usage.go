package automate

import (
	"context"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/metrics"
)

// UsageMetrics are the values that FromUsage gives.
var UsageMetrics = []string{"memory_percent", "cpu_percent", "disk_percent", "temperature_c", "disk_temperature_c", "power_w",
	"server_memory_percent", "server_cpu_percent", "machine_stops", "server_stops"}

// stopsIn is the time over which the triggers count the stops, like the alert.
const stopsIn = 24 * time.Hour

// FromUsage reads the machines in the measures that Cairn keeps. One that
// went silent stays in the list with its last, old measure: that is how its
// silence is noticed.
func FromUsage(st metrics.Store, now func() time.Time) func(context.Context) ([]Sample, error) {
	return func(ctx context.Context) ([]Sample, error) {
		list, err := st.UsageNow(ctx, now().Add(-metrics.KeepRecent))
		if err != nil {
			return nil, err
		}
		stops := map[string]float64{}
		ss, counted := st.(metrics.StopStore)
		if counted {
			halts, err := ss.Stops(ctx, now().Add(-stopsIn))
			if err != nil {
				return nil, err
			}
			for _, x := range halts {
				if x.Cause == core.StopUnexpected {
					stops[x.Ref.String()]++
				}
			}
		}
		var out []Sample
		for _, u := range list {
			s := Sample{Server: u.Kind == core.UsageServer, Ref: u.Ref.String(), Name: u.Name, At: u.At, Storage: u.Kind == core.UsageStorage}
			if s.Name == "" {
				s.Name = u.Ref.ID
			}
			if u.Host != "" {
				s.Name += " (" + u.Host + ")"
			}
			add := func(metric string, v *float64) {
				if v != nil {
					s.Metric, s.Value = metric, *v
					out = append(out, s)
				}
			}
			if counted && !s.Storage && !u.SeenUp.IsZero() { // those whose system says since when they run
				n := s
				// Known now, even of one that stays off and is not measured any more.
				n.Metric, n.Value, n.At = "machine_stops", stops[s.Ref], now()
				if s.Server {
					n.Metric = "server_stops"
				}
				out = append(out, n)
			}
			if s.Server { // of a customer: apart from the machines
				add("server_memory_percent", u.Memory)
				add("server_cpu_percent", u.CPU)
				continue
			}
			if u.Kind != core.UsageVM { // a hypervisor counts the cache of the guest as used
				add("memory_percent", u.Memory)
			}
			add("cpu_percent", u.CPU)
			add("disk_percent", u.Disk)
			add("temperature_c", u.CPUTemp)
			add("disk_temperature_c", u.DiskTemp)
			add("power_w", u.Power)
		}
		return out, nil
	}
}
