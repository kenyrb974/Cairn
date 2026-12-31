package proxmox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestStopCause(t *testing.T) {
	from := time.Unix(1_800_000_000, 0)
	to := from.Add(5 * time.Minute)
	at := func(id, kind string, start, end time.Duration) string {
		return fmt.Sprintf(`{"id":%q,"type":%q,"starttime":%d,"endtime":%d,"user":"root@pam"}`, id, kind, from.Add(start).Unix(), from.Add(end).Unix())
	}
	everywhere := `{"/":{"Sys.Audit":1,"VM.Audit":1}}`
	for name, c := range map[string]struct {
		rights, status, mine, backups string
		want                          core.StopCause
		fails                         bool
	}{
		"nothing":           {rights: everywhere, want: core.StopUnexpected},
		"only started":      {rights: everywhere, mine: at("100", "qmstart", time.Minute, time.Minute), want: core.StopUnexpected},
		"restarted":         {rights: everywhere, mine: at("100", "qmreboot", time.Minute, 2*time.Minute), want: core.StopAsked},
		"by HA":             {rights: everywhere, mine: at("vm:100", "hastop", time.Minute, 2*time.Minute), want: core.StopAsked},
		"of another":        {rights: everywhere, mine: at("vm:1100", "hastop", time.Minute, 2*time.Minute), want: core.StopUnexpected},
		"long before":       {rights: everywhere, mine: at("100", "qmstop", -time.Hour, -time.Hour), want: core.StopUnexpected},
		"slow move":         {rights: everywhere, mine: at("100", "qmigrate", -time.Hour, time.Minute), want: core.StopAsked},
		"backup of all":     {rights: everywhere, backups: at("", "vzdump", -time.Hour, time.Hour), want: core.StopPlanned},
		"backup of another": {rights: everywhere, backups: at("200", "vzdump", -time.Hour, time.Hour), want: core.StopUnexpected},
		"no right":          {rights: `{"/vms":{"VM.Audit":1}}`, fails: true},
		"right here only":   {rights: `{"/":{"Sys.Audit":0}}`, fails: true},
		"node down":         {rights: everywhere, status: "offline", fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("%s %s", r.Method, r.URL)
				}
				q := r.URL.Query()
				switch r.URL.Path {
				case "/api2/json/access/permissions":
					fmt.Fprintf(w, `{"data":%s}`, c.rights)
				case "/api2/json/cluster/resources":
					status := c.status
					if status == "" {
						status = "online"
					}
					fmt.Fprintf(w, `{"data":[{"type":"node","node":"pve1","status":%q}]}`, status)
				case "/api2/json/nodes/pve1/tasks":
					list := c.mine
					if q.Get("vmid") != "100" {
						list = c.backups
						if q.Get("typefilter") != "vzdump" {
							t.Errorf("asked %s", r.URL)
						}
					}
					if q.Get("until") != fmt.Sprint(to.Unix()) || q.Get("source") != "all" {
						t.Errorf("asked %s", r.URL)
					}
					fmt.Fprintf(w, `{"data":[%s]}`, list)
				default:
					t.Errorf("unexpected %s", r.URL)
				}
			}))
			defer srv.Close()
			a, err := New("pve", srv.URL, "cairn@pve!ro=secret", "")
			if err != nil {
				t.Fatal(err)
			}
			got, err := a.StopCause(context.Background(), a.ref("100"), from, to)
			if got != c.want || (err != nil) != c.fails {
				t.Errorf("%q, %v", got, err)
			}
		})
	}
	a, err := New("pve", "http://127.0.0.1:1", "cairn@pve!ro=secret", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []core.SourceRef{a.ref("pve1"), {System: "proxmox", Instance: "other", ID: "100"}} {
		if c, err := a.StopCause(context.Background(), ref, from, to); err == nil {
			t.Errorf("%s: %q", ref, c)
		}
	}
}
