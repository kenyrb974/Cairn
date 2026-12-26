package main

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/sdk"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// A small system with two servers: "102" refuses every order.
var system = struct {
	sync.Mutex
	since   time.Time
	backups []string
	off     bool
}{since: time.Now().Add(-time.Hour), backups: []string{"b1", "evil"}}

func brought() *protocol.Collected {
	system.Lock()
	defer system.Unlock()
	c := &protocol.Collected{Nodes: []protocol.CollectedNode{{ID: "n1", Name: "host", Status: "online"}},
		Servers: []protocol.CollectedServer{{ID: "101", Name: "outside", NodeID: "n1"}, {ID: "102", Name: "stubborn"}}}
	for _, b := range system.backups {
		c.Backups = append(c.Backups, protocol.CollectedBackup{ID: b, Name: b, Status: "ok", CreatedAt: time.Now().Add(-time.Minute), ServerID: "101"})
	}
	return c
}

var connector = sdk.Connector{
	State: func(_ context.Context, _ *sdk.Cairn, server string) (*protocol.ServerState, error) {
		system.Lock()
		defer system.Unlock()
		st := &protocol.ServerState{Power: "running", UptimeSeconds: int64(time.Since(system.since).Seconds()), Backups: slices.Clone(system.backups)}
		if system.off {
			st.Power, st.UptimeSeconds = "offline", 0
		}
		left := 5 - len(system.backups)
		st.BackupsLeft = &left
		return st, nil
	},
	Restart: func(_ context.Context, _ *sdk.Cairn, server string) error {
		if server != "101" {
			return sdk.Refused("not this one")
		}
		system.Lock()
		defer system.Unlock()
		system.since, system.off = time.Now(), false
		return nil
	},
	Backup: func(_ context.Context, _ *sdk.Cairn, server, name string) (string, error) {
		system.Lock()
		defer system.Unlock()
		system.backups = append(system.backups, "b2")
		return "b2", nil
	},
	Restore: func(_ context.Context, _ *sdk.Cairn, server, backup string) error {
		if backup == "evil" {
			return errors.New("half of it is missing")
		}
		system.Lock()
		defer system.Unlock()
		system.off = true
		return nil
	},
	Link: func(_ context.Context, _ *sdk.Cairn, server, backup string) (string, error) {
		if backup == "evil" {
			return "https://evil.example.net/login", nil
		}
		return "https://files.example.com/" + backup, nil
	},
	Usage: func(context.Context, *sdk.Cairn) ([]protocol.Usage, error) {
		half, in := 0.5, int64(1000)
		return []protocol.Usage{{ServerID: "101", CPU: &half, MemoryUsed: 1 << 20, MemoryTotal: 4 << 20, NetIn: &in}, {NodeID: "n1", CPU: &half}, {ServerID: "gone", CPU: &half}}, nil
	},
}
