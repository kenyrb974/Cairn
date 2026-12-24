package clientxcms

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPaymentsContract(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "clientxcms", "v1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/application/invoices" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if r.URL.Query().Get("include") != "customer,items" {
			t.Errorf("include = %q", r.URL.Query().Get("include"))
		}
		b, err := os.ReadFile(filepath.Join(dir, "invoices_"+r.URL.Query().Get("filter[status]")+"_page"+r.URL.Query().Get("page")+".json"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()
	pays, err := New("main", srv.URL, "t").Payments(context.Background(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(pays) != 4 { // 501, 502 (503 unpaid date skipped), 504 + its refund
		t.Fatalf("payments = %+v", pays)
	}
	p := pays[0]
	if p.Source != "clientxcms:main" || p.ExternalID != "501" || p.Amount != 800 || p.Reference != "CTX-2026-0001" ||
		p.Party != "Alice Martin <alice@example.com>" || p.Method != "stripe" || len(p.Services) != 1 || p.Services[0] != "clientxcms:main:1234" {
		t.Errorf("501 = %+v", p)
	}
	if q := pays[1]; q.Amount != 1250 || q.Method != "non précisé" || q.Party != "Client ClientXCMS #2" {
		t.Errorf("502 = %+v", q)
	}
	if r := pays[3]; r.ExternalID != "504-refund" || r.Amount != -800 || r.Date.Day() != 3 {
		t.Errorf("refund = %+v", r)
	}
	// since filter
	later, _ := New("main", srv.URL, "t").Payments(context.Background(), time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC))
	if len(later) != 2 {
		t.Errorf("since: %d payments", len(later))
	}
}

func TestUnpaidContract(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "clientxcms", "v1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/application/invoices" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		b, err := os.ReadFile(filepath.Join(dir, "invoices_"+r.URL.Query().Get("filter[status]")+"_page"+r.URL.Query().Get("page")+".json"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip(err)
	}
	inv, err := New("main", srv.URL, "t").Unpaid(context.Background(), paris)
	if err != nil {
		t.Fatal(err)
	}
	if len(inv) != 2 {
		t.Fatalf("unpaid = %+v", inv)
	}
	// Half past eleven at night UTC is the next day in Paris.
	if i := inv[0]; i.Source != "clientxcms:main" || i.ExternalID != "505" || i.Amount != 800 || i.Due.Format("2006-01-02") != "2026-03-02" ||
		i.Party != "Alice Martin <alice@example.com>" || len(i.Services) != 1 {
		t.Errorf("505 = %+v", i)
	}
	if i := inv[1]; i.Amount != 400 || !i.Due.IsZero() || i.Reference != "ClientXCMS #506" {
		t.Errorf("506 = %+v", i)
	}
}
