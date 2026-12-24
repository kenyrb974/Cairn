package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func TestFinanceEndToEnd(t *testing.T) {
	bill := filepath.Join("..", "..", "testdata", "clientxcms", "v1", "cas-limites")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("write attempted: %s %s", r.Method, r.URL)
		}
		q := r.URL.Query()
		var file string
		switch r.URL.Path {
		case "/api/application/customers":
			file = "customers_page" + q.Get("page") + ".json"
		case "/api/application/services":
			file = "services_page" + q.Get("page") + ".json"
		case "/api/application/invoices":
			file = "invoices_" + q.Get("filter[status]") + "_page" + q.Get("page") + ".json"
		}
		b, err := os.ReadFile(filepath.Join(bill, file))
		if file == "" || err != nil {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := filepath.Join(dir, "cairn.json")
	os.WriteFile(cfg, []byte(`{"sources":[{"name":"main","type":"clientxcms","url":"`+strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)+`","token_env":"T"}],
		"store":{"type":"mongo","uri_env":"M","database":"cairn"}}`), 0o600)
	fin := filepath.Join(dir, "finance.json")
	os.WriteFile(fin, []byte(`{
		"regime":"micro","activity":"bic_services","creation_date":"2025-06-01",
		"micro_ceiling":"83600","vat_franchise":"37500","variable_cost_pct":2,
		"nodes":[{"name":"eu1","panel":"pterodactyl","rent":"60","license":"0","other":"5"},
		         {"name":"web1","panel":"plesk","rent":"25","license":"12,50"}],
		"offers":[{"name":"MC 4Go","price":"8","node":"eu1","products":["clientxcms:main:3"]}],
		"recurring":[{"name":"Domaines","category":"domaines","monthly":"2,50"}]}`), 0o600)

	mem := memory.New()
	run := func(in string, args ...string) (string, error) {
		var out bytes.Buffer
		err := Run(args, Env{
			In: strings.NewReader(in), Out: &out, Err: &out,
			Getenv:    func(k string) string { return map[string]string{"T": "t", "M": "x", "USER": "keny"}[k] },
			OpenStore: func(context.Context, *config.Config) (store.Store, error) { return mem, nil },
		})
		return out.String(), err
	}
	common := []string{"-config", cfg, "-finance", fin}

	out, err := run("", append([]string{"finance", "sync"}, common...)...)
	if err != nil || !strings.Contains(out, "4 ajoutées, 0 déjà inscrites") {
		t.Fatalf("sync: %v\n%s", err, out)
	}
	out, err = run("", append([]string{"finance", "sync"}, common...)...)
	if err != nil || !strings.Contains(out, "0 ajoutées, 4 déjà inscrites") {
		t.Fatalf("second sync: %v\n%s", err, out)
	}

	out, err = run("", append([]string{"finance", "add-purchase", "-date", "2026-02-15", "-amount", "49,90", "-supplier", "OVH", "-method", "card", "-ref", "FR-123", "-category", "matériel"}, common...)...)
	if err != nil || !strings.Contains(out, "n°5") {
		t.Fatalf("add-purchase: %v\n%s", err, out)
	}

	out, err = run("", append([]string{"finance", "ledger"}, common...)...)
	if err != nil {
		t.Fatal(err)
	}
	if testing.Verbose() {
		t.Log("\n" + out)
	}
	// Paid 2026-01-31 23:30 UTC = Feb 1st in Paris.
	for _, want := range []string{"Livre des recettes", "01/02/2026", "CTX-2026-0001", "Remboursement CTX-2026-0004", "Total 2026 T1", "TOTAL"} {
		if !strings.Contains(out, want) {
			t.Errorf("ledger missing %q:\n%s", want, out)
		}
	}
	out, _ = run("", append([]string{"finance", "ledger", "-csv"}, common...)...)
	if !strings.HasPrefix(out, "numero;date;") || !strings.Contains(out, ";8,00;") {
		t.Errorf("csv:\n%s", out)
	}

	out, err = run("", append([]string{"finance", "report", "-from", "2026-01", "-to", "2026-03"}, common...)...)
	if err != nil {
		t.Fatal(err)
	}
	if testing.Verbose() {
		t.Log("\n" + out)
	}
	for _, want := range []string{"févr. 2026", "TOTAL", "Seuil de rentabilité moyen", "CFE 2026 estimée", "21,2 %"} {
		if !strings.Contains(out, want) {
			t.Errorf("report missing %q:\n%s", want, out)
		}
	}
	out, err = run("", append([]string{"finance", "report", "-from", "2026-02", "-to", "2026-02", "-node", "web1"}, common...)...)
	if err != nil || !strings.Contains(out, "charges générales") {
		t.Errorf("node report: %v\n%s", err, out)
	}
	if _, err := run("", append([]string{"finance", "report", "-node", "nope"}, common...)...); err == nil {
		t.Error("unknown node must fail")
	}

	if _, err := run("2\n", append([]string{"finance", "cancel", "-seq", "1", "-reason", "test"}, common...)...); err == nil {
		t.Error("wrong confirmation must abort")
	}
	out, err = run("1\n", append([]string{"finance", "cancel", "-seq", "1", "-reason", "doublon"}, common...)...)
	if err != nil || !strings.Contains(out, "annule le n°1") {
		t.Fatalf("cancel: %v\n%s", err, out)
	}
	out, err = run("", append([]string{"finance", "verify"}, common...)...)
	if err != nil || !strings.Contains(out, "6 écritures") {
		t.Fatalf("verify: %v\n%s", err, out)
	}
	mem.Tamper(2, func(e *finance.Entry) { e.Amount = 1 })
	if _, err := run("", append([]string{"finance", "verify"}, common...)...); err == nil {
		t.Fatal("tampering not detected")
	}
}
