package prometheus

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

// serve answers each query of the adapter with the lines written for it:
// labels, a space, a value.
func serve(t *testing.T, answers map[string][]string) *Adapter {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "cairn" || p != "secret" || r.Method != http.MethodGet || r.URL.Path != "/prom/api/v1/query" {
			w.WriteHeader(401)
			return
		}
		label := "names"
		for l, q := range queries {
			if q == r.URL.Query().Get("query") {
				label = l
			}
		}
		var out []string
		for _, line := range answers[label] {
			i := strings.LastIndex(line, " ")
			out = append(out, fmt.Sprintf(`{"metric":{%s},"value":[1766822400,"%s"]}`, line[:i], line[i+1:]))
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[%s]}}`, strings.Join(out, ","))
	}))
	t.Cleanup(srv.Close)
	a, err := New(Options{Name: "mon", URL: srv.URL + "/prom/", User: "cairn", Token: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

const eu1, win = `"instance":"192.0.2.1:9100"`, `"instance":"win1:9182"`

func TestUsage(t *testing.T) {
	fs := func(device, mount, kind, value string) string {
		return fmt.Sprintf(`%s,"device":"%s","mountpoint":"%s","fstype":"%s" %s`, eu1, device, mount, kind, value)
	}
	a := serve(t, map[string][]string{
		"names":       {eu1 + `,"nodename":"eu1" 1`, win + `,"hostname":"WIN1" 1`, eu1 + `,"nodename":"eu1","job":"twice" 1`},
		"settled":     {eu1 + " 1"},
		"cpu":         {eu1 + " 0.25", win + " NaN"},
		"memory":      {eu1 + " 8000000000", win + " 4000000000"},
		"free memory": {eu1 + " 2000000000"},
		"net in":      {eu1 + " 1500.5", win + " 3"},
		"cpu heat":    {eu1 + " 61"},
		"disk size": {fs("/dev/sda1", "/", "ext4", "100000000000"), fs("/dev/sda1", "/var/lib/bind", "ext4", "100000000000"), fs("/dev/sda2", "/boot", "ext4", "500000000"),
			fs("tank", "/tank", "zfs", "510000000000"), fs("tank/vm", "/tank/vm", "zfs", "700000000000"), win + `,"volume":"C:" 50000000000`, win + `,"volume":"HarddiskVolume3" 5000000000`},
		"disk free": {fs("/dev/sda1", "/", "ext4", "40000000000"), fs("/dev/sda1", "/var/lib/bind", "ext4", "40000000000"), fs("/dev/sda2", "/boot", "ext4", "1"),
			fs("tank", "/tank", "zfs", "500000000000"), fs("tank/vm", "/tank/vm", "zfs", "500000000000"), win + `,"volume":"C:" 10000000000`, win + `,"volume":"HarddiskVolume3" 1`},
		"disk avail": {fs("/dev/sda1", "/", "ext4", "35000000000"), fs("tank", "/tank", "zfs", "500000000000"), fs("tank/vm", "/tank/vm", "zfs", "500000000000")},
	})
	list, err := a.Usage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("%+v", list)
	}
	u, tank, w := list[0], list[1], list[2]
	if u.Name != "eu1" || u.Ref.ID != "192.0.2.1:9100" || *u.CPU != 0.25 || u.MemUsed != 6e9 || u.MemTotal != 8e9 || u.DiskUsed != 6e10 || u.DiskTotal != 95e9 || *u.NetIn != 1500.5 || u.NetOut != nil || *u.CPUTemp != 61 || u.DiskTemp != nil {
		t.Errorf("%+v", u)
	}
	if fmt.Sprint(u.Aliases) != "[eu1 192.0.2.1]" {
		t.Errorf("%v", u.Aliases)
	}
	if tank.Kind != core.UsageStorage || tank.Host != "eu1" || tank.Name != "/tank" || tank.DiskUsed != 21e10 || tank.DiskTotal != 71e10 {
		t.Errorf("%+v", tank)
	}
	// What is not known stays so: no processor, no free memory, a rate too young.
	if w.Name != "WIN1" || w.CPU != nil || w.MemTotal != 0 || w.NetIn != nil || w.DiskUsed != 4e10 || w.DiskTotal != 5e10 {
		t.Errorf("%+v", w)
	}
	if p, err := a.Collect(t.Context()); err != nil || len(p.Warnings) != 0 {
		t.Errorf("%v %v", p, err)
	}
}

func TestEmptyAndRefused(t *testing.T) {
	a := serve(t, nil)
	if p, err := a.Collect(t.Context()); err != nil || len(p.Warnings) != 1 {
		t.Errorf("%v %v", p, err)
	}
	if list, err := a.Usage(t.Context()); err != nil || len(list) != 0 {
		t.Errorf("%v %v", list, err)
	}
	delete(a.http.Headers, "Authorization")
	if _, err := a.Usage(t.Context()); err == nil || strings.Contains(err.Error(), "uname") {
		t.Errorf("without the password: %v", err)
	}
}
