package alert

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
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
	res := m.Test(context.Background())
	if res["broken"] == nil || res["actions"] != nil || len(sources.take()) != 1 {
		t.Errorf("test message: %v", res)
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

// fakeSMTP accepts one message on localhost, without TLS.
func fakeSMTP(t *testing.T) (addr string, got chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	got = make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		rd := bufio.NewReader(c)
		say := func(s string) { io.WriteString(c, s+"\r\n") }
		say("220 test")
		var data strings.Builder
		inData := false
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					got <- data.String()
					say("250 ok")
					continue
				}
				data.WriteString(line)
				continue
			}
			switch cmd := strings.ToUpper(strings.Fields(line)[0]); cmd {
			case "EHLO", "HELO":
				say("250 test")
			case "DATA":
				inData = true
				say("354 go")
			case "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	return l.Addr().String(), got
}

func TestEmail(t *testing.T) {
	addr, got := fakeSMTP(t)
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

func TestEmailRefusesCleartextToRemoteServer(t *testing.T) {
	// Only a server on this machine may go without STARTTLS; this one is
	// reached by name, so the check is on the host given in the config.
	addr, _ := fakeSMTP(t)
	_, port, _ := net.SplitHostPort(addr)
	m := &Email{name: "m", addr: net.JoinHostPort("127.0.0.1", port), from: "a@example.com", to: []string{"b@example.com"}}
	if !isLocal("127.0.0.1") || isLocal("smtp.example.com") {
		t.Fatal("isLocal")
	}
	if err := m.Send(context.Background(), Event{Title: "x", Time: time.Now()}); err != nil {
		t.Errorf("local server without TLS: %v", err)
	}
}
