package web

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/adapters/loki"
	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/logs"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

// withLogs adds a log source to an operator.
type withLogs struct {
	Operator
	src any
}

func (o withLogs) Adapter(name string) (any, bool) {
	if name == "journaux" {
		return o.src, true
	}
	return o.Operator.Adapter(name)
}

func logsBrowser(t *testing.T, h http.HandlerFunc) (*Server, *memory.Store, *browser) {
	t.Helper()
	s, st, b := settingsBrowser(t)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	a, err := loki.New(loki.Options{Name: "journaux", URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	s.Operator = withLogs{s.Operator, a}
	s.Settings.File.Sources = append(s.Settings.File.Sources, config.Source{Name: "journaux", Type: "loki", URL: srv.URL})
	if err := s.Settings.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s, st, b
}

// fakeLoki holds count lines of web1, one per second before now.
func fakeLoki(now time.Time, count int, queries *[]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := any([]string{"host", "unit"})
		q := r.URL.Query()
		switch {
		case strings.HasSuffix(r.URL.Path, "/host/values"):
			data = []string{"web1", "node2"}
		case strings.HasSuffix(r.URL.Path, "/unit/values"):
			data = []string{"nginx.service"}
		case strings.HasSuffix(r.URL.Path, "/query_range"):
			*queries = append(*queries, q.Get("query"))
			start, _ := strconv.ParseInt(q.Get("start"), 10, 64)
			end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
			limit, _ := strconv.Atoi(q.Get("limit"))
			values := [][]string{}
			for i := 1; i <= count && len(values) < limit; i++ {
				if at := now.Add(-time.Duration(i) * time.Second).UnixNano(); at >= start && at < end {
					values = append(values, []string{fmt.Sprint(at), fmt.Sprintf("line-%d Timeout <b> for alice@example.com from 203.0.113.9 password=hunter2", i)})
				}
			}
			data = map[string]any{"resultType": "streams", "result": []any{map[string]any{"stream": map[string]string{"host": "web1", "unit": "nginx.service"}, "values": values}}}
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": data})
	}
}

func logEvents(t *testing.T, st *memory.Store) []store.AuditEvent {
	ev, err := st.ListAudit(t.Context(), store.AuditFilter{Target: "source:journaux"})
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestLogsSearch(t *testing.T) {
	var queries []string
	var s *Server
	s, st, b := logsBrowser(t, func(w http.ResponseWriter, r *http.Request) { fakeLoki(s.Now(), 250, &queries)(w, r) })

	// Opening the page searches nothing.
	res, body := b.get(logsPath)
	if res.StatusCode != 200 || !strings.Contains(body, `value="node2"`) || strings.Contains(body, "line-") || len(queries) != 0 || len(logEvents(t, st)) != 0 {
		t.Fatalf("form: %d, %d queries", res.StatusCode, len(queries))
	}
	page := logsPath + "?periode=1h&machine=web1&service=nginx.service&q=" + url.QueryEscape("timeout alice-secret-word")
	_, body = b.get(page)
	if !strings.Contains(body, "line-1 ") || !strings.Contains(body, "line-200 ") || strings.Contains(body, "line-201 ") {
		t.Fatal("first page")
	}
	if want := `{host="web1", unit="nginx.service"} |~ "(?i)timeout" |~ "(?i)alice-secret-word"`; queries[0] != want {
		t.Errorf("query %s", queries[0])
	}
	if strings.Contains(body, "hunter2") || strings.Contains(body, "alice@example.com") || strings.Contains(body, "203.0.113.9") || strings.Contains(body, "Timeout <b>") {
		t.Error("a secret, personal data or raw HTML shows")
	}
	if !strings.Contains(body, "<mark>Timeout</mark>") {
		t.Error("the searched word is not marked")
	}
	next := regexp.MustCompile(`href="([^"]+)" rel="next"`).FindStringSubmatch(body)
	if next == nil {
		t.Fatal("no older lines")
	}
	_, body = b.get(html.UnescapeString(next[1]))
	if strings.Contains(body, "line-200 ") || !strings.Contains(body, "line-201 ") || !strings.Contains(body, "line-250 ") || strings.Contains(body, `rel="next"`) {
		t.Error("second page")
	}
	around := regexp.MustCompile(`href="(/infra/logs\?[^"]+)" title=`).FindStringSubmatch(body)
	if around == nil {
		t.Fatal("no link around a line")
	}
	if _, body = b.get(html.UnescapeString(around[1])); !strings.Contains(body, "line-201 ") || strings.Contains(body, "line-1 ") {
		t.Error("around a line")
	}

	_, body = b.get(page + "&perso=1")
	if !strings.Contains(body, "alice@example.com") || !strings.Contains(body, "203.0.113.9") || strings.Contains(body, "hunter2") {
		t.Error("personal data asked for")
	}
	ev := logEvents(t, st)
	if len(ev) != 4 {
		t.Fatalf("%d searches in the audit log", len(ev))
	}
	personal := 0
	for _, e := range ev {
		if e.Actor != "keny" || e.Action != "logs.search" || strings.Contains(e.Detail, "alice") || !strings.Contains(e.Detail, "web1") {
			t.Errorf("%+v", e)
		}
		if strings.Contains(e.Detail, "données personnelles") {
			personal++
		}
	}
	if personal != 1 {
		t.Errorf("%d searches with personal data", personal)
	}
}

func TestLogsRefusals(t *testing.T) {
	var queries []string
	var s *Server
	code := 200
	s, st, b := logsBrowser(t, func(w http.ResponseWriter, r *http.Request) {
		if code != 200 {
			http.Error(w, "private banner", code)
			return
		}
		fakeLoki(s.Now(), 5, &queries)(w, r)
	})
	for q, want := range map[string]string{
		"periode=dates":         "date et l&#39;heure de début",
		"periode=dates&debut=x": "date et l&#39;heure de début",
		"periode=dates&debut=2026-12-13T10:00&fin=2026-12-13T09:00": "après le début",
		"periode=dates&debut=2026-01-01T10:00&fin=2026-12-13T09:00": "30 jours au plus",
		"periode=1h&q=" + strings.Repeat("a", 201):                  "trop long",
	} {
		if res, body := b.get(logsPath + "?" + q); res.StatusCode != 200 || !strings.Contains(body, want) || len(queries) != 0 {
			t.Errorf("%s: %d, %q missing, %d queries", q, res.StatusCode, want, len(queries))
		}
	}
	// Odd paging values never widen the period.
	b.get(logsPath + "?periode=1h&avant=9000000000000000000&depuis=1&vues=-5")
	if len(queries) != 1 {
		t.Error("odd paging")
	}
	for c, want := range map[int]string{400: "Loki refuse", 401: "refuse la connexion", 500: "erreur interne"} {
		code = c
		if _, body := b.get(logsPath + "?periode=1h&niveau=error"); !strings.Contains(body, want) || strings.Contains(body, "private banner") {
			t.Errorf("%d: %q missing", c, want)
		}
	}
	code = 200
	n := len(logEvents(t, st))
	s.logLimiter = newLimiter(0, 1)
	b.get(logsPath + "?periode=1h")
	if _, body := b.get(logsPath + "?periode=1h"); !strings.Contains(body, "Trop de recherches") || strings.Contains(body, "line-1 ") {
		t.Error("not limited")
	}
	if len(logEvents(t, st)) != n+1 {
		t.Error("a refused search is in the audit log")
	}
	s.logLimiter = newLimiter(100, 100)
	s.Store = noAudit{st}
	if _, body := b.get(logsPath + "?periode=1h"); !strings.Contains(body, "doit y être notée") || strings.Contains(body, "line-1 ") {
		t.Error("shown without being written down")
	}
}

type noAudit struct{ *memory.Store }

func (noAudit) AppendAudit(context.Context, store.AuditEvent) error { return fmt.Errorf("down") }

// Without accounts nobody can be named: the page reads nothing.
func TestLogsNeedAnAccount(t *testing.T) {
	s, _ := demoServer(t)
	if res, body := get(t, handler(t, s), logsPath+"?periode=1h"); res.StatusCode != 200 || !strings.Contains(body, "demandent un compte") {
		t.Errorf("%d", res.StatusCode)
	}
}

func TestConnectLoki(t *testing.T) {
	s, _, b := settingsBrowser(t)
	s.Settings.Build = func(c config.Source) (core.Collector, error) {
		return loki.New(loki.Options{Name: c.Name, URL: c.URL, User: c.Identifier, Token: c.Token})
	}
	password := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, p, _ := r.BasicAuth(); p != password {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, `{"status":"success","data":["host"]}`)
	}))
	defer srv.Close()
	form := func(kv ...string) url.Values {
		v := url.Values{"type": {"loki"}, "name": {"journaux"}, "url": {srv.URL}, "version": {"0"}}
		if x, ok := s.Settings.State().Source("journaux"); ok {
			v.Set("version", strconv.Itoa(x.Meta.Version))
		}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	add, edit := sourcesPath+"/nouveau", sourcesPath+"/journaux"
	// On the machine of Cairn, no password.
	if res, body := b.post(add+"?type=loki", add, form("host_label", "vm")); res.StatusCode != 303 {
		t.Fatalf("save: %d %s", res.StatusCode, body)
	}
	src, _ := s.Settings.State().Source("journaux")
	if src.Err != nil || src.Token != "" || src.HostLabel != "vm" || src.Meta.Sealed != "" {
		t.Fatalf("%+v", src)
	}
	if len(s.logSources()) != 1 {
		t.Error("not offered on the logs page")
	}
	password = "pw-very-secret"
	if res, _ := b.post(edit, edit, form("identifier", "cairn")); res.StatusCode != 422 {
		t.Errorf("user without password: %d", res.StatusCode)
	}
	if res, _ := b.post(edit, edit, form("identifier", "cairn", "token", password)); res.StatusCode != 303 {
		t.Errorf("password: %d", res.StatusCode)
	}
	if res, _ := b.post(edit, edit, form()); res.StatusCode != 303 {
		t.Errorf("password kept: %d", res.StatusCode)
	}
	if src, _ = s.Settings.State().Source("journaux"); src.Identifier != "cairn" || src.Token != password || src.Err != nil {
		t.Errorf("stored sign-in lost: %v", src.Err)
	}
	if _, body := b.get(edit); strings.Contains(body, password) {
		t.Error("the page shows the password")
	}
	if res, body := b.post(edit, edit, form("url", "https://evil.example.com")); res.StatusCode != 422 || !strings.Contains(body, "retape") {
		t.Errorf("password sent elsewhere: %d", res.StatusCode)
	}
	if res, _ := b.post(edit, edit, form("host_label", "a b", "token", password)); res.StatusCode != 422 {
		t.Errorf("bad label: %d", res.StatusCode)
	}
}

// demoLogs are made-up lines for the demo console.
type demoLogs struct{ now func() time.Time }

var demoLogLines = []logs.Line{
	{Machine: "web1", Service: "nginx.service", Text: "[error] 812#812: *4411 upstream timed out (110: Connection timed out) while reading response header from upstream, client: 203.0.113.9, server: shop.example.net"},
	{Machine: "eu1", Service: "wings.service", Text: "ERROR: [Dec 24 03:12:09] failed to pull image: context deadline exceeded error=timeout"},
	{Machine: "web1", Service: "php8.3-fpm.service", Text: "PHP Fatal error: Uncaught PDOException: connect mysql://shop:demo-password@10.0.0.4/shop: Connection timed out\nStack trace:\n#0 /srv/shop/db.php(12): PDO->__construct()\n#1 {main}"},
	{Machine: "web1", Service: "ssh.service", Text: "Failed password for invalid user admin from 198.51.100.7 port 51022 ssh2"},
	{Machine: "eu1", Service: "docker.service", Text: "warning: low disk space on /var/lib/docker (91% used)"},
	{Machine: "web1", Service: "nginx.service", Text: `203.0.113.9 - alice@example.net "GET /panier HTTP/2.0" 200 5120`},
	{Machine: "eu1", Service: "wings.service", Text: "INFO: [Dec 24 03:11:40] server marked as running server=1a7ce997-259b-452e-8b4e-cecc464142ca"},
	{Machine: "web1", Service: "systemd", Text: "Started session 42 of user root."},
}

func (d demoLogs) Places(_ context.Context, machine string, _, _ time.Time) (logs.Places, error) {
	p := logs.Places{Machines: []string{"eu1", "web1"}}
	seen := map[string]bool{}
	for _, l := range demoLogLines {
		if (machine == "" || l.Machine == machine) && !seen[l.Service] {
			seen[l.Service] = true
			p.Services = append(p.Services, l.Service)
		}
	}
	return p, nil
}

func (d demoLogs) Search(_ context.Context, q logs.Query) ([]logs.Line, error) {
	var out []logs.Line
	at := d.now().Truncate(time.Second)
	for i := 0; len(out) < q.Limit && at.After(q.From); i++ {
		l := demoLogLines[i%len(demoLogLines)]
		at = at.Add(-time.Duration(11+i%5*17) * time.Second)
		low := strings.ToLower(l.Text)
		ok := at.Before(q.To) && at.After(q.From) && (q.Machine == "" || q.Machine == l.Machine) && (q.Service == "" || q.Service == l.Service)
		for _, w := range q.Terms {
			ok = ok && strings.Contains(low, strings.ToLower(w))
		}
		if words := logs.LevelWords(q.Level); words != nil {
			ok = ok && regexp.MustCompile(strings.Join(words, "|")).MatchString(low)
		}
		if l.At = at; ok {
			out = append(out, l)
		}
	}
	return out, nil
}
