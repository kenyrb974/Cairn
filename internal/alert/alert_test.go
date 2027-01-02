package alert

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/mailer/mailertest"
)

type recorder struct {
	name   string
	wants  wants
	mu     sync.Mutex
	events []Event
	fail   error
}

func (r *recorder) Name() string      { return r.name }
func (r *recorder) Wants(k Kind) bool { return r.wants.Wants(k) }
func (r *recorder) Send(_ context.Context, e Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	return r.fail
}
func (r *recorder) take() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.events
	r.events = nil
	return out
}

func ref(sys, id string) core.SourceRef { return core.SourceRef{System: sys, Instance: "x", ID: id} }

// inv builds an inventory with the given sources in error and, if
// mismatch, service 1 active while its server is suspended (D01, high).
func inv(mismatch bool, failing ...string) *core.Inventory {
	i := &core.Inventory{Sources: []core.SourceInfo{
		{Name: "main", System: "clientxcms", Kind: core.KindBilling, OK: true},
		{Name: "eu", System: "pterodactyl", Kind: core.KindPanel, OK: true},
	}}
	i.Services = []core.Service{{Ref: ref("clientxcms", "1"), Name: "s1", Status: core.StatusActive, PanelType: "pterodactyl"}}
	i.Servers = []core.Server{{Ref: ref("pterodactyl", "10"), Name: "v10", ExternalID: "1", Suspended: mismatch}}
	i.Links = core.LinkServices(i.Services, i.Servers, nil)
	for _, f := range failing {
		i.Errors = append(i.Errors, core.CollectError{Source: f, Err: "connection refused"})
	}
	return i
}

func titlesOf(es []Event) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Title)
	}
	return out
}

func TestMonitorReportsOnceThenRepeatsAndResolves(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	all := &recorder{name: "all"}
	drifts := &recorder{name: "drift-only", wants: wants{KindDrift}}
	m := &Monitor{Notifiers: []Notifier{all, drifts}, Repeat: 6 * time.Hour, Now: func() time.Time { return now }}
	ctx := context.Background()

	m.Inventory(ctx, inv(true, "pve", "cf"))
	got := all.take()
	if len(got) != 2 || got[0].Title != "2 sources injoignables" || got[1].Title != "nouvelle anomalie grave" {
		t.Fatalf("first pass: %q", titlesOf(got))
	}
	if !strings.Contains(got[1].Lines[0], "D01") || strings.Contains(got[0].Text(), "✅") {
		t.Errorf("content: %q", got[1].Text())
	}
	if d := drifts.take(); len(d) != 1 || d[0].Kind != KindDrift {
		t.Errorf("drift-only channel got %q", titlesOf(d))
	}

	now = now.Add(15 * time.Minute)
	m.Inventory(ctx, inv(true, "pve", "cf"))
	if got := all.take(); len(got) != 0 {
		t.Fatalf("same problems sent again: %q", titlesOf(got))
	}

	now = now.Add(6 * time.Hour)
	m.Inventory(ctx, inv(true, "pve"))
	got = all.take()
	want := []string{"source toujours injoignable", "source rétablie", "anomalie grave toujours présente"}
	if strings.Join(titlesOf(got), "|") != strings.Join(want, "|") {
		t.Fatalf("after 6 h: %q", titlesOf(got))
	}
	if !strings.Contains(got[0].Lines[0], "depuis 6 h") || !got[1].Resolved {
		t.Errorf("reminder or resolution: %+v", got)
	}

	now = now.Add(time.Minute)
	m.Inventory(ctx, inv(false))
	got = all.take()
	if strings.Join(titlesOf(got), "|") != "source rétablie|anomalie grave résolue" {
		t.Fatalf("all clear: %q", titlesOf(got))
	}

	var nilMonitor *Monitor
	nilMonitor.Inventory(ctx, inv(true, "pve")) // no panic
	nilMonitor.ActionFailed(ctx, "a", "suspend", "x", "y")
}

func TestMonitorWithoutRepeat(t *testing.T) {
	now := time.Now()
	r := &recorder{name: "r"}
	m := &Monitor{Notifiers: []Notifier{r}, Now: func() time.Time { return now }}
	m.Inventory(context.Background(), inv(false, "pve"))
	now = now.Add(48 * time.Hour)
	m.Inventory(context.Background(), inv(false, "pve"))
	if got := r.take(); len(got) != 1 {
		t.Errorf("repeat 0: %q", titlesOf(got))
	}
}

func TestActionFailedAndChannelErrors(t *testing.T) {
	broken := &recorder{name: "broken", fail: errors.New("boom")}
	actions := &recorder{name: "actions", wants: wants{KindAction}}
	sources := &recorder{name: "sources", wants: wants{KindSource}}
	var logged []string
	m := &Monitor{Notifiers: []Notifier{broken, actions, sources}, Logf: func(f string, a ...any) { logged = append(logged, f) }}
	m.ActionFailed(context.Background(), "keny", "suspend", "clientxcms:main:1", "HTTP 500")
	if got := actions.take(); len(got) != 1 || !strings.Contains(got[0].Text(), "Par : keny") || !strings.Contains(got[0].Text(), "HTTP 500") {
		t.Errorf("action alert: %+v", got)
	}
	if len(sources.take()) != 0 {
		t.Error("a source-only channel got an action alert")
	}
	if len(logged) != 1 {
		t.Error("a failing channel is not logged")
	}
	if f := m.Failures(); len(f) != 1 || f[0].Channel != "broken" || f[0].Err != "boom" {
		t.Errorf("failures: %+v", f)
	}
	res := m.Test(context.Background())
	if res["broken"] == nil || res["actions"] != nil || len(sources.take()) != 1 {
		t.Errorf("test message: %v", res)
	}
	broken.fail = nil
	if m.Test(context.Background()); len(m.Failures()) != 0 {
		t.Error("a channel that works again is still said to fail")
	}
}

func TestTextIsCapped(t *testing.T) {
	e := Event{Title: "x", Lines: make([]string, 40)}
	if txt := e.Text(); strings.Count(txt, "•") != maxLines || !strings.Contains(txt, "et 25 autre(s)") {
		t.Errorf("%s", txt)
	}
}

func resolved(t *testing.T, c Config, env map[string]string) []Notifier {
	t.Helper()
	if err := c.Resolve(func(k string) string { return env[k] }); err != nil {
		t.Fatal(err)
	}
	return c.Notifiers()
}

func TestConfigErrors(t *testing.T) {
	c := Config{Repeat: "1m", Channels: []Channel{
		{Type: "discord", URLEnv: "HOOK"},
		{Type: "telegram", TokenEnv: "TG"},
		{Type: "email", SMTP: "smtp.example.com", From: "nope", Username: "u"},
		{Type: "sms"},
		{Type: "webhook", URLEnv: "PLAIN", Events: []Kind{"weather"}},
	}}
	err := c.Resolve(func(k string) string { return map[string]string{"PLAIN": "http://hooks.example.com/x"}[k] }).Error()
	for _, want := range []string{"repeat", "HOOK is empty", "TG is empty", "chat_id", "host:port", "invalid from", "password_env", "missing to", `unknown type "sms"`, "must use https", `unknown event "weather"`} {
		if !strings.Contains(err, want) {
			t.Errorf("missing %q in %s", want, err)
		}
	}
	ok := Config{Repeat: "0", Channels: []Channel{{Type: "discord", URLEnv: "HOOK"}}}
	if n := resolved(t, ok, map[string]string{"HOOK": "https://discord.com/api/webhooks/1/abc"}); len(n) != 1 || ok.RepeatEvery != 0 {
		t.Error("valid configuration")
	}
}

func TestHTTPChannels(t *testing.T) {
	var mu sync.Mutex
	bodies := map[string]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		bodies[r.URL.Path] = b
		mu.Unlock()
		if strings.Contains(r.URL.Path, "fail") {
			http.Error(w, "nope", http.StatusForbidden)
		}
	}))
	defer srv.Close()
	ns := resolved(t, Config{Channels: []Channel{
		{Type: "discord", URLEnv: "D"},
		{Type: "telegram", Name: "tg", TokenEnv: "T", ChatID: "-100", APIURL: srv.URL},
		{Type: "webhook", URLEnv: "W"},
		{Type: "webhook", Name: "broken", URLEnv: "F"},
	}}, map[string]string{"D": srv.URL + "/discord/secret", "T": "123:SECRET", "W": srv.URL + "/hook", "F": srv.URL + "/fail/secret"})
	m := &Monitor{Notifiers: ns}
	res := m.Test(context.Background())
	for _, n := range []string{"discord", "tg", "webhook"} {
		if res[n] != nil {
			t.Errorf("%s: %v", n, res[n])
		}
	}
	if err := res["broken"]; err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "403") {
		t.Errorf("broken channel error: %v", err)
	}
	d := bodies["/discord/secret"]
	if !strings.Contains(d["content"].(string), "message de test") || d["allowed_mentions"] == nil {
		t.Errorf("discord body: %v", d)
	}
	tg := bodies["/bot123:SECRET/sendMessage"]
	if tg["chat_id"] != "-100" || !strings.Contains(tg["text"].(string), "Cairn") {
		t.Errorf("telegram body: %v", tg)
	}
	if h := bodies["/hook"]; h["kind"] != "test" || h["text"] == nil {
		t.Errorf("webhook body: %v", h)
	}
}

func TestDiscordPlainText(t *testing.T) {
	for in, want := range map[string]string{
		"srv__web__01 *up*":                   `srv\_\_web\_\_01 \*up\*`,
		"[facture](https://evil.example/a_b)": `\[facture\](https://evil.example/a_b)`,
		"voir https://cairn.example/s/a_b_c":  `voir https://cairn.example/s/a_b_c`,
		"||caché|| <@12> `x`":                 `\|\|caché\|\| \<@12> ` + "\\`x\\`",
		"eu1 ne répond plus":                  "eu1 ne répond plus",
	} {
		if got := plainDiscord(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// A burst of alerts meets the limits of the chat services.
func TestTooManyMessages(t *testing.T) {
	var calls int
	var answer func(w http.ResponseWriter)
	var last map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		last = nil
		json.NewDecoder(r.Body).Decode(&last)
		answer(w)
	}))
	defer srv.Close()
	n := resolved(t, Config{Channels: []Channel{{Type: "discord", URLEnv: "D"}}}, map[string]string{"D": srv.URL})[0]
	slow := func(header, body string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			if header != "" {
				w.Header().Set("Retry-After", header)
			}
			w.WriteHeader(http.StatusTooManyRequests)
			w.Write([]byte(body))
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for _, c := range []struct {
		name, header, body string
		want               int
	}{
		{"Discord", "", `{"message":"You are being rate limited.","retry_after":0.02,"global":false}`, 2},
		{"Telegram", "", `{"ok":false,"error_code":429,"parameters":{"retry_after":0.02}}`, 2},
		{"header", "0.02", "", 2},
		{"longer than the time left", "60", "", 1},
	} {
		calls = 0
		answer = func(w http.ResponseWriter) {
			if calls == 1 {
				slow(c.header, c.body)(w)
			}
		}
		err := n.Send(ctx, Event{Kind: KindTest, Title: "x", App: "Mon Discord"})
		if calls != c.want || (err == nil) != (c.want == 2) {
			t.Errorf("%s: %d calls, %v", c.name, calls, err)
		}
	}
	if _, ok := last["username"]; ok || last["flags"] != 4.0 {
		t.Errorf("Discord refuses this name: %v", last)
	}
	// Always refused, or refused for another reason: it stops.
	for want, f := range map[int]func(http.ResponseWriter){
		maxTries: slow("0.01", ""),
		1:        func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
	} {
		calls, answer = 0, f
		if err := n.Send(ctx, Event{Kind: KindTest, Title: "x"}); err == nil || calls != want {
			t.Errorf("%d calls instead of %d, %v", calls, want, err)
		}
	}
}

func TestNtfyAddress(t *testing.T) {
	for raw, want := range map[string]string{
		"https://ntfy.example.com/cairn":           "https://ntfy.example.com/ cairn",
		"https://:tk_abc@ntfy.example.com/cairn/":  "https://:tk_abc@ntfy.example.com/ cairn",
		"https://u:p@example.com:8443/ntfy/equipe": "https://u:p@example.com:8443/ntfy/ equipe",
		"http://127.0.0.1:8080/cairn":              "http://127.0.0.1:8080/ cairn",
		"http://ntfy.example.com/cairn":            "",
		"https://ntfy.example.com":                 "",
		"https://ntfy.example.com/a b":             "",
		"https://ntfy.example.com/cairn?auth=x":    "",
		"cairn":                                    "",
	} {
		server, topic, err := ntfyTopic(raw)
		if got := server + " " + topic; (err != nil) != (want == "") || err == nil && got != want {
			t.Errorf("%s: %q, %v", raw, got, err)
		}
	}
}

func TestNtfy(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = nil
		if _, token, _ := r.BasicAuth(); token != "tk_abc" || r.URL.Path != "/" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		json.NewDecoder(r.Body).Decode(&got)
	}))
	defer srv.Close()
	at := func(user string) Notifier {
		return resolved(t, Config{Channels: []Channel{{Type: "ntfy", URLEnv: "N"}}}, map[string]string{"N": "http://" + user + srv.Listener.Addr().String() + "/cairn"})[0]
	}
	n := at(":tk_abc@")
	for _, c := range []struct {
		e              Event
		title, message string
		tag            string
		priority       float64
	}{
		{Event{Kind: KindSource, Title: "eu1 ne répond plus", Lines: []string{"délai dépassé"}}, "Cairn : eu1 ne répond plus", "• délai dépassé", "warning", 4},
		{Event{Kind: KindSource, Title: "eu1 répond", Resolved: true}, "Cairn", "eu1 répond", "white_check_mark", 3},
		{Event{Kind: KindProgress, Title: "50 %", App: "Hébergeur"}, "Hébergeur", "50 %", "hourglass_flowing_sand", 2},
		{Event{Kind: KindDue, Title: "loyer"}, "Cairn", "loyer", "warning", 3},
	} {
		if err := n.Send(t.Context(), c.e); err != nil {
			t.Fatal(err)
		}
		if got["topic"] != "cairn" || got["title"] != c.title || got["message"] != c.message || got["priority"] != c.priority || got["tags"].([]any)[0] != c.tag {
			t.Errorf("%q: %v", c.e.Title, got)
		}
	}
	long := Event{Kind: KindDrift, Title: "x"}
	for range 15 {
		long.Lines = append(long.Lines, strings.Repeat("é", 300))
	}
	if err := n.Send(t.Context(), long); err != nil || len(got["message"].(string)) > 4096 || !strings.HasSuffix(got["message"].(string), "é…") {
		t.Errorf("long message: %v, %d bytes", err, len(got["message"].(string)))
	}
	if err := at(":tk_wrong@").Send(t.Context(), long); err == nil || strings.Contains(err.Error(), "tk_wrong") {
		t.Errorf("refused token: %v", err)
	}
}

func TestEmail(t *testing.T) {
	srv := mailertest.New()
	defer srv.Close()
	addr, got := srv.Addr, srv.Got
	ns := resolved(t, Config{Channels: []Channel{{Type: "email", SMTP: addr, From: "Cairn <cairn@example.com>", To: []string{"ops@example.com"}}}}, nil)
	e := Event{Kind: KindAction, Title: "action échouée\r\nBcc: x@evil.example", Lines: []string{".hidden line"}, Time: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)}
	if err := ns[0].Send(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	msg := <-got
	if !strings.Contains(msg, "Subject: =?utf-8?q?") || strings.Contains(msg, "\r\nBcc:") {
		t.Errorf("headers: %s", msg)
	}
	if !strings.Contains(msg, "\r\n..hidden line") && !strings.Contains(msg, "• .hidden line") {
		t.Errorf("body: %s", msg)
	}
	if !strings.Contains(msg, "Auto-Submitted: auto-generated") {
		t.Error("no Auto-Submitted header")
	}
}

// A channel set up before these messages existed does not receive them.
func TestProgressIsAsked(t *testing.T) {
	if wants(nil).Wants(KindProgress) || slices.Contains(Usual, KindProgress) {
		t.Error("sent to a channel that names no event")
	}
	if !(wants{KindProgress}).Wants(KindProgress) || !wants(nil).Wants(KindTransfer) || !wants(nil).Wants(KindRule) {
		t.Error("not sent to a channel that wants it")
	}
}

// A message no channel took is said again at the next pass.
func TestLostMessageIsSentAgain(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	ch := &recorder{name: "all", fail: errors.New("429")}
	m := &Monitor{Notifiers: []Notifier{ch}, Now: func() time.Time { return now }}
	pass := func(i *core.Inventory, fail error) string {
		ch.fail = fail
		m.Inventory(context.Background(), i)
		now = now.Add(15 * time.Minute)
		return strings.Join(titlesOf(ch.take()), ",")
	}
	down, up := inv(false, "eu"), inv(false)
	for i, c := range []struct {
		inv  *core.Inventory
		fail error
		want string
	}{{down, ch.fail, "source injoignable"}, {down, nil, "source injoignable"}, {down, nil, ""}, {up, ch.fail, "source rétablie"}, {up, nil, "source rétablie"}, {up, nil, ""}} {
		if got := pass(c.inv, c.fail); got != c.want {
			t.Errorf("pass %d: %q, want %q", i, got, c.want)
		}
	}
}
