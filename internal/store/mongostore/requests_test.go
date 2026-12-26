package mongostore

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestClientRequestsStore(t *testing.T) {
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
	for id, at := range map[string]time.Time{"old": now.Add(-tenant.RequestTTL - time.Hour), "new": now} {
		if err := tenant.SendRequest(ctx, s, tenant.Request{ID: id, Customer: "a", Access: "sealed"}, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.expireRequests(ctx, now); err != nil {
		t.Fatal(err)
	}
	list, err := s.ClientRequests(ctx, 10)
	if err != nil || len(list) != 2 || list[0].ID != "new" || !list[0].Waiting(now) || list[0].Access == "" || list[1].State != tenant.RequestExpired || list[1].Access != "" {
		t.Errorf("%+v, %v", list, err)
	}
	q, err := s.ClientRequest(ctx, "new")
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} { // the second one comes too late
		if ok, err := s.CloseClientRequest(ctx, q.Close(tenant.RequestRefused, "ops", "no", now), tenant.RequestWaiting); err != nil || ok != want {
			t.Errorf("close %d: %v, %v", i, ok, err)
		}
	}
	if mine, err := s.RequestsOfCustomer(ctx, "a"); err != nil || len(mine) != 2 || mine[1].Answer != "no" || mine[1].Access != "" {
		t.Errorf("%+v, %v", mine, err)
	}
	if other, err := s.RequestsOfCustomer(ctx, "b"); err != nil || len(other) != 0 {
		t.Errorf("%+v, %v", other, err)
	}
}
