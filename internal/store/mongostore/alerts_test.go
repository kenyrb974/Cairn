package mongostore

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
)

func TestMongoOpenProblems(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or limited to one database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_alerts_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.Drop(ctx)
		_ = s.Close(ctx)
	}()
	if l, err := s.OpenProblems(ctx); err != nil || len(l) != 0 {
		t.Fatalf("never saved: %+v %v", l, err)
	}
	at := time.Now().UTC().Truncate(time.Millisecond)
	p := alert.OpenProblem{Key: "drift:D01:a.b:$c", Kind: alert.KindDrift, Code: "D01", Text: "é", Since: at, Sent: at.Add(time.Hour)}
	if err := s.SaveOpenProblems(ctx, []alert.OpenProblem{p, {Key: "source:x", Kind: alert.KindSource}}); err != nil {
		t.Fatal(err)
	}
	if l, err := s.OpenProblems(ctx); err != nil || len(l) != 2 || l[0].Key != p.Key || l[0].Code != p.Code || l[0].Text != p.Text || !l[0].Since.Equal(p.Since) || !l[0].Sent.Equal(p.Sent) {
		t.Errorf("%+v %v", l, err)
	}
	if err := s.SaveOpenProblems(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if l, err := s.OpenProblems(ctx); err != nil || len(l) != 0 {
		t.Errorf("emptied: %+v %v", l, err)
	}
}
