package pterodactyl

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestStopCause(t *testing.T) {
	from := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	to := from.Add(5 * time.Minute)
	act := func(event, properties string, after time.Duration) string {
		return fmt.Sprintf(`{"attributes":{"event":%q,"ip":"203.0.113.9","properties":%s,"timestamp":%q}}`, event, properties, from.Add(after).Format(time.RFC3339))
	}
	schedule := func(action, payload string, processing bool, after time.Duration) string {
		return fmt.Sprintf(`{"attributes":{"is_processing":%t,"last_run_at":%q,"relationships":{"tasks":{"data":[
			{"attributes":{"action":"command","payload":"say bye","time_offset":0}},{"attributes":{"action":%q,"payload":%q,"time_offset":60}}]}}}}`,
			processing, from.Add(after).Format(time.RFC3339), action, payload)
	}
	busy := strings.TrimSuffix(strings.Repeat(act("server:console.command", `{"command":"say hi"}`, time.Minute)+",", activityPage), ",")
	for name, c := range map[string]struct {
		acts, schedules string
		want            core.StopCause
		fails           bool
	}{
		"nothing":            {want: core.StopUnexpected},
		"started by hand":    {acts: act("server:power.start", "[]", time.Minute), want: core.StopUnexpected},
		"restarted":          {acts: act("server:power.restart", "{}", time.Minute), want: core.StopAsked},
		"restarted before":   {acts: act("server:power.restart", "{}", -time.Minute), want: core.StopUnexpected},
		"restarted after":    {acts: act("server:power.restart", "{}", 6*time.Minute), want: core.StopUnexpected},
		"stop typed":         {acts: act("server:console.command", `{"command":"/Stop now"}`, time.Minute), want: core.StopAsked},
		"something typed":    {acts: act("server:console.command", `{"command":"say stop"}`, time.Minute), want: core.StopUnexpected},
		"too much to read":   {acts: busy, fails: true},
		"scheduled":          {schedules: schedule("power", "restart", false, time.Minute), want: core.StopPlanned},
		"scheduled command":  {schedules: schedule("command", "stop", false, time.Minute), want: core.StopPlanned},
		"scheduled start":    {schedules: schedule("power", "start", false, time.Minute), want: core.StopUnexpected},
		"scheduled long ago": {schedules: schedule("power", "restart", false, -time.Hour), want: core.StopUnexpected},
		"schedule running":   {schedules: schedule("power", "restart", true, -time.Hour), fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("%s %s", r.Method, r.URL)
				}
				switch r.URL.Path {
				case "/api/application/servers/7":
					fmt.Fprint(w, `{"attributes":{"id":7,"uuid":"u7"}}`)
				case "/api/client/servers/u7/activity":
					kind, page := r.URL.Query().Get("filter[event]"), []string{}
					if c.acts != "" && strings.Contains(c.acts, kind) {
						page = append(page, c.acts)
					}
					if r.URL.Query().Get("sort") != "-timestamp" || kind == "" {
						t.Errorf("asked %s", r.URL)
					}
					fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(page, ","))
				case "/api/client/servers/u7/schedules":
					fmt.Fprintf(w, `{"data":[%s]}`, c.schedules)
				default:
					t.Errorf("unexpected %s", r.URL)
				}
			}))
			defer srv.Close()
			a, err := New("eu", "pterodactyl", srv.URL, "ptla_x", "")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.StopCause(context.Background(), a.ref(7), from, to); err == nil {
				t.Error("answered without a client key")
			}
			if err := a.AllowPower("ptlc_x", ""); err != nil {
				t.Fatal(err)
			}
			got, err := a.StopCause(context.Background(), a.ref(7), from, to)
			if got != c.want || (err != nil) != c.fails {
				t.Errorf("%q, %v", got, err)
			}
			if _, err := a.StopCause(context.Background(), core.SourceRef{System: "pterodactyl", Instance: "other", ID: "7"}, from, to); err == nil {
				t.Error("answered for another panel")
			}
		})
	}
}
