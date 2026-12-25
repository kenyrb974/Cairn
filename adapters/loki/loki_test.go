package loki

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/logs"
)

var (
	to   = time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)
	from = to.Add(-time.Hour)
)

func open(t *testing.T, o Options, h http.HandlerFunc) *Adapter {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s sent to Loki", r.Method)
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	o.Name, o.URL = "loki", srv.URL
	a, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	a.http.Backoff = time.Millisecond
	return a
}

func file(t *testing.T, name string) string {
	b, err := os.ReadFile("../../testdata/loki/v3/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSearch(t *testing.T) {
	var query string
	a := open(t, Options{User: "cairn", Token: "pw", Tenant: "t1"}, func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "cairn" || p != "pw" || r.Header.Get("X-Scope-OrgID") != "t1" {
			t.Error("sign-in not sent")
		}
		switch r.URL.Path {
		case "/loki/api/v1/labels":
			io.WriteString(w, file(t, "labels.json"))
		case "/loki/api/v1/query_range":
			q := r.URL.Query()
			query = q.Get("query")
			if q.Get("limit") != "7" || q.Get("direction") != "backward" || q.Get("start") != "1798081200000000000" || q.Get("end") != "1798084800000000000" {
				t.Errorf("parameters: %v", q)
			}
			io.WriteString(w, file(t, "query_range.json"))
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	})
	lines, err := a.Search(t.Context(), logs.Query{Machine: `we"b1`, Service: "nginx.service", Terms: []string{`a.b"c`, "é`"}, Level: logs.Errors, From: from, To: to, Limit: 7})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(query, `{host="we\"b1", unit="nginx.service"} |~ "(?i)a\\.b\"c" |~ "(?i)é`+"`"+`" |~ "`) {
		t.Errorf("query: %s", query)
	}
	if len(lines) < 3 || lines[0].Machine == "" || lines[0].Service == "" || lines[0].Text == "" {
		t.Fatalf("%+v", lines)
	}
	if !slices.IsSortedFunc(lines, func(x, y logs.Line) int { return y.At.Compare(x.At) }) {
		t.Error("streams are not merged by time")
	}
}

func TestPlaces(t *testing.T) {
	a := open(t, Options{HostLabel: "vm"}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/loki/api/v1/labels":
			io.WriteString(w, file(t, "labels.json"))
		case "/loki/api/v1/label/vm/values":
			io.WriteString(w, `{"status":"success","data":["web1","web2"]}`)
		case "/loki/api/v1/label/unit/values":
			if r.URL.Query().Get("query") != `{vm="web1"}` {
				t.Errorf("services of every machine: %v", r.URL.Query())
			}
			io.WriteString(w, `{"status":"success","data":["ssh.service"]}`)
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	})
	p, err := a.Places(t.Context(), "web1", from, to)
	if err != nil || !slices.Equal(p.Machines, []string{"web1", "web2"}) || !slices.Equal(p.Services, []string{"ssh.service"}) {
		t.Errorf("%+v %v", p, err)
	}
}

func TestErrors(t *testing.T) {
	q := logs.Query{Terms: []string{"alice-private"}, From: from, To: to, Limit: 5}
	for _, c := range []struct {
		code int
		body string
		is   error
	}{
		{400, "max_query_length alice-private", logs.ErrRefused}, {401, "", nil}, {403, "", nil}, {503, "", nil}, {200, "not json", nil}, {200, `{"data":{"resultType":"matrix"}}`, nil},
	} {
		calls := 0
		a := open(t, Options{HostLabel: "host", ServiceLabel: "unit"}, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(c.code)
			io.WriteString(w, c.body)
		})
		_, err := a.Search(t.Context(), q)
		if err == nil || c.is != nil && !errors.Is(err, c.is) {
			t.Errorf("%d: %v", c.code, err)
		}
		if want := map[bool]int{true: 2, false: 1}[c.code >= 500]; calls != want {
			t.Errorf("%d: %d calls", c.code, calls)
		}
		var st *httpx.StatusError
		if c.code >= 400 && (!errors.As(err, &st) || strings.Contains(st.URL, "query=")) {
			t.Errorf("%d: %v", c.code, err)
		}
	}
	// Unreachable: what was searched stays out of the message.
	a, _ := New(Options{Name: "l", URL: "http://127.0.0.1:1", HostLabel: "h", ServiceLabel: "s"})
	a.http.MaxRetries = 0
	if _, err := a.Search(t.Context(), q); err == nil || strings.Contains(err.Error(), "alice") {
		t.Errorf("%v", err)
	}
	// Nothing stored, or a filter that cannot apply.
	a = open(t, Options{}, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"status":"success"}`) })
	if _, err := a.Search(t.Context(), q); !errors.Is(err, logs.ErrNoLabels) {
		t.Errorf("empty: %v", err)
	}
	if p, err := a.Collect(t.Context()); err != nil || len(p.Warnings) != 1 {
		t.Errorf("empty collect: %v %v", p, err)
	}
	a = open(t, Options{}, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"status":"success","data":["job"]}`)
	})
	q.Machine = "web1"
	if _, err := a.Search(t.Context(), q); !errors.Is(err, logs.ErrNoLabels) {
		t.Errorf("machine filter dropped: %v", err)
	}
}
