// Package proxmox reads nodes, VMs and containers from Proxmox VE with one
// call, GET /api2/json/cluster/resources, then the hardware of each node.
// Collecting only reads.
//
// Use an API token with privilege separation and the PVEAuditor role on /.
// VM.PowerMgmt on the VMs sold as VPS lets Cairn restart them (power.go).
// Header: Authorization: PVEAPIToken=USER@REALM!TOKENID=SECRET
package proxmox

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

type Adapter struct {
	name    string
	baseURL string
	http    *httpx.Client
}

// New builds the adapter. token is "USER@REALM!TOKENID=SECRET". caFile
// may be empty; otherwise it is a PEM CA trusted for this source only.
func New(name, baseURL, token, caFile string) (*Adapter, error) {
	if !strings.Contains(token, "!") || !strings.Contains(token, "=") {
		return nil, fmt.Errorf("proxmox %q: token must look like user@realm!tokenid=secret", name)
	}
	c := httpx.New(map[string]string{
		"Authorization": "PVEAPIToken=" + token,
		"Accept":        "application/json",
	})
	if caFile != "" {
		if err := c.WithCAFile(caFile); err != nil {
			return nil, fmt.Errorf("proxmox %q: %w", name, err)
		}
	}
	return &Adapter{name: name, baseURL: strings.TrimRight(baseURL, "/"), http: c}, nil
}

func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }
func (a *Adapter) Name() string                        { return a.name }
func (a *Adapter) System() string                      { return "proxmox" }
func (a *Adapter) Kind() core.Kind                     { return core.KindHypervisor }

type resource struct {
	ID       string          `json:"id"`
	Type     string          `json:"type"`
	Node     string          `json:"node"`
	Status   string          `json:"status"`
	Name     string          `json:"name"`
	VMID     json.Number     `json:"vmid"`
	Template json.RawMessage `json:"template"`
}

func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	var resp struct {
		Data []resource `json:"data"`
	}
	if err := a.http.GetJSON(ctx, a.baseURL+"/api2/json/cluster/resources", &resp); err != nil {
		return nil, fmt.Errorf("cluster resources: %w", err)
	}
	if err := httpx.Listed(resp.Data); err != nil {
		return nil, fmt.Errorf("cluster resources: %w", err)
	}
	p := &core.Partial{}
	for _, r := range resp.Data {
		switch r.Type {
		case "node":
			p.Nodes = append(p.Nodes, core.Node{Ref: a.ref(r.Node), Name: r.Node, Status: r.Status})
		case "qemu", "lxc":
			id := r.VMID.String()
			if id == "" {
				id = r.ID[strings.LastIndex(r.ID, "/")+1:]
			}
			if _, err := strconv.Atoi(id); err != nil {
				return nil, fmt.Errorf("resource %q: invalid vmid", r.ID)
			}
			p.VMs = append(p.VMs, core.VM{
				Ref: a.ref(id), Name: r.Name, Kind: r.Type, NodeName: r.Node, Status: r.Status,
				Template: isTrue(r.Template),
			})
		}
	}
	a.readHardware(ctx, p.Nodes)
	if a.readRights(ctx, p.VMs) && len(p.VMs) == 0 {
		p.Warnings = append(p.Warnings, "aucune VM visible : il manque au jeton le droit VM.Audit (rôle PVEAuditor)")
	}
	return p, nil
}

func (a *Adapter) ref(id string) core.SourceRef {
	return core.SourceRef{System: "proxmox", Instance: a.name, ID: id}
}

// isTrue accepts 1, "1" and true.
func isTrue(raw json.RawMessage) bool {
	s := strings.Trim(string(raw), `"`)
	return s == "1" || s == "true"
}
