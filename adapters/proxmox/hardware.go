package proxmox

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// hardwareWait bounds the reading of the hardware: Proxmox asks each disk
// for its health, and one that is dying may take long to answer.
const hardwareWait = 20 * time.Second

// readHardware completes the nodes that are up, with two calls each. The
// role PVEAuditor is enough (Sys.Audit). A node that refuses or does not
// answer in time keeps no hardware: the inventory is right without it.
func (a *Adapter) readHardware(ctx context.Context, nodes []core.Node) {
	ctx, cancel := context.WithTimeout(ctx, hardwareWait)
	defer cancel()
	var wg sync.WaitGroup
	free := make(chan struct{}, 4)
	for i := range nodes {
		if nodes[i].Status != "online" {
			continue
		}
		wg.Go(func() {
			free <- struct{}{}
			defer func() { <-free }()
			nodes[i].Hardware = a.hardware(ctx, nodes[i].Name)
		})
	}
	wg.Wait()
}

func (a *Adapter) hardware(ctx context.Context, node string) *core.Hardware {
	base := a.baseURL + "/api2/json/nodes/" + url.PathEscape(node)
	var status struct {
		Data struct {
			CPU struct {
				Model   string `json:"model"`
				Sockets int    `json:"sockets"`
				CPUs    int    `json:"cpus"`
			} `json:"cpuinfo"`
			Memory struct {
				Total int64 `json:"total"`
			} `json:"memory"`
			Version string `json:"pveversion"` // pve-manager/8.2.2/9355359cd7afbae4
			Kernel  struct {
				Release string `json:"release"`
			} `json:"current-kernel"`
		} `json:"data"`
	}
	var disks struct {
		Data []diskEntry `json:"data"`
	}
	statusErr := a.http.GetJSON(ctx, base+"/status", &status)
	disksErr := a.http.GetJSON(ctx, base+"/disks/list", &disks)
	if statusErr != nil && disksErr != nil {
		return nil
	}
	h := &core.Hardware{}
	if d := status.Data; statusErr == nil {
		h.CPU, h.Sockets, h.Threads, h.Memory, h.Kernel = strings.TrimSpace(d.CPU.Model), d.CPU.Sockets, d.CPU.CPUs, d.Memory.Total, d.Kernel.Release
		if parts := strings.Split(d.Version, "/"); len(parts) > 1 {
			h.System = "Proxmox VE " + parts[1]
		}
	}
	if disksErr == nil {
		h.DisksRead = true
		for _, d := range disks.Data {
			h.Disks = append(h.Disks, d.disk())
		}
		slices.SortFunc(h.Disks, func(a, b core.Disk) int { return cmp.Compare(a.Path, b.Path) })
	}
	return h
}

type diskEntry struct {
	DevPath string          `json:"devpath"`
	Model   string          `json:"model"`
	Serial  string          `json:"serial"`
	Type    string          `json:"type"`
	Size    int64           `json:"size"`
	Health  string          `json:"health"`
	Wearout json.RawMessage `json:"wearout"` // percent left, or "N/A"
}

func (d diskEntry) disk() core.Disk {
	out := core.Disk{Path: d.DevPath, Model: known(d.Model), Serial: known(d.Serial), Type: known(d.Type), Size: d.Size}
	switch health := strings.ToUpper(strings.TrimSpace(d.Health)); {
	case health == "PASSED" || health == "OK": // ATA and NVMe, SCSI
		out.Health = core.DiskOK
	case strings.HasPrefix(health, "FAIL"):
		out.Health = core.DiskFailing
	case known(health) != "" && health != "N/A": // SCSI names the cause, e.g. "HARDWARE IMPENDING FAILURE..."
		out.Health = core.DiskFailing
	}
	if left, err := strconv.ParseFloat(string(bytes.Trim(d.Wearout, `"`)), 64); err == nil && left >= 0 && left <= 100 {
		worn := 100 - int(left)
		out.Worn = &worn
	}
	return out
}

// known drops what Proxmox writes when it does not know.
func known(s string) string {
	if s = strings.TrimSpace(s); strings.EqualFold(s, "unknown") {
		return ""
	}
	return s
}
