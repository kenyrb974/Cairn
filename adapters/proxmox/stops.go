package proxmox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// stopOrders are the tasks that end the process of a guest. A reset does
// not: the guest starts again inside the same process.
var stopOrders = map[string]bool{
	"qmstop": true, "qmshutdown": true, "qmreboot": true, "qmsuspend": true, "qmigrate": true, "qmrollback": true, "qmrestore": true,
	"vzstop": true, "vzshutdown": true, "vzreboot": true, "vzsuspend": true, "vzmigrate": true, "vzrollback": true, "vzrestore": true,
	"hastop": true, "hashutdown": true, "hamigrate": true,
}

const (
	taskAudit = "Sys.Audit"
	// taskLead is how long before a stop its task may have begun: a guest
	// moves, or obeys, slowly.
	taskLead  = 6 * time.Hour
	taskNodes = 32 // asked at most
)

type task struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Start int64  `json:"starttime"`
	End   int64  `json:"endtime"` // 0: still running
}

// StopCause reads the tasks of the nodes about this guest: GET
// /nodes/{node}/tasks. Proxmox shows only its own tasks to a token without
// Sys.Audit, so without that right nothing is concluded.
func (a *Adapter) StopCause(ctx context.Context, ref core.SourceRef, from, to time.Time) (core.StopCause, error) {
	if ref != a.ref(ref.ID) {
		return "", core.ErrNotMine
	}
	if _, err := strconv.Atoi(ref.ID); err != nil {
		return "", core.ErrNotMine // a node
	}
	var rights struct {
		Data map[string]map[string]json.RawMessage `json:"data"`
	}
	if err := a.http.GetJSON(ctx, a.baseURL+"/api2/json/access/permissions", &rights); err != nil {
		return "", err
	}
	nodes, err := a.nodeNames(ctx)
	if err != nil {
		return "", err
	}
	if len(nodes) == 0 || len(nodes) > taskNodes {
		return "", fmt.Errorf("%d nodes to ask", len(nodes))
	}
	cause := core.StopUnexpected
	for _, node := range nodes { // it may have moved since
		if !audits(rights.Data, node) {
			return "", fmt.Errorf("the token has no %s on /nodes/%s", taskAudit, node)
		}
		// Backups of several guests at once name none of them.
		for _, only := range []string{"vmid=" + url.QueryEscape(ref.ID), "typefilter=vzdump"} {
			var resp struct {
				Data []task `json:"data"`
			}
			q := fmt.Sprintf("?source=all&limit=500&since=%d&until=%d&%s", from.Add(-taskLead).Unix(), to.Unix(), only)
			if err := a.http.GetJSON(ctx, a.baseURL+"/api2/json/nodes/"+url.PathEscape(node)+"/tasks"+q, &resp); err != nil {
				return "", fmt.Errorf("tasks of %s: %w", node, err)
			}
			for _, t := range resp.Data { // HA names a guest "vm:100"
				if t.Start > to.Unix() || t.End != 0 && t.End < from.Unix() || t.ID != "" && t.ID[strings.LastIndex(t.ID, ":")+1:] != ref.ID {
					continue
				}
				if stopOrders[t.Type] {
					return core.StopAsked, nil
				}
				if t.Type == "vzdump" { // in stop mode, it turns the guest off
					cause = core.StopPlanned
				}
			}
		}
	}
	return cause, nil
}

// audits reads a right that is given on a node, or on what is above it.
func audits(rights map[string]map[string]json.RawMessage, node string) bool {
	if own, listed := rights["/nodes/"+node]; listed {
		_, ok := own[taskAudit]
		return ok
	}
	return isTrue(rights["/nodes"][taskAudit]) || isTrue(rights["/"][taskAudit])
}

func (a *Adapter) nodeNames(ctx context.Context) ([]string, error) {
	var resp struct {
		Data []resource `json:"data"`
	}
	if err := a.http.GetJSON(ctx, a.baseURL+"/api2/json/cluster/resources?type=node", &resp); err != nil {
		return nil, fmt.Errorf("cluster resources: %w", err)
	}
	var out []string
	for _, r := range resp.Data {
		if r.Type != "node" {
			continue
		}
		if r.Status != "online" { // what it did cannot be read
			return nil, fmt.Errorf("node %s does not answer", r.Node)
		}
		out = append(out, r.Node)
	}
	return out, nil
}
