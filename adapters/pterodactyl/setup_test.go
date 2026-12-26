package pterodactyl

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
)

// The answers have the shape Pterodactyl 1.15 gives.
func TestSetup(t *testing.T) {
	var calls []string
	mux := http.NewServeMux()
	answer := func(pattern string, code int, body string) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if r.Method != http.MethodGet {
				calls = append(calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/client/servers/u")+" "+string(raw))
			}
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		})
	}
	const schedule = `{"attributes":{"id":7,"name":"Night","cron":{"day_of_week":"*","day_of_month":"*","month":"*","hour":"5","minute":"0"},"is_active":true,"only_when_online":true,
		"relationships":{"tasks":{"data":[{"attributes":{"sequence_id":2,"action":"power","payload":"restart","time_offset":60,"continue_on_failure":true}},
		{"attributes":{"sequence_id":1,"action":"command","payload":"say bye","time_offset":0,"continue_on_failure":false}}]}}}}`
	answer("GET /api/client/servers/u/startup", 200, `{"data":[{"attributes":{"env_variable":"VERSION","default_value":"latest","server_value":"1.21","is_editable":true}},
		{"attributes":{"env_variable":"MOTD","default_value":"hello","server_value":null,"is_editable":false}}]}`)
	answer("GET /api/client/servers/u/schedules", 200, `{"data":[`+schedule+`]}`)
	answer("PUT /api/client/servers/u/startup/variable", 200, `{}`)
	answer("POST /api/client/servers/u/schedules", 200, schedule)
	answer("POST /api/client/servers/u/schedules/7", 200, schedule)
	answer("POST /api/client/servers/u/schedules/7/tasks", 422, `{}`)
	answer("DELETE /api/client/servers/u/schedules/7", 204, ``)
	answer("DELETE /api/client/servers/u/schedules/8", 404, ``)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	p := fakePlace(srv.URL)

	got, err := p.Setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Variables, []core.Variable{{Key: "VERSION", Value: "1.21", Editable: true}, {Key: "MOTD", Value: "hello"}}) {
		t.Errorf("%+v", got.Variables)
	}
	want := core.Schedule{ID: "7", Name: "Night", Cron: core.Cron{Minute: "0", Hour: "5", DayOfMonth: "*", Month: "*", DayOfWeek: "*"}, Active: true, OnlyOnline: true,
		Tasks: []core.ScheduleTask{{Action: "command", Payload: "say bye"}, {Action: "power", Payload: "restart", Offset: 60, Continue: true}}}
	if len(got.Schedules) != 1 || !got.Schedules[0].Same(want) || got.Schedules[0].ID != "7" || !got.Schedules[0].Active {
		t.Errorf("%+v", got.Schedules)
	}

	if err := p.SetVariable(t.Context(), "VERSION", "1.20"); err != nil {
		t.Error(err)
	}
	if _, err := p.AddSchedule(t.Context(), want); err == nil {
		t.Error("a schedule without its tasks was accepted")
	}
	if err := p.StartSchedule(t.Context(), want); err != nil {
		t.Error(err)
	}
	if err := p.DeleteSchedule(t.Context(), "8"); err != nil {
		t.Errorf("already gone: %v", err)
	}
	if len(calls) != 6 || calls[0] != `PUT /startup/variable {"key":"VERSION","value":"1.20"}` || !strings.HasPrefix(calls[2], "POST /schedules/7/tasks ") || !strings.HasPrefix(calls[3], "DELETE /schedules/7 ") {
		t.Fatalf("%q", calls)
	}
	for i, active := range map[int]bool{1: false, 4: true} {
		var body map[string]any
		_, raw, _ := strings.Cut(calls[i][5:], " ")
		if err := json.Unmarshal([]byte(raw), &body); err != nil || body["is_active"] != active || body["hour"] != "5" || body["only_when_online"] != true {
			t.Errorf("%s: %v", calls[i], err)
		}
	}
}
