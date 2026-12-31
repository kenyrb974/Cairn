package proxmox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestUsageContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file := map[string]string{"/api2/json/cluster/resources": "cluster_usage.json", "/api2/json/nodes/pve1/rrddata": "node_rrddata.json"}[r.URL.Path]
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
		if file == "" { // pve3 does not give its history
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if file == "node_rrddata.json" && (r.URL.Query().Get("timeframe") != "hour" || r.URL.Query().Get("cf") != "AVERAGE") {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "proxmox", "v8", file))
		if err != nil {
			t.Error(err)
		}
		w.Write(b)
	}))
	defer srv.Close()
	a, err := New("pve", srv.URL, "cairn@pve!ro=secret", "")
	if err != nil {
		t.Fatal(err)
	}
	list, err := a.Usage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]core.Usage{}
	for _, u := range list {
		if _, twice := got[u.Ref.ID]; twice {
			t.Errorf("%s twice", u.Ref.ID)
		}
		got[u.Ref.ID] = u
	}
	if v := got["101"]; !v.Down || v.Uptime != 0 || v.MemTotal != 0 || v.Kind != core.UsageVM {
		t.Errorf("stopped vm: %+v", v)
	}
	if v := got["200"]; v.Down || v.Uptime != 5000*time.Second {
		t.Errorf("container: %+v", v)
	}
	if len(got) != 7 { // not pve2 (offline), the second copy of nfs, nor the pool
		t.Errorf("%d machines: %+v", len(got), list)
	}
	if n := got["pve1"]; n.Kind != core.UsageNode || *n.CPU != 0.25 || n.MemUsed != 68719476736 || n.DiskTotal != 100861726720 || n.NetIn == nil || *n.NetIn != 1500.5 || *n.NetOut != 2500 {
		t.Errorf("node: %+v", n)
	}
	if n := got["pve3"]; n.CPU == nil || n.NetIn != nil {
		t.Errorf("node without history: %+v", n)
	}
	if v := got["100"]; v.Kind != core.UsageVM || v.Name != "node-eu-1" || v.Host != "pve1" || v.DiskTotal != 0 || *v.NetInTotal != 123456789 || v.NetIn != nil {
		t.Errorf("vm: %+v", v)
	}
	if c := got["200"]; c.Kind != core.UsageContainer || c.DiskUsed != 2147483648 || c.DiskTotal == 0 {
		t.Errorf("container: %+v", c)
	}
	if s := got["storage/pve1/local"]; s.Kind != core.UsageStorage || s.Name != "local" || s.Host != "pve1" || s.CPU != nil || s.DiskUsed == 0 {
		t.Errorf("storage: %+v", s)
	}
	if s := got["storage/nfs"]; s.Host != "" || s.DiskTotal == 0 {
		t.Errorf("shared storage: %+v", s)
	}
}
