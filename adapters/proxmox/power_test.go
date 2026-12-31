package proxmox

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

func fakePower(t *testing.T, rights string, status int) (*Adapter, *[]string) {
	t.Helper()
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			sent = append(sent, r.URL.Path)
			w.WriteHeader(status)
			w.Write([]byte(`{"data":"UPID:pve2:0001:reboot"}`))
			return
		}
		body, ok := map[string]string{
			"/api2/json/cluster/resources": `{"data":[{"type":"node","node":"pve2","status":"offline"},{"type":"qemu","node":"pve2","vmid":100,"status":"running","name":"vps"},
				{"type":"lxc","node":"pve1","vmid":"101","status":"stopped","name":"ct"},{"type":"qemu","node":"pve1","vmid":102,"status":"stopped","template":1}]}`,
			"/api2/json/access/permissions":                 rights,
			"/api2/json/nodes/pve2/qemu/100/status/current": `{"data":{"status":"running","qmpstatus":"running","uptime":3600}}`,
			"/api2/json/nodes/pve1/lxc/101/status/current":  `{"data":{"status":"stopped","uptime":0}}`,
		}[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	a, err := New("pve", srv.URL, "cairn@pve!t=secret", "")
	if err != nil {
		t.Fatal(err)
	}
	return a, &sent
}

func TestPower(t *testing.T) {
	a, sent := fakePower(t, `{}`, http.StatusOK)
	for id, want := range map[string]struct {
		state core.PowerState
		path  string
	}{
		"100": {core.PowerState{State: "running", Uptime: time.Hour}, "/api2/json/nodes/pve2/qemu/100/status/reboot"},
		"101": {core.PowerState{State: "offline"}, "/api2/json/nodes/pve1/lxc/101/status/start"},
	} {
		srv, err := a.Server(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		srv.NodeID = "elsewhere" // it moved since
		if got, err := a.PowerState(t.Context(), srv); err != nil || got != want.state {
			t.Errorf("%s: %+v, %v", id, got, err)
		}
		*sent = nil
		if err := a.Restart(t.Context(), srv); err != nil || len(*sent) != 1 || (*sent)[0] != want.path {
			t.Errorf("%s: %v, sent %v", id, err, *sent)
		}
	}
	for _, id := range []string{"102", "999", "../100"} { // template, gone, not a number
		if _, err := a.Server(t.Context(), id); err == nil {
			t.Errorf("%s accepted", id)
		}
	}
	a, _ = fakePower(t, `{}`, http.StatusForbidden)
	var no *core.Refusal
	if err := a.Restart(t.Context(), core.Server{Ref: a.ref("100")}); !errors.As(err, &no) {
		t.Errorf("without the right: %v", err)
	}
	a, sent = fakePower(t, `{}`, http.StatusInternalServerError)
	var se *httpx.StatusError
	if err := a.Restart(t.Context(), core.Server{Ref: a.ref("100")}); !errors.As(err, &se) || len(*sent) != 1 {
		t.Errorf("sent %d times: %v", len(*sent), err)
	}
}

func TestRights(t *testing.T) {
	for name, c := range map[string]struct {
		rights string
		want   string // the guests it may restart
	}{
		"read only":     {`{"data":{"/":{"VM.Audit":1,"Sys.Audit":1}}}`, ""},
		"everywhere":    {`{"data":{"/":{"VM.PowerMgmt":1}}}`, "100 101 102 "},
		"all guests":    {`{"data":{"/":{"VM.Audit":1},"/vms":{"VM.PowerMgmt":1}}}`, "100 101 102 "},
		"not below":     {`{"data":{"/vms":{"VM.PowerMgmt":0}}}`, ""},
		"one":           {`{"data":{"/vms":{"VM.Audit":1},"/vms/100":{"VM.Audit":1,"VM.PowerMgmt":0}}}`, "100 "},
		"all but one":   {`{"data":{"/vms":{"VM.PowerMgmt":1},"/vms/100":{"VM.Audit":1}}}`, "101 102 "},
		"no permission": {`nonsense`, ""},
	} {
		a, _ := fakePower(t, c.rights, http.StatusOK)
		p, err := a.Collect(t.Context())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := ""
		for _, v := range p.VMs {
			if v.Restart {
				got += v.Ref.ID + " "
			}
		}
		if got != c.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// A token without the right to see VMs gets the hosts, and no error.
func TestNoRightToSeeVMs(t *testing.T) {
	for rights, want := range map[string]int{`{"data":{}}`: 1, `{"data":{"/":{"Sys.Audit":1}}}`: 1, `{"data":{"/vms":{"VM.Audit":0}}}`: 0, `oops`: 0} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api2/json/cluster/resources":
				w.Write([]byte(`{"data":[{"type":"node","node":"pve1","status":"offline"}]}`))
			case "/api2/json/access/permissions":
				w.Write([]byte(rights))
			}
		}))
		a, _ := New("pve", srv.URL, "cairn@pve!t=secret", "")
		if p, err := a.Collect(t.Context()); err != nil || len(p.Warnings) != want {
			t.Errorf("%s: %+v %v", rights, p, err)
		}
		srv.Close()
	}
}
