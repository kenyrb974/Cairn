package prometheus

import (
	"encoding/json"
	"os"
	"testing"
)

// CAIRN_TEST_PROMETHEUS=http://127.0.0.1:9090 reads a real server.
// CAIRN_TEST_PROMETHEUS_TENANT is its tenant, for Mimir.
func TestLive(t *testing.T) {
	addr := os.Getenv("CAIRN_TEST_PROMETHEUS")
	if addr == "" {
		t.Skip("set CAIRN_TEST_PROMETHEUS to the address of a Prometheus that reads node_exporter")
	}
	a, err := New(Options{Name: "live", URL: addr, Tenant: os.Getenv("CAIRN_TEST_PROMETHEUS_TENANT")})
	if err != nil {
		t.Fatal(err)
	}
	list, err := a.Usage(t.Context())
	if err != nil || len(list) == 0 {
		t.Fatalf("%v %v", list, err)
	}
	for _, u := range list {
		raw, _ := json.Marshal(u)
		t.Logf("%s", raw)
	}
	u := list[0]
	if u.CPU == nil || *u.CPU < 0 || *u.CPU > 1 || u.MemTotal == 0 || u.NetIn == nil {
		t.Errorf("%+v", u)
	}
	for label, q := range queries {
		if _, err := a.query(t.Context(), label, q); err != nil {
			t.Errorf("%s: %v", label, err)
		}
	}
}
