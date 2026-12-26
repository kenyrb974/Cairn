package pterodactyl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
)

// A server like another one, through the Application API. The key needs the
// right to write servers.

type moldServer struct {
	server
	Description string `json:"description"`
	Egg         int    `json:"egg"`
	Features    struct {
		Databases   *int `json:"databases"` // null: no limit
		Allocations *int `json:"allocations"`
		Backups     int  `json:"backups"`
	} `json:"feature_limits"`
	Container struct {
		Startup     string         `json:"startup_command"`
		Image       string         `json:"image"`
		SkipScripts bool           `json:"skip_scripts"`
		Environment map[string]any `json:"environment"`
	} `json:"container"`
}

// moldMore is what nobody but the panel needs to understand.
type moldMore struct {
	User        int            `json:"user"`
	Egg         int            `json:"egg"`
	Description string         `json:"description"`
	Image       string         `json:"image"`
	Startup     string         `json:"startup"`
	SkipScripts bool           `json:"skip_scripts"`
	Limits      map[string]any `json:"limits"`
	Allocations *int           `json:"allocations"`
}

func (a *Adapter) Mold(ctx context.Context, id string) (core.Mold, error) {
	var m core.Mold
	if _, err := strconv.Atoi(id); err != nil {
		return m, fmt.Errorf("invalid server id %q", id)
	}
	var raw struct {
		Attributes json.RawMessage `json:"attributes"`
	}
	if err := a.http.GetJSON(ctx, a.baseURL+"/api/application/servers/"+id+"?include=allocations", &raw); err != nil {
		return m, err
	}
	var s moldServer
	var limits struct {
		Limits map[string]any `json:"limits"`
	}
	if err := errors.Join(json.Unmarshal(raw.Attributes, &s), json.Unmarshal(raw.Attributes, &limits)); err != nil {
		return m, fmt.Errorf("server %s: %w", id, err)
	}
	if s.Limits == nil || s.Egg == 0 || s.User == 0 {
		return m, errors.New("the panel does not say what this server is made of")
	}
	m = core.Mold{Name: s.Name, MemoryMB: s.Limits.Memory, DiskMB: s.Limits.Disk, CPU: s.Limits.CPU, Snapshots: s.Features.Backups, Databases: -1, Environment: map[string]string{}}
	if s.Features.Databases != nil {
		m.Databases = *s.Features.Databases
	}
	if al := s.Relationships.Allocations; al != nil {
		for _, d := range al.Data {
			if d.Attributes.ID == s.Allocation {
				m.Ports = slices.Insert(m.Ports, 0, d.Attributes.Port)
			} else {
				m.Ports = append(m.Ports, d.Attributes.Port)
			}
		}
	}
	for k, v := range s.Container.Environment {
		if k == "STARTUP" || strings.HasPrefix(k, "P_SERVER_") || v == nil {
			continue // the panel adds those itself
		}
		m.Environment[k] = fmt.Sprint(v)
	}
	var err error
	m.More, err = json.Marshal(moldMore{User: s.User, Egg: s.Egg, Description: s.Description, Image: s.Container.Image, Startup: s.Container.Startup,
		SkipScripts: s.Container.SkipScripts, Limits: limits.Limits, Allocations: s.Features.Allocations})
	return m, err
}

func (a *Adapter) freePorts(ctx context.Context, nodeID string) ([]allocation, error) {
	list, err := fetchAll[allocation](ctx, a, "/api/application/nodes/"+url.PathEscape(nodeID)+"/allocations", nil)
	list = slices.DeleteFunc(list, func(x allocation) bool { return x.Assigned })
	slices.SortStableFunc(list, func(x, y allocation) int { return x.Port - y.Port })
	return list, err
}

func (a *Adapter) NodeRoom(ctx context.Context, nodeID string) (core.NodeRoom, error) {
	out := core.NodeRoom{MemoryMB: -1, DiskMB: -1}
	var one item[node]
	if err := a.http.GetJSON(ctx, a.baseURL+"/api/application/nodes/"+url.PathEscape(nodeID), &one); err != nil {
		return out, err
	}
	free, err := a.freePorts(ctx, nodeID)
	if err != nil {
		return out, err
	}
	out.Closed, out.Ports = one.Attributes.Maintenance, len(free)
	if r := one.Attributes.resources(0); r != nil {
		out.MemoryMB, out.DiskMB = max(r.MemoryLimit-r.MemorySold, 0), max(r.DiskLimit-r.DiskSold, 0)
	}
	return out, nil
}

func (a *Adapter) Build(ctx context.Context, m core.Mold, nodeID string) (core.Server, []int, error) {
	var more moldMore
	if err := json.Unmarshal(m.More, &more); err != nil {
		return core.Server{}, nil, err
	}
	free, err := a.freePorts(ctx, nodeID)
	if err != nil {
		return core.Server{}, nil, err
	}
	need := max(len(m.Ports), 1)
	if len(free) < need {
		return core.Server{}, nil, &core.Refusal{Reason: "not enough free ports on this node"}
	}
	// Ports of one address, when there are enough: players know the server
	// by it.
	for _, x := range free {
		if same := slices.DeleteFunc(slices.Clone(free), func(y allocation) bool { return y.IP != x.IP }); len(same) >= need {
			free = same
			break
		}
	}
	env := maps.Clone(m.Environment)
	for _, k := range m.Follow {
		if i := slices.IndexFunc(m.Ports, func(p int) bool { return strconv.Itoa(p) == env[k] }); i >= 0 {
			env[k] = strconv.Itoa(free[i].Port)
		}
	}
	extra, ports := []int{}, []int{free[0].Port}
	for _, x := range free[1:need] {
		extra, ports = append(extra, x.ID), append(ports, x.Port)
	}
	limits := maps.Clone(more.Limits)
	limits["memory"], limits["disk"], limits["cpu"] = m.MemoryMB, m.DiskMB, m.CPU
	features := map[string]any{"backups": m.Snapshots, "allocations": more.Allocations, "databases": nil}
	if m.Databases >= 0 {
		features["databases"] = m.Databases
	}
	body := map[string]any{"name": m.Name, "description": more.Description, "user": more.User, "egg": more.Egg, "docker_image": more.Image, "startup": more.Startup,
		"environment": env, "skip_scripts": more.SkipScripts, "limits": limits, "feature_limits": features,
		"allocation": map[string]any{"default": free[0].ID, "additional": extra}, "start_on_completion": false}
	for _, k := range []string{"oom_disabled", "oom_killer"} { // Pterodactyl, Pelican
		if v, ok := limits[k]; ok {
			body[k] = v
		}
	}
	var made item[server]
	if err := a.http.Post(ctx, a.baseURL+"/api/application/servers", body, &made); err != nil {
		return core.Server{}, nil, err
	}
	if made.Attributes.ID == 0 {
		return core.Server{}, nil, core.ErrAccepted
	}
	if srv, err := a.Server(ctx, strconv.Itoa(made.Attributes.ID)); err == nil {
		return srv, ports, nil
	}
	return a.toServer(made.Attributes), ports, nil // it exists: only its ports are not known yet
}
