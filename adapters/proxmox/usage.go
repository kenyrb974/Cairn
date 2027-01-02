package proxmox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// usageResource holds the measures of cluster/resources. netin and netout
// are bytes counted since the guest started.
type usageResource struct {
	resource
	Storage string          `json:"storage"`
	Shared  json.RawMessage `json:"shared"` // 1, or true
	CPU     *float64        `json:"cpu"`
	Mem     float64         `json:"mem"`
	MaxMem  float64         `json:"maxmem"`
	Disk    float64         `json:"disk"`
	MaxDisk float64         `json:"maxdisk"`
	NetIn   *float64        `json:"netin"`
	NetOut  *float64        `json:"netout"`
	Uptime  int64           `json:"uptime"` // seconds
}

// Usage measures the nodes, the running guests and the storages with one
// call, and the network of each node with one more: cluster/resources does
// not have it.
func (a *Adapter) Usage(ctx context.Context) ([]core.Usage, error) {
	var resp struct {
		Data []usageResource `json:"data"`
	}
	if err := a.http.GetJSON(ctx, a.baseURL+"/api2/json/cluster/resources", &resp); err != nil {
		return nil, fmt.Errorf("cluster resources: %w", err)
	}
	var out []core.Usage
	shared := map[string]bool{}
	for _, r := range resp.Data {
		u := core.Usage{Host: r.Node, Name: r.Name, CPU: r.CPU, MemUsed: int64(r.Mem), MemTotal: int64(r.MaxMem),
			DiskUsed: int64(r.Disk), DiskTotal: int64(r.MaxDisk), Uptime: time.Duration(max(r.Uptime, 0)) * time.Second}
		switch r.Type {
		case "node":
			if r.Status != "online" {
				continue
			}
			u.Ref, u.Kind, u.Name, u.Host = a.ref(r.Node), core.UsageNode, r.Node, ""
			u.NetIn, u.NetOut = a.nodeNetwork(ctx, r.Node)
		case "qemu", "lxc":
			if r.VMID == "" || isTrue(r.Template) {
				continue
			}
			u.Ref, u.Kind = a.ref(r.VMID.String()), core.UsageContainer
			if r.Type == "qemu" {
				u.Kind = core.UsageVM
			}
			if r.Status != "running" {
				if r.Status == "stopped" {
					out = append(out, core.Usage{Ref: u.Ref, Kind: u.Kind, Name: u.Name, Host: u.Host, Down: true})
				}
				continue
			}
			if r.Type == "qemu" {
				if r.Disk == 0 { // Proxmox cannot see inside the disk of a VM
					u.DiskTotal = 0
				}
			}
			u.NetInTotal, u.NetOutTotal = counter(r.NetIn), counter(r.NetOut)
		case "storage":
			if r.Status != "available" || isTrue(r.Shared) && shared[r.Storage] {
				continue // a shared storage is listed once per node
			}
			u.Ref, u.Kind, u.Name = a.ref(r.ID), core.UsageStorage, r.Storage
			u.CPU, u.MemTotal, u.Uptime = nil, 0, 0
			if isTrue(r.Shared) {
				shared[r.Storage] = true
				u.Ref, u.Host = a.ref("storage/"+r.Storage), ""
			}
		default:
			continue
		}
		out = append(out, u)
	}
	return out, nil
}

func counter(v *float64) *int64 {
	if v == nil {
		return nil
	}
	n := int64(*v)
	return &n
}

// nodeNetwork reads the last known rates of a node, in bytes per second.
// A node that does not give them is still measured for the rest.
func (a *Adapter) nodeNetwork(ctx context.Context, node string) (in, out *float64) {
	var resp struct {
		Data []struct {
			Time   int64    `json:"time"`
			NetIn  *float64 `json:"netin"`
			NetOut *float64 `json:"netout"`
		} `json:"data"`
	}
	err := a.http.GetJSON(ctx, a.baseURL+"/api2/json/nodes/"+url.PathEscape(node)+"/rrddata?timeframe=hour&cf=AVERAGE", &resp)
	if err != nil {
		return nil, nil
	}
	var newest int64
	for _, d := range resp.Data {
		if d.NetIn != nil && d.NetOut != nil && d.Time > newest {
			newest, in, out = d.Time, d.NetIn, d.NetOut
		}
	}
	// The end of the list is empty while Proxmox fills it. Compared with its
	// own clock: the newest entry, filled or not.
	last := newest
	for _, d := range resp.Data {
		last = max(last, d.Time)
	}
	if time.Duration(last-newest)*time.Second > 10*time.Minute {
		return nil, nil
	}
	return in, out
}
