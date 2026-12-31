package pbs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func server(t *testing.T, routes map[string]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method %s", r.Method)
		}
		if r.Header.Get("Authorization") != "PBSAPIToken=cairn@pbs!ro:s3cret" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		key := r.URL.Path
		if ns := r.URL.Query().Get("ns"); ns != "" {
			key += "?ns=" + ns
		}
		file, ok := routes[key]
		if !ok {
			http.Error(w, `{"data":null,"message":"no such route"}`, http.StatusNotFound)
			return
		}
		b, err := os.ReadFile("../../testdata/pbs/v3/" + file)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(b)
	}))
}

func TestCollectSnapshotsAcrossNamespaces(t *testing.T) {
	srv := server(t, map[string]string{
		"/api2/json/admin/datastore":                          "datastores.json",
		"/api2/json/admin/datastore/main/namespace":           "namespaces.json",
		"/api2/json/admin/datastore/main/snapshots":           "snapshots_root.json",
		"/api2/json/admin/datastore/main/snapshots?ns=pve-eu": "snapshots_pve-eu.json",
	})
	defer srv.Close()
	a, err := New(Options{Name: "pbs", URL: srv.URL, Token: "cairn@pbs!ro:s3cret", Link: "pve"})
	if err != nil {
		t.Fatal(err)
	}
	a.WithClient(httpx.New(map[string]string{"Authorization": "PBSAPIToken=cairn@pbs!ro:s3cret"}))
	p, err := a.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Backups) != 3 {
		t.Fatalf("backups = %+v", p.Backups)
	}
	host, vm, ct := p.Backups[0], p.Backups[1], p.Backups[2]
	if host.Hint.Kind != "" || host.Location != "main" {
		t.Errorf("host = %+v", host)
	}
	if vm.Name != "vm/100/2026-12-14T03:00:02Z" || vm.Location != "main/pve-eu" || !vm.Protected || !vm.Encrypted || vm.Verified != "ok" {
		t.Errorf("vm = %+v", vm)
	}
	if vm.Hint != (core.BackupHint{Kind: core.HintVMID, ID: "100", Instance: "pve"}) {
		t.Errorf("vm hint = %+v", vm.Hint)
	}
	if !vm.CreatedAt.Equal(time.Date(2026, 12, 14, 3, 0, 2, 0, time.UTC)) {
		t.Errorf("time = %v", vm.CreatedAt)
	}
	if !ct.Failed() || ct.Verified != "failed" {
		t.Errorf("ct = %+v", ct)
	}
}

func TestOldServerWithoutNamespaces(t *testing.T) {
	srv := server(t, map[string]string{
		"/api2/json/admin/datastore/main/snapshots": "snapshots_root.json",
	})
	defer srv.Close()
	a, _ := New(Options{Name: "pbs", URL: srv.URL, Token: "cairn@pbs!ro:s3cret", Datastore: "main"})
	a.WithClient(httpx.New(map[string]string{"Authorization": "PBSAPIToken=cairn@pbs!ro:s3cret"}))
	p, err := a.Collect(context.Background())
	if err != nil || len(p.Backups) != 1 {
		t.Fatalf("p = %+v, err = %v", p, err)
	}
}

func TestForbiddenExplainsRole(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	a, _ := New(Options{Name: "pbs", URL: srv.URL, Token: "cairn@pbs!ro:s3cret", Datastore: "main"})
	_, err := a.Collect(context.Background())
	if err == nil || !strings.Contains(err.Error(), "DatastoreAudit") {
		t.Fatalf("err = %v", err)
	}
}

// A server that hides everything from a token answers an empty list, and
// lists a backup as soon as it begins. Both seen on a real 4.2.
func TestNotTakenForGood(t *testing.T) {
	answer := `{"data":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/snapshots") {
			w.Write([]byte(`{"data":[{"backup-type":"ct","backup-id":"103","backup-time":1798749550,"files":[],"owner":"lent@pbs","protected":false}]}`))
			return
		}
		w.Write([]byte(answer))
	}))
	defer srv.Close()
	a, _ := New(Options{Name: "pbs", URL: srv.URL, Token: "cairn@pbs!ro:s3cret"})
	if p, err := a.Collect(t.Context()); err == nil || !strings.Contains(err.Error(), "DatastoreAudit") {
		t.Errorf("no right: %+v %v", p, err)
	}
	answer = `{"data":[{"store":"main","ns":""}]}`
	p, err := a.Collect(t.Context())
	if err != nil || len(p.Backups) != 1 || p.Backups[0].Status != core.BackupRunning {
		t.Errorf("%+v %v", p, err)
	}
}

func TestTokenFormat(t *testing.T) {
	if _, err := New(Options{Name: "pbs", URL: "https://pbs:8007", Token: "nope"}); err == nil {
		t.Fatal("expected error")
	}
}

// An error on the namespaces is not "there are none": their backups would vanish.
func TestNamespacesUnreadable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/namespace") {
			w.WriteHeader(http.StatusNotImplemented)
			return
		}
		w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	a, _ := New(Options{Name: "pbs", URL: srv.URL, Token: "cairn@pbs!ro:s3cret", Datastore: "main"})
	if p, err := a.Collect(context.Background()); err == nil {
		t.Fatalf("taken as a server without namespaces: %+v", p)
	}
}
