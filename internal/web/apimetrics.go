package web

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
)

// metricText writes figures in the text format of Prometheus, which Grafana,
// VictoriaMetrics and most monitoring tools read. All are gauges.
type metricText struct {
	sb   strings.Builder
	last string
}

var metricLabel = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// add writes one value. labels are names and values in turn. The lines of a
// metric must follow each other.
func (m *metricText) add(name, help string, v float64, labels ...string) {
	if name != m.last {
		m.sb.WriteString("# HELP " + name + " " + help + "\n# TYPE " + name + " gauge\n")
		m.last = name
	}
	m.sb.WriteString(name)
	for i := 0; i+1 < len(labels); i += 2 {
		m.sb.WriteString(map[bool]string{true: "{", false: ","}[i == 0] + labels[i] + `="` + metricLabel.Replace(strings.ToValidUTF8(labels[i+1], "")) + `"`)
	}
	if len(labels) > 0 {
		m.sb.WriteByte('}')
	}
	m.sb.WriteString(" " + strconv.FormatFloat(v, 'g', -1, 64) + "\n")
}

func (m *metricText) yes(name, help string, v bool, labels ...string) {
	n := 0.0
	if v {
		n = 1
	}
	m.add(name, help, n, labels...)
}

// apiMetrics gives each token what its rights show in the other routes.
// What is not known is absent, never zero.
func (s *Server) apiMetrics(w http.ResponseWriter, r *http.Request, c *apiCall) {
	ix, snap, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	var m metricText
	m.add("cairn_info", "Version of Cairn.", 1, "version", s.Version)
	for _, p := range s.health(r) {
		if p.State != healthOff {
			m.add("cairn_health", "State of a part of Cairn: 0 fine, 1 to look at, 2 broken.", float64(healthRank[p.State]-healthRank[healthOK]), "part", p.Key)
		}
	}
	if snap.Present {
		m.add("cairn_inventory_age_seconds", "Time since the systems were last read.", s.Now().Sub(snap.At).Seconds())
		s.inventoryMetrics(&m, ix)
	}
	if c.token.Has(store.ScopeInfra) {
		if snap.Present {
			backupMetrics(&m, ix)
		}
		if ms, ok := s.Store.(metrics.Store); ok {
			list, err := ms.UsageNow(r.Context(), s.Now().Add(-metrics.Every*3))
			if err != nil {
				s.apiUsageDown(w, r, err)
				return
			}
			machineMetrics(&m, list, r.URL.Query().Get("servers") == "1")
		}
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(m.sb.String()))
}

// inventoryMetrics gives the counts of /api/v1/stats.
func (s *Server) inventoryMetrics(m *metricText, ix *index) {
	for _, x := range ix.inv.Sources {
		m.yes("cairn_source_up", "1 when the system answered the last reading.", x.OK, "source", x.Name, "system", x.System)
	}
	st := core.ComputeStats(ix.inv).Sources
	count := func(name, help string, of func(core.SourceStats) int) {
		for _, x := range st {
			if n := of(x); n > 0 {
				m.add(name, help, float64(n), "source", x.Source)
			}
		}
	}
	count("cairn_customers", "Customers of a billing tool.", func(x core.SourceStats) int { return x.Customers })
	for _, x := range st {
		if x.Services == 0 {
			continue
		}
		for _, status := range []core.ServiceStatus{core.StatusActive, core.StatusSuspended, core.StatusExpired, core.StatusCancelled, core.StatusPending} {
			m.add("cairn_services", "Services of a billing tool, by status.", float64(x.ServicesByStatus[status]), "source", x.Source, "status", string(status))
		}
	}
	count("cairn_servers", "Servers of a panel.", func(x core.SourceStats) int { return x.Servers })
	for _, x := range st {
		if x.Servers > 0 {
			m.add("cairn_servers_suspended", "Suspended servers of a panel.", float64(x.ServersSuspended), "source", x.Source)
		}
	}
	count("cairn_ports", "Ports of a panel, used or free.", func(x core.SourceStats) int { return x.AllocationsTotal })
	for _, x := range st {
		if x.AllocationsTotal > 0 {
			m.add("cairn_ports_used", "Ports of a panel given to a server.", float64(x.AllocationsUsed), "source", x.Source)
		}
	}
	for _, sev := range []drift.Severity{drift.High, drift.Medium, drift.Low, drift.Info} {
		m.add("cairn_findings", "Anomalies, by severity.", float64(ix.drift.Counts[sev]), "severity", string(sev))
	}
	skipped := map[string]bool{}
	for _, x := range ix.drift.NotEvaluated {
		skipped[x.Code] = true
	}
	m.add("cairn_rules_not_evaluated", "Anomaly rules that could not be checked, for want of data.", float64(len(skipped)))
}

func backupMetrics(m *metricText, ix *index) {
	rows := ix.findCoverage(nil)
	states := map[string]int{"ok": 0, "stale": 0, "failed": 0, "uncovered": 0}
	for _, x := range rows {
		states[x.State]++
	}
	if len(rows) == 0 {
		return
	}
	for _, state := range slices.Sorted(maps.Keys(states)) {
		m.add("cairn_backup_targets", "Servers, VMs and containers by state of their backups.", float64(states[state]), "state", state)
	}
	for _, x := range rows {
		if x.LastOK != nil {
			m.add("cairn_backup_last_success_timestamp_seconds", "When the last good backup was made.", float64(x.LastOK.CreatedAt.Unix()), "ref", x.Target.String(), "name", x.Name, "kind", x.Kind)
		}
	}
}

// machineMetrics gives the recent measures. Servers of the panels are many:
// they come only when asked for.
func machineMetrics(m *metricText, list []metrics.Sample, servers bool) {
	list = slices.DeleteFunc(slices.Clone(list), func(x metrics.Sample) bool { return x.Kind == core.UsageServer && !servers })
	slices.SortFunc(list, func(a, b metrics.Sample) int { return cmp.Compare(a.Ref.String(), b.Ref.String()) })
	each := func(name, help string, of func(metrics.Sample) *float64, scale float64) {
		for _, x := range list {
			if v := of(x); v != nil {
				m.add(name, help, *v/scale, "ref", x.Ref.String(), "name", x.Name, "kind", x.Kind, "host", x.Host)
			}
		}
	}
	each("cairn_machine_cpu_ratio", "Processor in use, 0 to 1.", func(x metrics.Sample) *float64 { return x.CPU }, 100)
	each("cairn_machine_memory_ratio", "Memory in use, 0 to 1.", func(x metrics.Sample) *float64 { return x.Memory }, 100)
	each("cairn_machine_disk_ratio", "Disk in use, 0 to 1.", func(x metrics.Sample) *float64 { return x.Disk }, 100)
	each("cairn_machine_network_receive_bytes_per_second", "Network, received.", func(x metrics.Sample) *float64 { return x.NetIn }, 1)
	each("cairn_machine_network_transmit_bytes_per_second", "Network, sent.", func(x metrics.Sample) *float64 { return x.NetOut }, 1)
	each("cairn_machine_cpu_celsius", "Temperature of the processor.", func(x metrics.Sample) *float64 { return x.CPUTemp }, 1)
	each("cairn_machine_disk_celsius", "Temperature of the disks, the hottest when there are several.", func(x metrics.Sample) *float64 { return x.DiskTemp }, 1)
	each("cairn_machine_power_watts", "Power drawn.", func(x metrics.Sample) *float64 { return x.Power }, 1)
	each("cairn_machine_faults", "Parts of the machine in fault.", func(x metrics.Sample) *float64 {
		if !x.Checked {
			return nil
		}
		n := float64(len(x.Faults))
		return &n
	}, 1)
	each("cairn_machine_measured_timestamp_seconds", "When the machine was measured.", func(x metrics.Sample) *float64 {
		at := float64(x.At.UnixNano()) / float64(time.Second)
		return &at
	}, 1)
}
