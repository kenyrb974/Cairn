package mongostore

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

func TestTrialFindsWhatARestoreWouldBreak(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_trial_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.db.Drop(ctx); _ = s.Close(ctx) }()

	raw := func(v any) []byte {
		b, err := bson.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	user := store.User{Name: "keny"}
	twin := store.User{Name: "keny", CreatedBy: "someone"}
	entry := finance.Entry{Seq: 1, Hash: "not its hash"}
	for name, c := range map[string]struct {
		coll string
		docs [][]byte
		want string
	}{
		"two accounts with one name": {"users", [][]byte{raw(user), raw(twin)}, "duplicate key"},
		"a changed ledger line":      {"ledger", [][]byte{raw(entry)}, "livre des recettes"},
		"nothing wrong":              {"users", [][]byte{raw(user)}, ""},
	} {
		tr, err := s.NewTrial(ctx, name, "here")
		if err != nil {
			t.Fatal(name, err)
		}
		err = tr.Load(ctx, c.coll, c.docs)
		if err == nil {
			err = tr.Prepare(ctx, len(migrations))
		}
		if err == nil {
			err = tr.Check(ctx)
		}
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if err := tr.End(ctx); err != nil {
			t.Error(name, err)
		}
	}
	if list, err := s.ListUsers(ctx); err != nil || len(list) != 0 {
		t.Errorf("the trials wrote in the real data: %v %v", list, err)
	}

	// What a cut trial left does not get in the way of the next one.
	if _, err := s.db.Database.Collection(trialPrefix+"users").InsertOne(ctx, user); err != nil {
		t.Fatal(err)
	}
	tr, err := s.NewTrial(ctx, "next", "here")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := tr.Count(ctx, "users"); err != nil || n != 0 {
		t.Errorf("leftovers: %d %v", n, err)
	}
	if err := tr.End(ctx); err != nil {
		t.Fatal(err)
	}
}
