package mongostore

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// What is asked at every page, or grows with the customers, must use an
// index: reading a whole collection only shows on an old installation.
func TestQueryPlans(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("CAIRN_TEST_MONGO_URI is not set")
	}
	ctx := t.Context()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_plans_%d", time.Now().UnixNano()), InventoryTTL: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	defer s.db.Drop(context.Background())
	for _, x := range []struct {
		coll         string
		filter, sort bson.D
		covered      bool
	}{
		{"inventories", bson.D{}, newestFirst, true},
		{"portal_accounts", identityFilter("sso", "s1"), nil, false},
	} {
		find := bson.D{{Key: "find", Value: x.coll}, {Key: "filter", Value: x.filter}, {Key: "limit", Value: 1}}
		if x.sort != nil {
			find = append(find, bson.E{Key: "sort", Value: x.sort})
		}
		if x.covered {
			find = append(find, bson.E{Key: "projection", Value: by("_id", 1)})
		}
		raw, err := s.db.RunCommand(ctx, bson.D{{Key: "explain", Value: find}, {Key: "verbosity", Value: "queryPlanner"}}).Raw()
		if err != nil {
			t.Fatal(err)
		}
		plan := raw.Lookup("queryPlanner", "winningPlan").String()
		if !strings.Contains(plan, "IXSCAN") || strings.Contains(plan, "COLLSCAN") || strings.Contains(plan, `"SORT"`) || x.covered && strings.Contains(plan, `"FETCH"`) {
			t.Errorf("%s: %s", x.coll, plan)
		}
	}
}
