package mongostore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/netguard"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestNetguard(t *testing.T) {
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
	server := func(id string) core.SourceRef {
		return core.SourceRef{System: "pterodactyl", Instance: "eu", ID: id}
	}
	node := server("1")
	add := func() (store.NetNode, error) {
		_, n, err := store.NewNetNode(node, "eu1", "keny", now)
		if err != nil {
			t.Fatal(err)
		}
		return n, s.CreateNetNode(ctx, n)
	}
	n, err := add()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := add(); !errors.Is(err, store.ErrNetNodeExists) {
		t.Errorf("second guard of a node: %v", err)
	}
	if got, err := s.NetNodeByID(ctx, n.ID); err != nil || !got.SeenAt.IsZero() || got.Node != node || got.Hash != n.Hash {
		t.Errorf("%+v %v", got, err)
	}
	rep := netguard.Report{Version: "1", At: now, Enforce: true, Containers: 3, Refused: []netguard.Refusal{{From: "a", To: "b", Port: 65535, Protocol: "tcp"}}}
	if err := s.SaveNetReport(ctx, n.ID, rep, now); err != nil {
		t.Fatal(err)
	}
	list, err := s.NetNodes(ctx)
	if err != nil || len(list) != 1 || !list[0].SeenAt.Equal(now) || !list[0].Report.At.Equal(now) || !list[0].Report.Enforce || !slices.Equal(list[0].Report.Refused, rep.Refused) {
		t.Errorf("%+v %v", list, err)
	}
	if err := s.RevokeNetNode(ctx, n.ID, now); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeNetNode(ctx, n.ID, now); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("revoked twice: %v", err)
	}
	if err := s.SaveNetReport(ctx, n.ID, rep, now); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("report of a revoked guard: %v", err)
	}
	if got, err := s.NetNodeByID(ctx, n.ID); err != nil || got.RevokedAt == nil {
		t.Errorf("%+v %v", got, err)
	}
	if list, err := s.NetNodes(ctx); err != nil || len(list) != 0 {
		t.Errorf("%v %v", list, err)
	}
	if _, err := add(); err != nil {
		t.Errorf("another guard after the first was revoked: %v", err)
	}

	first := store.NewNetLink(server("11"), server("12"), 65535, "tcp", "keny", now)
	if err := s.CreateNetLink(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateNetLink(ctx, store.NewNetLink(server("11"), server("12"), 65535, "tcp", "keny", now)); !errors.Is(err, store.ErrNetLinkExists) {
		t.Errorf("the same link twice: %v", err)
	}
	second := store.NewNetLink(server("11"), server("12"), 65535, "udp", "keny", now.Add(time.Second))
	if err := s.CreateNetLink(ctx, second); err != nil {
		t.Fatal(err)
	}
	if got, err := s.NetLinks(ctx); err != nil || len(got) != 2 || got[0].Key() != first.Key() || got[1].ID != second.ID || got[0].Port != 65535 {
		t.Errorf("%+v %v", got, err)
	}
	if err := s.DeleteNetLink(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNetLink(ctx, first.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("removed twice: %v", err)
	}
	if got, err := s.NetLinks(ctx); err != nil || len(got) != 1 {
		t.Errorf("%+v %v", got, err)
	}
}
