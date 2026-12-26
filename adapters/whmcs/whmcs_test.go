package whmcs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
)

type fake struct {
	status  string
	actions []string
}

func (f *fake) server(t *testing.T) *httptest.Server {
	dir := filepath.Join("..", "..", "testdata", "whmcs", "v1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/includes/api.php" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if r.PostForm.Get("identifier") != "id" || r.PostForm.Get("secret") != "sec" || r.PostForm.Get("responsetype") != "json" {
			t.Errorf("auth form = %v", r.PostForm)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("credentials must not be in the URL: %s", r.URL.RawQuery)
		}
		action := r.PostForm.Get("action")
		f.actions = append(f.actions, action)
		switch action {
		case "GetClients", "GetClientsProducts":
			if sid := r.PostForm.Get("serviceid"); sid != "" {
				w.Write([]byte(`{"result":"success","totalresults":"1","products":{"product":[{"id":"` + sid + `","clientid":"1","status":"` + f.status + `","nextduedate":"2027-01-02"}]}}`))
				return
			}
			b, err := os.ReadFile(filepath.Join(dir, action+"_"+r.PostForm.Get("limitstart")+".json"))
			if err != nil {
				w.Write([]byte(`{"result":"error","message":"no fixture"}`))
				return
			}
			w.Write(b)
		case "GetInvoices":
			if r.PostForm.Get("status") == "Unpaid" {
				b, _ := os.ReadFile(filepath.Join(dir, "GetInvoices_Unpaid_"+r.PostForm.Get("limitstart")+".json"))
				w.Write(b)
				return
			}
			b, _ := os.ReadFile(filepath.Join(dir, "GetInvoices_"+r.PostForm.Get("limitstart")+".json"))
			w.Write(b)
		case "GetInvoice":
			if r.PostForm.Get("invoiceid") == "900" {
				w.Write([]byte(`{"result":"success","invoiceid":"900","items":{"item":[{"id":"1","type":"Hosting","relid":"42","description":"MC","amount":"8.00"},{"id":"2","type":"Hosting","relid":"0"}]}}`))
				return
			}
			if r.PostForm.Get("invoiceid") == "902" {
				w.Write([]byte(`{"result":"success","invoiceid":"902","total":"20.00","balance":"5.00","items":{"item":[{"id":"4","type":"Hosting","relid":"42"}]}}`))
				return
			}
			w.Write([]byte(`{"result":"success","invoiceid":"901","items":{"item":[{"id":"3","type":"Domain","relid":"7"}]}}`))
		case "ModuleSuspend":
			if r.PostForm.Get("serviceid") != "42" {
				t.Errorf("serviceid = %q", r.PostForm.Get("serviceid"))
			}
			f.status = "Suspended"
			w.Write([]byte(`{"result":"success"}`))
		default:
			w.Write([]byte(`{"result":"error","message":"Invalid Permissions: API action not allowed"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCollectContract(t *testing.T) {
	f := &fake{}
	p, err := New("old", f.server(t).URL, "id", "sec", "pterodactyl").Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range f.actions {
		if !readActions[a] {
			t.Errorf("Collect used non-read action %s", a)
		}
	}
	if len(p.Customers) != 2 || p.Customers[1].Name != "Bob SARL" {
		t.Fatalf("customers = %+v", p.Customers)
	}
	if len(p.Services) != 3 {
		t.Fatalf("services = %d", len(p.Services))
	}
	a, b, c := p.Services[0], p.Services[1], p.Services[2]
	if a.Ref.ID != "42" || a.Status != core.StatusActive || a.CustomerEmail != "alice@example.com" || a.PanelType != "pterodactyl" ||
		len(a.IPs) != 1 || a.IPs[0].String() != "203.0.113.10" || a.Name != "Minecraft 4 Go" {
		t.Errorf("service 42 = %+v", a)
	}
	if b.Status != core.StatusSuspended || len(b.IPs) != 2 || b.Name != "rust.example.com" {
		t.Errorf("service 43 = %+v", b)
	}
	if c.Status != core.StatusExpired || !c.DueDate.IsZero() || c.CreatedAt.Format("2006-01-02") != "2025-02-03" {
		t.Errorf("service 44 = %+v", c)
	}
}

func TestSuspendAndVerify(t *testing.T) {
	f := &fake{status: "Active"}
	a := New("old", f.server(t).URL, "id", "sec", "")
	if err := a.Suspend(context.Background(), "42"); err != nil {
		t.Fatal(err)
	}
	s, err := a.Service(context.Background(), "42")
	if err != nil || s.Status != core.StatusSuspended {
		t.Fatalf("service = %+v, err = %v", s, err)
	}
}

func TestAPIErrorIsReported(t *testing.T) {
	f := &fake{}
	err := New("old", f.server(t).URL, "id", "sec", "").Unsuspend(context.Background(), "42")
	if err == nil || !strings.Contains(err.Error(), "Invalid Permissions") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "sec") {
		t.Fatal("secret leaked in error")
	}
}

func TestParseIPs(t *testing.T) {
	got := parseIPs("203.0.113.1:25565, [2001:db8::1]:27015\n203.0.113.1\nnot-an-ip")
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
}

func TestPaymentsContract(t *testing.T) {
	f := &fake{}
	pays, err := New("old", f.server(t).URL, "id", "sec", "").Payments(context.Background(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range f.actions {
		if !readActions[a] {
			t.Errorf("Payments used non-read action %s", a)
		}
	}
	if len(pays) != 2 {
		t.Fatalf("payments = %+v", pays)
	}
	a, b := pays[0], pays[1]
	if a.ExternalID != "900" || a.Reference != "WHMCS #900" || a.Amount != 800 || a.Party != "Alice Martin" ||
		len(a.Services) != 1 || a.Services[0] != "whmcs:old:42" || a.Date.Hour() != 8 {
		t.Errorf("900 = %+v", a)
	}
	if b.Reference != "2026-0045" || b.Party != "Bob SARL" || b.Amount != 1499 || len(b.Services) != 0 {
		t.Errorf("901 = %+v", b)
	}
	later, _ := New("old", f.server(t).URL, "id", "sec", "").Payments(context.Background(), time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	if len(later) != 1 {
		t.Errorf("since: %d", len(later))
	}
}

// An invoice recorded already costs no call of its own: only the first
// import reads the details.
func TestPaymentsReadOnce(t *testing.T) {
	f := &fake{}
	src := []finance.PaymentSource{New("old", f.server(t).URL, "id", "sec", "")}
	book := &finance.MemoryLedger{}
	l := &finance.Ledger{Store: book, Now: time.Now, Actor: "sync"}
	for i, want := range []struct{ added, skipped, details int }{{2, 0, 2}, {0, 2, 0}} {
		f.actions = nil
		r := finance.Sync(context.Background(), l, src, nil, &finance.Settings{}, time.Time{}, time.UTC)[0]
		details := 0
		for _, a := range f.actions {
			if a == "GetInvoice" {
				details++
			}
		}
		if r.Err != nil || r.Added != want.added || r.Skipped != want.skipped || details != want.details {
			t.Errorf("import %d: %+v, %d details read", i+1, r, details)
		}
	}
	all, _ := book.Entries(context.Background(), finance.EntryFilter{})
	if len(all) != 2 || len(all[0].Services)+len(all[1].Services) != 1 {
		t.Errorf("book: %+v", all)
	}
}

func TestUnpaidContract(t *testing.T) {
	f := &fake{}
	inv, err := New("old", f.server(t).URL, "id", "sec", "").Unpaid(context.Background(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range f.actions {
		if !readActions[a] {
			t.Errorf("Unpaid used non-read action %s", a)
		}
	}
	if len(inv) != 1 {
		t.Fatalf("unpaid = %+v", inv)
	}
	// 20 € invoiced, 15 € already paid: 5 € left.
	if i := inv[0]; i.Source != "whmcs:old" || i.ExternalID != "902" || i.Amount != 500 || i.Reference != "2026-0046" ||
		i.Due.Format("2006-01-02") != "2026-03-09" || len(i.Services) != 1 {
		t.Errorf("902 = %+v", i)
	}
}
