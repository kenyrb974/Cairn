package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/agent"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestAgents(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.Drop(ctx)
		_ = s.Close(ctx)
	}()
	now := time.Now().UTC().Truncate(time.Millisecond)
	machine := core.SourceRef{System: "manual", Instance: "saisie", ID: "nas"}
	add := func() (store.Agent, error) {
		_, a, err := store.NewAgent(machine, core.UsageNode, "nas", "keny", now)
		if err != nil {
			t.Fatal(err)
		}
		return a, s.CreateAgent(ctx, a)
	}
	a, err := add()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := add(); !errors.Is(err, store.ErrAgentExists) {
		t.Errorf("second agent of a machine: %v", err)
	}
	if got, err := s.AgentByID(ctx, a.ID); err != nil || !got.SeenAt.IsZero() || got.Machine != machine || got.Hash != a.Hash {
		t.Errorf("%+v %v", got, err)
	}
	half := 0.5
	rep := agent.Report{Host: "nas", CPU: &half, Disks: []agent.Disk{{Mount: "/", Used: 1, Total: 2}}, Sensors: []agent.Sensor{{Kind: "cpu", Name: "x", Celsius: 50.5}},
		Pools: []agent.Pool{{Kind: agent.PoolZFS, Name: "tank", State: agent.PoolDegraded}}, Drives: []agent.Drive{{Name: "sda", Failing: true}}}
	if err := s.SaveReport(ctx, a.ID, rep, now); err != nil {
		t.Fatal(err)
	}
	list, err := s.Agents(ctx)
	if err != nil || len(list) != 1 || !list[0].SeenAt.Equal(now) || *list[0].Report.CPU != half || list[0].Report.Disks[0] != rep.Disks[0] || list[0].Report.Sensors[0] != rep.Sensors[0] || list[0].Report.Pools[0] != rep.Pools[0] || list[0].Report.Drives[0] != rep.Drives[0] {
		t.Errorf("%+v %v", list, err)
	}
	if err := s.RevokeAgent(ctx, a.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAgent(ctx, a.ID, now); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("revoked twice: %v", err)
	}
	if err := s.SaveReport(ctx, a.ID, rep, now); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("report of a revoked agent: %v", err)
	}
	if got, err := s.AgentByID(ctx, a.ID); err != nil || got.RevokedAt == nil {
		t.Errorf("%+v %v", got, err)
	}
	if list, err := s.Agents(ctx); err != nil || len(list) != 0 {
		t.Errorf("%v %v", list, err)
	}
	if _, err := add(); err != nil {
		t.Errorf("another agent after the first was revoked: %v", err)
	}
}
