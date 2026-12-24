package mongostore

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/kenyrb974/cairn/internal/store"
)

// Like TestMongoStore: skipped unless CAIRN_TEST_MONGO_URI is set.
func TestExpiryStore(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or a single database allowed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_expiry_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		names, _ := s.db.ListCollectionNames(ctx, bson.D{})
		for _, n := range names {
			_ = s.db.Collection(n).Drop(ctx)
		}
		_ = s.Close(ctx)
	}()
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	a := store.Expiry{Key: "domain:a.test", Kind: store.ExpiryDomain, Name: "a.test", Expected: true, Expires: at, ReadAt: at, TriedAt: at, Warned: "x/7"}
	b := store.Expiry{Key: "certificate:b.test:443", Kind: store.ExpiryCertificate, Name: "b.test", Port: 443, Reason: "no_https", Failures: 2, FailWarned: true}
	for _, list := range [][]store.Expiry{{b, a}, {b, a}, {a}, {}} { // twice the same: nothing doubles
		if err := s.SaveExpiries(ctx, list); err != nil {
			t.Fatal(err)
		}
		got, err := s.Expiries(ctx)
		if err != nil || len(got) != len(list) || len(list) > 0 && !reflect.DeepEqual(got, list) {
			t.Fatalf("got %+v, %v\nwant %+v", got, err, list)
		}
		for _, e := range got {
			if e.Name == "b.test" && !e.Expires.IsZero() {
				t.Error("an unknown date came back as a date")
			}
		}
	}
}
