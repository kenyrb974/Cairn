package mongostore

import (
	"errors"
	"os"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Going back to an older version restores its backup over a database that a
// newer one changed: only a restore may open it.
func TestRestoreOverNewerSchema(t *testing.T) {
	s, ctx := openTest(t, "newer"), t.Context()
	if _, err := s.db.Collection("meta").UpdateOne(ctx, by("_id", "schema"), bson.D{{Key: "$set", Value: bson.D{{Key: "version", Value: len(migrations) + 1}}}}); err != nil {
		t.Fatal(err)
	}
	o := Options{URI: os.Getenv("CAIRN_TEST_MONGO_URI"), Database: s.db.Name()}
	if _, err := Open(ctx, o); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("opened: %v", err)
	}
	o.Restoring = true
	r, err := Open(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(ctx)
	if err := r.Commit(ctx, nil, len(migrations)); err != nil {
		t.Fatal(err)
	}
	o.Restoring = false
	again, err := Open(ctx, o)
	if err != nil {
		t.Fatalf("after the restore: %v", err)
	}
	_ = again.Close(ctx)
}
