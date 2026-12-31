package proxmox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestCollectContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file := map[string]string{"/api2/json/cluster/resources": "cluster_resources.json", "/api2/json/nodes/pve1/status": "node_status.json",
			"/api2/json/nodes/pve1/disks/list": "node_disks.json", "/api2/json/access/permissions": "permissions.json"}[r.URL.Path]
		if r.Method != http.MethodGet || file == "" { // nothing is asked to pve2, which is offline
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "PVEAPIToken=cairn@pve!ro=secret" {
			t.Errorf("auth = %q", got)
		}
		b, _ := os.ReadFile(filepath.Join("..", "..", "testdata", "proxmox", "v8", file))
		w.Write(b)
	}))
	defer srv.Close()
	a, err := New("pve", srv.URL, "cairn@pve!ro=secret", "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Nodes) != 2 || p.Nodes[0].Status != "online" || p.Nodes[1].Status != "offline" {
		t.Errorf("nodes = %+v", p.Nodes)
	}
	n := func(v int) *int { return &v }
	want := core.Hardware{CPU: "AMD EPYC 7302P 16-Core Processor", Sockets: 1, Threads: 32, Memory: 137438953472, System: "Proxmox VE 8.2.2", Kernel: "6.8.4-2-pve",
		DisksRead: true, Disks: []core.Disk{
			{Path: "/dev/nvme0n1", Model: "SAMSUNG MZQL2960HCJR", Serial: "S64FNE0R000001", Type: "nvme", Size: 960197124096, Health: core.DiskOK, Worn: n(4)},
			{Path: "/dev/sda", Model: "ST8000NM000A", Serial: "WKD00001", Type: "hdd", Size: 8001563222016, Health: core.DiskFailing},
			{Path: "/dev/sdb", Type: "ssd", Size: 480103981056, Health: core.DiskOK, Worn: n(100)},
			{Path: "/dev/sdc", Size: 15376318464},
		}}
	if h := p.Nodes[0].Hardware; h == nil || !reflect.DeepEqual(*h, want) {
		t.Errorf("hardware = %+v", h)
	}
	if p.Nodes[1].Hardware != nil {
		t.Error("an offline node has no hardware")
	}
	if len(p.VMs) != 4 {
		t.Fatalf("vms = %+v (storage and pool must be ignored)", p.VMs)
	}
	if v := p.VMs[0]; v.Ref.ID != "100" || v.Name != "node-eu-1" || v.Kind != "qemu" || v.Status != "running" || v.Template {
		t.Errorf("vm 100 = %+v", v)
	}
	if !p.VMs[2].Template || p.VMs[3].Kind != "lxc" {
		t.Errorf("vms = %+v", p.VMs)
	}
}

func TestBadTokenFormatRejected(t *testing.T) {
	if _, err := New("pve", "https://pve.example.com:8006", "justasecret", ""); err == nil {
		t.Fatal("expected error")
	}
}

func TestCAFileMustContainPEM(t *testing.T) {
	f := filepath.Join(t.TempDir(), "ca.pem")
	os.WriteFile(f, []byte("not a cert"), 0o600)
	_, err := New("pve", "https://pve.example.com:8006", "a@pve!b=c", f)
	if err == nil || !strings.Contains(err.Error(), "PEM") {
		t.Fatalf("err = %v", err)
	}
}

func TestSelfSignedWithCAFile(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[{"id":"node/pve1","type":"node","node":"pve1","status":"online"}]}`))
	}))
	defer srv.Close()

	// Without the CA: TLS must fail (verification is never disabled).
	a, _ := New("pve", srv.URL, "a@pve!b=c", "")
	a.http.MaxRetries = 0
	if _, err := a.Collect(context.Background()); err == nil {
		t.Fatal("expected TLS error without ca_file")
	}

	// With the server certificate as CA: works.
	ca := filepath.Join(t.TempDir(), "ca.pem")
	writeCert(t, srv, ca)
	a, err := New("pve", srv.URL, "a@pve!b=c", ca)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := a.Collect(context.Background()); err != nil || len(p.Nodes) != 1 {
		t.Fatalf("p = %+v, err = %v", p, err)
	}
}

// A token without the right to read the disks still gives the rest, and a
// node that refuses everything is still in the inventory.
func TestHardwareRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/json/cluster/resources":
			w.Write([]byte(`{"data":[{"id":"node/a","type":"node","node":"a","status":"online"},{"id":"node/b","type":"node","node":"b","status":"online"}]}`))
		case "/api2/json/nodes/a/status":
			w.Write([]byte(`{"data":{"cpuinfo":{"model":"X","cpus":4}}}`))
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer srv.Close()
	a, _ := New("pve", srv.URL, "a@pve!b=c", "")
	p, err := a.Collect(t.Context())
	if err != nil || len(p.Nodes) != 2 {
		t.Fatal(p, err)
	}
	if h := p.Nodes[0].Hardware; h == nil || h.CPU != "X" || h.DisksRead {
		t.Errorf("a: %+v", h)
	}
	if p.Nodes[1].Hardware != nil {
		t.Errorf("b: %+v", p.Nodes[1].Hardware)
	}
}
