package proxmox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

const powerRight = "VM.PowerMgmt"

// readRights says which guests this token may restart: GET
// /access/permissions lists the rights of the token by path. A Proxmox that
// does not answer leaves them all as not allowed. blind: this token may see
// no guest at all, which Proxmox does not say otherwise.
func (a *Adapter) readRights(ctx context.Context, vms []core.VM) (blind bool) {
	var resp struct {
		Data map[string]map[string]json.RawMessage `json:"data"`
	}
	if err := a.http.GetJSON(ctx, a.baseURL+"/api2/json/access/permissions", &resp); err != nil {
		return false
	}
	blind = true
	for _, rights := range resp.Data {
		if _, ok := rights["VM.Audit"]; ok {
			blind = false
		}
	}
	// 1: also below this path. 0: on this path alone.
	below := isTrue(resp.Data["/"][powerRight]) || isTrue(resp.Data["/vms"][powerRight])
	for i := range vms {
		if own, listed := resp.Data["/vms/"+vms[i].Ref.ID]; listed {
			_, vms[i].Restart = own[powerRight]
		} else {
			vms[i].Restart = below
		}
	}
	return blind
}

// guest finds where a VM or a container is now: it may have moved to
// another node since the inventory.
func (a *Adapter) guest(ctx context.Context, id string) (resource, error) {
	var resp struct {
		Data []resource `json:"data"`
	}
	if err := a.http.GetJSON(ctx, a.baseURL+"/api2/json/cluster/resources?type=vm", &resp); err != nil {
		return resource{}, fmt.Errorf("cluster resources: %w", err)
	}
	for _, r := range resp.Data {
		if (r.Type == "qemu" || r.Type == "lxc") && r.VMID.String() == id && !isTrue(r.Template) {
			return r, nil
		}
	}
	return resource{}, &httpx.StatusError{Code: http.StatusNotFound}
}

func (a *Adapter) statusURL(r resource, what string) string {
	return a.baseURL + "/api2/json/nodes/" + url.PathEscape(r.Node) + "/" + r.Type + "/" + r.VMID.String() + "/status/" + what
}

// Server reads a guest as what a restart needs.
func (a *Adapter) Server(ctx context.Context, id string) (core.Server, error) {
	if _, err := strconv.Atoi(id); err != nil {
		return core.Server{}, fmt.Errorf("invalid vmid %q", id)
	}
	r, err := a.guest(ctx, id)
	if err != nil {
		return core.Server{}, err
	}
	return core.Server{Ref: a.ref(id), Name: r.Name, NodeID: r.Node}, nil
}

// PowerState: GET /nodes/{node}/{qemu|lxc}/{vmid}/status/current.
func (a *Adapter) PowerState(ctx context.Context, srv core.Server) (core.PowerState, error) {
	r, err := a.guest(ctx, srv.Ref.ID)
	if err != nil {
		return core.PowerState{}, err
	}
	var resp struct {
		Data struct {
			Status string `json:"status"`
			Uptime int64  `json:"uptime"` // seconds
		} `json:"data"`
	}
	if err := a.http.GetJSON(ctx, a.statusURL(r, "current"), &resp); err != nil {
		return core.PowerState{}, err
	}
	state := resp.Data.Status
	if state == "stopped" {
		state = "offline"
	}
	return core.PowerState{State: state, Uptime: time.Duration(resp.Data.Uptime) * time.Second}, nil
}

// Restart asks the system of the guest to stop, then starts it again: POST
// …/status/reboot. A guest that is off is started. Proxmox answers at once
// and does it in the background; it never cuts the power of a guest that
// does not obey.
func (a *Adapter) Restart(ctx context.Context, srv core.Server) error {
	r, err := a.guest(ctx, srv.Ref.ID)
	if err != nil {
		return err
	}
	what := "reboot"
	if r.Status == "stopped" {
		what = "start"
	}
	err = a.http.PostFormWrite(ctx, a.statusURL(r, what), "restart", url.Values{}, nil)
	var se *httpx.StatusError
	if errors.As(err, &se) && se.Code == http.StatusForbidden {
		return &core.Refusal{Reason: "le jeton de Proxmox n'a pas le droit VM.PowerMgmt sur cette machine"}
	}
	return err
}
