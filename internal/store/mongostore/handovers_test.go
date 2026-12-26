package mongostore

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestHandoversStore(t *testing.T) {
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
	link, err := tenant.Offer(ctx, s, tenant.Handover{Service: "s1", From: "a"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tenant.Offer(ctx, s, tenant.Handover{Service: "s1", From: "a"}, now); err != tenant.ErrHandoverOpen {
		t.Errorf("twice: %v", err)
	}
	if _, err := tenant.Offer(ctx, s, tenant.Handover{Service: "s2", From: "a"}, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	h, err := s.HandoverByHash(ctx, tenant.Hash(link))
	if err != nil || h.Service != "s1" {
		t.Fatalf("%+v, %v", h, err)
	}
	if _, err := s.HandoverByHash(ctx, tenant.Hash("other")); err != store.ErrNotFound {
		t.Errorf("wrong link: %v", err)
	}
	next := h.Accept(tenant.Access{Customer: "b"}, tenant.Account{ID: "bob"}, now)
	for i, want := range []bool{true, false} { // two persons open the same link
		if ok, err := s.MoveHandover(ctx, next, tenant.HandoverOffered); err != nil || ok != want {
			t.Errorf("accept %d: %v, %v", i, ok, err)
		}
	}
	for customer, want := range map[string]int{"a": 2, "b": 1, "c": 0} {
		if list, err := s.HandoversOfCustomer(ctx, customer); err != nil || len(list) != want {
			t.Errorf("%s: %d, %v", customer, len(list), err)
		}
	}
	if list, err := s.Handovers(ctx, 1); err != nil || len(list) != 1 || list[0].Service != "s2" {
		t.Errorf("newest first: %+v, %v", list, err)
	}
	if got, err := s.Handover(ctx, h.ID); err != nil || got.ToBy != "bob" || got.AcceptedAt == nil {
		t.Errorf("%+v, %v", got, err)
	}
}
