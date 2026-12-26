// Command docker is a whole connector: it brings the containers of a Docker
// host as servers, measures them, and restarts them when Cairn is asked to.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/sdk"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// host is the machine; Docker gives one per address.
const host = "host"

func main() {
	sdk.Run(sdk.Extension{Collect: collect, Connector: sdk.Connector{State: state, Restart: restart, Usage: usage}})
}

// call asks Docker. out is nil when only the status matters.
func call(ctx context.Context, c *sdk.Cairn, method, path string, out any) (status int, err error) {
	res, err := c.Fetch(ctx, protocol.FetchParams{Method: method, URL: strings.TrimSuffix(c.Config("url"), "/") + path})
	if err != nil {
		return 0, err
	}
	if res.Status < 200 || res.Status > 299 {
		return res.Status, fmt.Errorf("Docker answered %d to %s", res.Status, path)
	}
	if out == nil {
		return res.Status, nil
	}
	return res.Status, json.Unmarshal([]byte(res.Body), out)
}

// names lists the containers. The name is their identifier: the one of Docker
// changes each time a container is made again.
func names(ctx context.Context, c *sdk.Cairn, all bool) ([]string, error) {
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}
	if l := c.Config("label"); l != "" {
		f, _ := json.Marshal(map[string][]string{"label": {l}})
		q.Set("filters", string(f))
	}
	var list []struct{ Names []string }
	if _, err := call(ctx, c, "GET", "/containers/json?"+q.Encode(), &list); err != nil {
		return nil, err
	}
	var out []string
	for _, x := range list {
		for _, n := range x.Names { // the others are links: /other/name
			if n = strings.TrimPrefix(n, "/"); !strings.Contains(n, "/") {
				out = append(out, n)
				break
			}
		}
	}
	return out, nil
}

func collect(ctx context.Context, c *sdk.Cairn) (*protocol.Collected, error) {
	var info struct{ Name string }
	if _, err := call(ctx, c, "GET", "/info", &info); err != nil {
		return nil, err
	}
	list, err := names(ctx, c, true)
	if err != nil {
		return nil, err
	}
	out := &protocol.Collected{Nodes: []protocol.CollectedNode{{ID: host, Name: info.Name, Status: "online"}}}
	for _, n := range list {
		out.Servers = append(out.Servers, protocol.CollectedServer{ID: n, Name: n, NodeID: host})
	}
	return out, nil
}

func state(ctx context.Context, c *sdk.Cairn, server string) (*protocol.ServerState, error) {
	var box struct {
		State struct {
			Status    string
			StartedAt time.Time
		}
	}
	if _, err := call(ctx, c, "GET", "/containers/"+url.PathEscape(server)+"/json", &box); err != nil {
		return nil, err
	}
	st := &protocol.ServerState{Power: "offline"}
	switch box.State.Status {
	case "running":
		st.Power, st.UptimeSeconds = "running", max(0, int64(time.Since(box.State.StartedAt).Seconds()))
	case "restarting":
		st.Power = "stopping"
	case "paused", "removing":
		st.Busy = true
	}
	return st, nil
}

func restart(ctx context.Context, c *sdk.Cairn, server string) error {
	// Docker answers once the container is back, ten seconds to stop included.
	status, err := call(ctx, c, "POST", "/containers/"+url.PathEscape(server)+"/restart?t=10", nil)
	if status == http.StatusNotFound || status == http.StatusForbidden {
		return sdk.Refused("%v", err)
	}
	return err
}

type stats struct {
	CPU, Before struct{ Used, System float64 }
	Memory      struct{ Used, Limit int64 }
	In, Out     int64
}

func (s *stats) UnmarshalJSON(b []byte) error {
	type cpu struct {
		Usage struct {
			Total float64 `json:"total_usage"`
		} `json:"cpu_usage"`
		System float64 `json:"system_cpu_usage"`
	}
	var raw struct {
		CPU    cpu `json:"cpu_stats"`
		Before cpu `json:"precpu_stats"`
		Memory struct {
			Usage int64
			Limit int64
			Stats struct {
				Inactive int64 `json:"inactive_file"`
			}
		} `json:"memory_stats"`
		Networks map[string]struct {
			In  int64 `json:"rx_bytes"`
			Out int64 `json:"tx_bytes"`
		}
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	s.CPU.Used, s.CPU.System = raw.CPU.Usage.Total, raw.CPU.System
	s.Before.Used, s.Before.System = raw.Before.Usage.Total, raw.Before.System
	// What is only a cache of files can be taken back, as `docker stats` counts.
	s.Memory.Used, s.Memory.Limit = max(0, raw.Memory.Usage-raw.Memory.Stats.Inactive), raw.Memory.Limit
	for _, n := range raw.Networks {
		s.In, s.Out = s.In+n.In, s.Out+n.Out
	}
	return nil
}

func usage(ctx context.Context, c *sdk.Cairn) ([]protocol.Usage, error) {
	list, err := names(ctx, c, false) // a stopped one uses nothing
	if err != nil {
		return nil, err
	}
	var (
		mu   sync.Mutex
		out  []protocol.Usage
		work sync.WaitGroup
		room = make(chan struct{}, 6) // Docker takes a second or two for each, and Cairn eight requests at once
	)
	for _, n := range list {
		room <- struct{}{}
		work.Go(func() {
			defer func() { <-room }()
			var s stats
			if _, err := call(ctx, c, "GET", "/containers/"+url.PathEscape(n)+"/stats?stream=false", &s); err != nil {
				c.Logf("%s: %v", n, err)
				return
			}
			u := protocol.Usage{ServerID: n, MemoryUsed: s.Memory.Used, MemoryTotal: s.Memory.Limit, NetIn: &s.In, NetOut: &s.Out}
			if d := s.CPU.System - s.Before.System; d > 0 && s.Before.System > 0 {
				share := min(1, max(0, (s.CPU.Used-s.Before.Used)/d)) // of all the processors of the machine
				u.CPU = &share
			}
			mu.Lock()
			defer mu.Unlock()
			out = append(out, u)
		})
	}
	work.Wait()
	return out, nil
}
