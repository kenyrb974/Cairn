package mongostore

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/brand"
	"github.com/kenyrb974/cairn/internal/tenant"
)

func TestMongoBrand(t *testing.T) {
	uri := os.Getenv("CAIRN_TEST_MONGO_URI")
	if uri == "" || os.Getenv("CAIRN_TEST_MONGO_DB") != "" {
		t.Skip("CAIRN_TEST_MONGO_URI not set, or limited to one database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, Options{URI: uri, Database: fmt.Sprintf("cairn_test_brand_%d", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = s.db.Drop(ctx)
		_ = s.Close(ctx)
	}()
	if b, err := s.Brand(ctx); err != nil || b.Name != "" {
		t.Fatalf("never set: %+v %v", b, err)
	}
	// Both documents live in portal_settings, neither replaces the other.
	if err := s.SavePortalSettings(ctx, tenant.Settings{Title: "Clients"}); err != nil {
		t.Fatal(err)
	}
	logo := bytes.Repeat([]byte{0, 1, 0xff}, 1000)
	if err := s.SaveBrand(ctx, brand.Brand{Name: "Démo", Color: "#e4572e", Logo: &brand.Image{Type: brand.PNG, Data: logo}}); err != nil {
		t.Fatal(err)
	}
	b, err := s.Brand(ctx)
	if err != nil || b.Name != "Démo" || b.Logo == nil || !bytes.Equal(b.Logo.Data, logo) || b.Icon != nil {
		t.Errorf("%+v %v", b, err)
	}
	if set, err := s.PortalSettings(ctx); err != nil || set.Title != "Clients" {
		t.Errorf("%+v %v", set, err)
	}
}
