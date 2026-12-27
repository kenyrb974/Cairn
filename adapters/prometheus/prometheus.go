// Package prometheus reads from a Prometheus server what node_exporter
// (Linux) and windows_exporter say of the machines. Read-only: instant
// queries on /api/v1/query. Servers that speak the same language
// (VictoriaMetrics, Mimir, Thanos) answer the same way.
package prometheus

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

type Options struct {
	Name, URL   string
	User, Token string // both empty: no sign-in; User empty: bearer token
	Tenant      string // X-Scope-OrgID
	CA          string
}

type Adapter struct {
	o    Options
	base string
	http *httpx.Client
}

var _ core.Meter = (*Adapter)(nil)

// Limits on what one server may add.
const (
	maxMachines = 1000
	maxDisks    = 20      // of one machine
	minDisk     = 1 << 30 // smaller ones are boot partitions
	atOnce      = 4       // queries
)

func New(o Options) (*Adapter, error) {
	h := map[string]string{"Accept": "application/json"}
	switch {
	case o.User != "":
		h["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(o.User+":"+o.Token))
	case o.Token != "":
		h["Authorization"] = "Bearer " + o.Token
	}
	if o.Tenant != "" {
		h["X-Scope-OrgID"] = o.Tenant
	}
	c := httpx.New(h)
	if o.CA != "" {
		if err := c.WithCAFile(o.CA); err != nil {
			return nil, fmt.Errorf("prometheus %q: %w", o.Name, err)
		}
	}
	return &Adapter{o: o, base: strings.TrimRight(o.URL, "/") + "/api/v1/query", http: c}, nil
}

func (a *Adapter) Name() string    { return a.o.Name }
func (a *Adapter) System() string  { return "prometheus" }
func (a *Adapter) Kind() core.Kind { return core.KindMetrics }

// Collect only checks that machines are measured: the inventory does not
// change with them.
func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	list, err := a.names(ctx)
	if err != nil {
		return nil, err
	}
	p := &core.Partial{}
	if len(list) == 0 {
		p.Warnings = append(p.Warnings, "aucune machine : ce Prometheus ne lit ni node_exporter ni windows_exporter")
	}
	return p, nil
}

type point struct {
	labels map[string]string
	value  float64
}

// query runs an instant query. Values that are no number are left out.
func (a *Adapter) query(ctx context.Context, label, q string) ([]point, error) {
	var resp struct {
		Status string `json:"status"`
		Data   struct {
			Type   string `json:"resultType"`
			Result []struct {
				Metric map[string]string  `json:"metric"`
				Value  [2]json.RawMessage `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	err := a.http.GetWith(ctx, a.base+"?"+url.Values{"query": {q}}.Encode(), "prometheus "+label, nil, func(r io.Reader) error {
		return json.NewDecoder(r).Decode(&resp)
	})
	var ue *url.Error
	if errors.As(err, &ue) { // without the long query
		return nil, fmt.Errorf("prometheus %s: %w", label, ue.Err)
	}
	if err != nil {
		return nil, err
	}
	if resp.Status != "success" || resp.Data.Type != "vector" {
		return nil, &httpx.StatusError{Code: 404, URL: "prometheus " + label, Body: "not an answer of Prometheus"}
	}
	var out []point
	for _, r := range resp.Data.Result {
		var s string
		if json.Unmarshal(r.Value[1], &s) != nil {
			continue
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			continue
		}
		out = append(out, point{r.Metric, v})
	}
	return out, nil
}

// names lists the machines, with the name each gives itself.
func (a *Adapter) names(ctx context.Context) ([]point, error) {
	return a.query(ctx, "names", `node_uname_info or windows_os_hostname or windows_cs_hostname`)
}

// The rates cover five minutes, the time between two measures. Interfaces
// that repeat the traffic of another one are left out: bridges, tunnels,
// those of containers and of VMs.
const (
	virtualNICs = `lo|veth.*|br.*|vmbr.*|docker.*|virbr.*|tap.*|tun.*|wg.*|fw.*|bond.*|team.*|vlan.*|.*\\..*|cni.*|flannel.*|cali.*|vnet.*`
	memoryFS    = `tmpfs|devtmpfs|ramfs|rootfs|overlay|squashfs|iso9660|autofs|efivarfs|nsfs|nfs.*|cifs|smb.*|fuse.*|9p|ceph`
	cpuChips    = `coretemp|k10temp|zenpower|cpu_thermal|.*cpu.*`
	diskChips   = `drivetemp|nvme.*`
)

func rate(metric, filter string) string {
	return `sum by (instance) (rate(` + metric + `{` + filter + `}[5m]))`
}

// busy compares the idle time with all of it, so that it is right from the
// second reading on. Time waiting for a disk is idle time.
func busy(metric string) string {
	return `1 - sum by (instance) (rate(` + metric + `{mode=~"idle|iowait"}[5m])) / sum by (instance) (rate(` + metric + `{mode!~"guest.*"}[5m]))`
}

// hottest: the names of the chips are a metric of their own.
func hottest(chips string) string {
	return `max by (instance) (node_hwmon_temp_celsius * on (instance, chip) group_left (chip_name) max by (instance, chip, chip_name) (node_hwmon_chip_names{chip_name=~"` + chips + `"}))`
}

var queries = map[string]string{
	"cpu": busy("node_cpu_seconds_total") + ` or ` + busy("windows_cpu_time_total"),
	// Those already read five minutes ago: before that a rate is too low.
	"settled": `group by (instance) (node_uname_info offset 5m) or group by (instance) (windows_os_hostname offset 5m) or group by (instance) (windows_cs_hostname offset 5m)`,
	"memory": `max by (instance) (node_memory_MemTotal_bytes) or max by (instance) (windows_memory_physical_total_bytes)` +
		` or max by (instance) (windows_cs_physical_memory_bytes)`,
	"free memory": `max by (instance) (node_memory_MemAvailable_bytes) or max by (instance) (windows_memory_available_bytes)`,
	"net in":      rate("node_network_receive_bytes_total", `device!~"`+virtualNICs+`"`) + ` or ` + rate("windows_net_bytes_received_total", ""),
	"net out":     rate("node_network_transmit_bytes_total", `device!~"`+virtualNICs+`"`) + ` or ` + rate("windows_net_bytes_sent_total", ""),
	"cpu heat":    hottest(cpuChips),
	"disk heat":   hottest(diskChips),
	"disk size":   `node_filesystem_size_bytes{fstype!~"` + memoryFS + `"} or windows_logical_disk_size_bytes`,
	"disk free":   `node_filesystem_free_bytes{fstype!~"` + memoryFS + `"} or windows_logical_disk_free_bytes`,
	"disk avail":  `node_filesystem_avail_bytes{fstype!~"` + memoryFS + `"}`,
}

// Usage gives the machines, and their disks other than the one of the
// system.
func (a *Adapter) Usage(ctx context.Context) ([]core.Usage, error) {
	names, err := a.names(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	got := map[string][]point{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, atOnce)
	for label, q := range queries {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			list, e := a.query(ctx, label, q)
			mu.Lock()
			defer mu.Unlock()
			if e != nil {
				if err == nil {
					err = e
					cancel()
				}
				return
			}
			got[label] = list
		})
	}
	wg.Wait()
	if err != nil {
		return nil, err
	}
	of := func(label string) map[string]float64 {
		out := map[string]float64{}
		for _, p := range got[label] {
			out[p.labels["instance"]] = p.value
		}
		return out
	}
	cpu, memory, free, in, out := of("cpu"), of("memory"), of("free memory"), of("net in"), of("net out")
	cpuHeat, diskHeat, disks := of("cpu heat"), of("disk heat"), disksOf(got)
	settled := of("settled")
	young := func(id string, _ float64) bool { _, ok := settled[id]; return !ok }
	maps.DeleteFunc(in, young)
	maps.DeleteFunc(out, young)

	var list []core.Usage
	seen := map[string]bool{}
	slices.SortFunc(names, func(a, b point) int { return cmp.Compare(a.labels["instance"], b.labels["instance"]) })
	for _, n := range names {
		id := n.labels["instance"]
		if id == "" || seen[id] || len(seen) == maxMachines {
			continue
		}
		seen[id] = true
		host := id
		if h, _, err := net.SplitHostPort(id); err == nil {
			host = h
		}
		own := cmp.Or(n.labels["nodename"], n.labels["hostname"])
		u := core.Usage{Ref: core.SourceRef{System: "prometheus", Instance: a.o.Name, ID: id}, Kind: core.UsageNode, Name: cmp.Or(own, host), Aliases: []string{own, host},
			CPU: value(cpu, id), NetIn: value(in, id), NetOut: value(out, id), CPUTemp: value(cpuHeat, id), DiskTemp: value(diskHeat, id)}
		if total, ok := memory[id]; ok {
			if left, ok := free[id]; ok && left <= total {
				u.MemTotal, u.MemUsed = int64(total), int64(total-left)
			}
		}
		var others []core.Usage
		for _, d := range disks[id] {
			if d.mount == "/" || strings.EqualFold(d.mount, "C:") {
				u.DiskUsed, u.DiskTotal = int64(d.used), int64(d.total)
				continue
			}
			if d.total >= minDisk && len(others) < maxDisks {
				others = append(others, core.Usage{Ref: core.SourceRef{System: "prometheus", Instance: a.o.Name, ID: id + ":" + d.mount}, Kind: core.UsageStorage,
					Name: d.mount, Host: u.Name, DiskUsed: int64(d.used), DiskTotal: int64(d.total)})
			}
		}
		list = append(append(list, u), others...)
	}
	return list, nil
}

func value(from map[string]float64, id string) *float64 {
	if v, ok := from[id]; ok {
		return &v
	}
	return nil
}

type disk struct {
	mount       string
	used, total float64
}

// disksOf gives the file systems of each machine. One mounted at several
// places counts once, and those of a ZFS pool are one disk, as for the agent.
func disksOf(got map[string][]point) map[string][]disk {
	key := func(p point) string {
		return p.labels["instance"] + "\x00" + cmp.Or(p.labels["mountpoint"], p.labels["volume"])
	}
	free, avail := map[string]float64{}, map[string]float64{}
	for _, p := range got["disk free"] {
		free[key(p)] = p.value
	}
	for _, p := range got["disk avail"] {
		avail[key(p)] = p.value
	}
	list := got["disk size"]
	slices.SortFunc(list, func(a, b point) int {
		x, y := key(a), key(b)
		return cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(x, y)) // the shortest place first
	})
	found := map[string]*disk{}
	seen := map[string]bool{}
	order := map[string][]*disk{}
	for _, p := range list {
		id, mount := p.labels["instance"], cmp.Or(p.labels["mountpoint"], p.labels["volume"])
		left, ok := free[key(p)]
		if !ok || p.value <= 0 || mount == "" || seen[key(p)] || strings.HasPrefix(mount, "HarddiskVolume") {
			continue
		}
		seen[key(p)] = true
		used := p.value - left
		room, ok := avail[key(p)] // what is kept for root is not free
		if !ok {
			room = left
		}
		device := cmp.Or(p.labels["device"], mount)
		zfs := p.labels["fstype"] == "zfs"
		if zfs {
			device, _, _ = strings.Cut(device, "/")
			device = "zfs " + device
		}
		if d := found[id+"\x00"+device]; d != nil {
			if zfs { // each file system only knows what it uses itself
				d.used += used
				d.total += used
			}
			continue
		}
		d := &disk{mount: mount, used: used, total: used + room}
		found[id+"\x00"+device] = d
		order[id] = append(order[id], d)
	}
	out := map[string][]disk{}
	for id, l := range order {
		for _, d := range l {
			out[id] = append(out[id], *d)
		}
	}
	return out
}
