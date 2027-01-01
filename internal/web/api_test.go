package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

func newToken(t *testing.T, st *memory.Store, scopes ...string) string {
	t.Helper()
	secret, tok, err := store.NewToken("test", scopes, "test", demoNow, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateToken(context.Background(), tok); err != nil {
		t.Fatal(err)
	}
	return secret
}

func apiGet(t *testing.T, h http.Handler, token, path string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("%s: content type %q", path, ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, rec.Body.String())
	}
	return rec.Code, body
}

func data(body map[string]any) []any {
	d, _ := body["data"].([]any)
	return d
}

func TestAPIEveryRoute(t *testing.T) {
	s, st := demoServer(t)
	s.limiter = newLimiter(1000, 1000) // more routes than one token may call at once
	h := handler(t, s)
	tok := newToken(t, st, store.Scopes...)
	for _, rt := range s.apiRoutes() {
		if rt.method() != http.MethodGet {
			continue // see actions_test.go
		}
		if strings.HasSuffix(rt.Path, ".zip") || rt.Text {
			continue // see monthly_test.go and apimetrics_test.go
		}
		path := strings.Replace(rt.Path, "{ref}", "x:y:z", 1)
		code, body := apiGet(t, h, tok, path)
		want := http.StatusOK
		if strings.Contains(rt.Path, "{ref}") {
			want = http.StatusNotFound
		}
		if code != want {
			t.Errorf("%s: %d %v", path, code, body)
		}
		if rt.List && code == 200 {
			if _, ok := body["meta"]; !ok {
				t.Errorf("%s: list without meta", path)
			}
		}
	}
	for path, n := range map[string]int{
		"/api/v1/customers":                          5,
		"/api/v1/services?status=active":             4,
		"/api/v1/services?link=none":                 2,
		"/api/v1/servers?state=suspended":            1,
		"/api/v1/drift?severity=high":                5,
		"/api/v1/backups?state=failed":               2,
		"/api/v1/backups/coverage?state=stale":       3,
		"/api/v1/vms?state=template":                 1,
		"/api/v1/nodes?kind=panel":                   2,
		"/api/v1/dns/records?proxied=yes":            1,
		"/api/v1/hostnames?via=tunnel":               5,
		"/api/v1/hostnames?owner=linked":             4,
		"/api/v1/finance/machines":                   4,
		"/api/v1/finance/ledger?kind=purchase":       12,
		"/api/v1/audit?step=done":                    1,
		"/api/v1/finance/ledger?per_page=10&page=23": 8,
	} {
		code, body := apiGet(t, h, tok, path)
		if code != 200 || len(data(body)) != n {
			t.Errorf("%s: %d, %d items, want %d", path, code, len(data(body)), n)
		}
	}
	code, body := apiGet(t, h, tok, "/api/v1/services/"+url.PathEscape("clientxcms:main:102"))
	if code != 200 || body["link_method"] != "external_id" || body["server"] == nil || len(body["finding_list"].([]any)) != 1 {
		t.Errorf("service detail: %v", body)
	}
	code, body = apiGet(t, h, tok, "/api/v1/finance/report?year=2026")
	rows, _ := body["rows"].([]any)
	if code != 200 || len(rows) != 12 || body["total"] == nil {
		t.Errorf("report: %d %v", code, body)
	}
	if first := rows[0].(map[string]any); first["turnover"] != "92.00" {
		t.Errorf("amounts must be decimal strings: %v", first["turnover"])
	}
	code, body = apiGet(t, h, tok, "/api/v1/finance/verify")
	if code != 200 || body["ok"] != true || body["entries"].(float64) != 240 {
		t.Errorf("verify: %v", body)
	}
	_, body = apiGet(t, h, tok, "/api/v1/nodes?kind=panel")
	if n := data(body)[0].(map[string]any); n["monthly_cost"] == nil {
		t.Error("a finance token should see node costs")
	}
}

// A network token sees which service is behind a hostname, not whose it is.
func TestAPIHostnamesCustomer(t *testing.T) {
	s, st := demoServer(t)
	h := handler(t, s)
	for _, tc := range []struct {
		scopes []string
		want   bool
	}{{[]string{store.ScopeNetwork}, false}, {[]string{store.ScopeNetwork, store.ScopeBilling}, true}} {
		code, body := apiGet(t, h, newToken(t, st, tc.scopes...), "/api/v1/hostnames?q=map.example.net")
		if code != 200 || len(data(body)) != 1 {
			t.Fatalf("%v: %d %v", tc.scopes, code, body)
		}
		row := data(body)[0].(map[string]any)
		if _, ok := row["customer"]; ok != tc.want || row["service"] == nil || row["tunnel"] == nil {
			t.Errorf("%v: %v", tc.scopes, row)
		}
	}
}

func TestAPIAuth(t *testing.T) {
	s, st := demoServer(t)
	h := handler(t, s)
	inv := newToken(t, st, store.ScopeInfra)

	for _, tok := range []string{"", "nope", "cairn_deadbeef_" + strings.Repeat("a", 43), inv + "x"} {
		code, body := apiGet(t, h, tok, "/api/v1/services")
		if code != http.StatusUnauthorized {
			t.Errorf("token %q: %d %v", tok, code, body)
		}
	}
	if code, _ := apiGet(t, h, inv, "/api/v1/servers"); code != 200 {
		t.Errorf("valid token: %d", code)
	}
	code, body := apiGet(t, h, inv, "/api/v1/services")
	if code != http.StatusForbidden || body["error"].(map[string]any)["code"] != "insufficient_scope" {
		t.Errorf("scope: %d %v", code, body)
	}
	_, body = apiGet(t, h, inv, "/api/v1/nodes?kind=panel")
	if n := data(body)[0].(map[string]any); n["monthly_cost"] != nil {
		t.Error("node costs leaked to a token without the finance scope")
	}
	if code, _ := apiGet(t, h, "", "/api/v1/openapi.json"); code != 200 {
		t.Errorf("openapi should be public: %d", code)
	}

	// Revoked and expired tokens.
	id, _, _ := store.ParseToken(inv)
	st.RevokeToken(context.Background(), id, demoNow)
	if code, _ := apiGet(t, h, inv, "/api/v1/servers"); code != http.StatusUnauthorized {
		t.Errorf("revoked: %d", code)
	}
	secret, tok, _ := store.NewToken("short", []string{store.ScopeInfra}, "test", demoNow.Add(-48*time.Hour), 24*time.Hour)
	st.CreateToken(context.Background(), tok)
	if code, _ := apiGet(t, h, secret, "/api/v1/servers"); code != http.StatusUnauthorized {
		t.Errorf("expired: %d", code)
	}

	// Read routes refuse other methods.
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req := httptest.NewRequest(m, "/api/v1/services", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+inv)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", m, rec.Code)
		}
	}
}

func TestAPIBadParams(t *testing.T) {
	s, st := demoServer(t)
	h := handler(t, s)
	tok := newToken(t, st, store.Scopes...)
	for _, p := range []string{"/api/v1/services?page=0", "/api/v1/services?per_page=501", "/api/v1/finance/report?node=nope",
		"/api/v1/finance/report?from=2026-13", "/api/v1/audit?since=yesterday", "/api/v1/finance/ledger?from=01/01/2026"} {
		if code, body := apiGet(t, h, tok, p); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v", p, code, body)
		}
	}
	if code, _ := apiGet(t, h, tok, "/api/v1/nope"); code != http.StatusNotFound {
		t.Errorf("unknown route: %d", code)
	}
}

func TestAPIRateLimit(t *testing.T) {
	s, st := demoServer(t)
	h := handler(t, s)
	tok := newToken(t, st, store.ScopeInfra)
	limited := false
	for i := 0; i < 60; i++ { // the demo clock is frozen: no refill
		if code, _ := apiGet(t, h, tok, "/api/v1/status"); code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Error("no rate limit")
	}
}

func TestAPIFinanceNotConfigured(t *testing.T) {
	st := memory.New()
	s := &Server{Store: st, Version: "test"}
	h := handler(t, s)
	tok := newToken(t, st, store.Scopes...)
	code, body := apiGet(t, h, tok, "/api/v1/finance/report")
	if code != http.StatusConflict || body["error"].(map[string]any)["code"] != "finance_not_configured" {
		t.Errorf("%d %v", code, body)
	}
	code, body = apiGet(t, h, tok, "/api/v1/status")
	if code != 200 || body["inventory"].(map[string]any)["present"] != false {
		t.Errorf("status on empty store: %v", body)
	}
}

func TestOpenAPIDocument(t *testing.T) {
	s, _ := demoServer(t)
	h := handler(t, s)
	code, body := apiGet(t, h, "", "/api/v1/openapi.json")
	if code != 200 || body["openapi"] != "3.1.0" {
		t.Fatalf("%d %v", code, body)
	}
	paths := body["paths"].(map[string]any)
	ops := 0
	for _, item := range paths {
		ops += len(item.(map[string]any))
	}
	if ops != len(s.apiRoutes()) {
		t.Errorf("%d operations, %d routes", ops, len(s.apiRoutes()))
	}
	post := paths["/api/v1/finance/entries"].(map[string]any)["post"].(map[string]any)
	if post["requestBody"] == nil || post["responses"].(map[string]any)["201"] == nil {
		t.Errorf("POST /finance/entries: %v", post)
	}
	schemas := body["components"].(map[string]any)["schemas"].(map[string]any)
	svc := schemas["serviceOut"].(map[string]any)["properties"].(map[string]any)
	for _, k := range []string{"ref", "customer_email", "status", "due_date", "link_method", "findings"} {
		if _, ok := svc[k]; !ok {
			t.Errorf("serviceOut schema lacks %q", k)
		}
	}
	tok := schemas["statusOut"].(map[string]any)["properties"].(map[string]any)["token"]
	raw, _ := json.Marshal(tok)
	if strings.Contains(string(raw), "hash") {
		t.Error("schema exposes the token hash")
	}
	// Every $ref must resolve.
	raw, _ = json.Marshal(body)
	for _, part := range strings.Split(string(raw), `"$ref":"#/components/schemas/`)[1:] {
		name := part[:strings.Index(part, `"`)]
		if _, ok := schemas[name]; !ok {
			t.Errorf("dangling $ref %s", name)
		}
	}
}
