package proxmox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api2/json/cluster/resources" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "PVEAPIToken=cairn@pve!ro=secret" {
			t.Errorf("auth = %q", got)
		}
		b, _ := os.ReadFile(filepath.Join("..", "..", "testdata", "proxmox", "v8", "cluster_resources.json"))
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
