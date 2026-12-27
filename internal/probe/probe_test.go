package probe

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/status"
)

func TestClean(t *testing.T) {
	for _, c := range []Check{
		{Kind: KindHTTP, Target: "https://panel.example.org/login?x=1", Status: 200},
		{Kind: KindHTTP, Target: "http://192.0.2.1:8080"},
		{Kind: KindTCP, Target: "game.example.org:25565"},
		{Kind: KindTCP, Target: "[2001:db8::1]:22"},
		{Kind: KindDNS, Target: "_dmarc.example.org", Record: "TXT", Resolver: "2001:db8::53"},
	} {
		c.Name = "x"
		if err := c.Clean(); err != nil {
			t.Errorf("%+v: %v", c, err)
		}
	}
	for want, c := range map[error]Check{
		ErrURL:      {Kind: KindHTTP, Target: "https://user:pw@example.org"},
		ErrHostPort: {Kind: KindTCP, Target: "2001:db8::1:22"},
		ErrDNSName:  {Kind: KindDNS, Target: "a b"},
		ErrKind:     {Kind: "ping", Target: "example.org"},
		ErrStatus:   {Kind: KindHTTP, Target: "https://example.org", Status: -1},
		ErrResolver: {Kind: KindDNS, Target: "example.org", Resolver: "dns.example.org"},
		ErrSlow:     {Kind: KindTCP, Target: "example.org:1", SlowMS: MaxSlow + 1},
	} {
		c.Name = "x"
		if err := c.Clean(); err != want {
			t.Errorf("%+v: %v", c, err)
		}
	}
	for _, bad := range []string{"file:///etc/passwd", "ftp://example.org", "example.org", "https://"} {
		c := Check{Name: "x", Kind: KindHTTP, Target: bad}
		if c.Clean() != ErrURL {
			t.Errorf("%s accepted", bad)
		}
	}
	c := Check{Name: "x", Kind: KindTCP, Target: "example.org:22", Status: 200, Record: "A"}
	if c.Clean() != nil || c.Status != 0 || c.Record != "" {
		t.Errorf("fields of another kind kept: %+v", c)
	}
}

func TestNet(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("Welcome home")) })
	mux.HandleFunc("/broken", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok", 302) })
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", 302) })
	mux.HandleFunc("/meta", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest", 302)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	secure := httptest.NewTLSServer(mux) // its certificate is signed by nobody
	defer secure.Close()
	secure.Config.ErrorLog = nil
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	nobody := closed.Addr().String()
	closed.Close()

	n := &Net{}
	for name, x := range map[string]struct {
		c      Check
		reason string
	}{
		"page":          {Check{Kind: KindHTTP, Target: srv.URL + "/ok"}, ""},
		"text":          {Check{Kind: KindHTTP, Target: srv.URL + "/ok", Contains: "home"}, ""},
		"missing text":  {Check{Kind: KindHTTP, Target: srv.URL + "/ok", Contains: "work"}, ReasonContent},
		"redirect":      {Check{Kind: KindHTTP, Target: srv.URL + "/moved"}, ""},
		"redirect code": {Check{Kind: KindHTTP, Target: srv.URL + "/moved", Status: 302}, ""},
		"loop":          {Check{Kind: KindHTTP, Target: srv.URL + "/loop"}, ReasonRedirect},
		"to metadata":   {Check{Kind: KindHTTP, Target: srv.URL + "/meta"}, ReasonAddress},
		"broken":        {Check{Kind: KindHTTP, Target: srv.URL + "/broken"}, ReasonStatus},
		"broken wanted": {Check{Kind: KindHTTP, Target: srv.URL + "/broken", Status: 503}, ""},
		"certificate":   {Check{Kind: KindHTTP, Target: secure.URL + "/ok"}, ReasonTLS},
		"not TLS":       {Check{Kind: KindHTTP, Target: strings.Replace(srv.URL, "http:", "https:", 1)}, ReasonTLS},
		"port":          {Check{Kind: KindTCP, Target: strings.TrimPrefix(srv.URL, "http://")}, ""},
		"closed port":   {Check{Kind: KindTCP, Target: nobody}, ReasonRefused},
	} {
		if r := n.Probe(t.Context(), x.c); r.Reason != x.reason || r.OK != (x.reason == "") || r.Took <= 0 {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if n := (&Net{Witnesses: []string{nobody}}); n.Online(t.Context()) {
		t.Error("online without a witness")
	}
	if n := (&Net{Witnesses: []string{nobody, strings.TrimPrefix(srv.URL, "http://")}}); !n.Online(t.Context()) {
		t.Error("one witness is enough")
	}
	for c, want := range map[Check]bool{
		{Kind: KindTCP, Target: "192.168.1.10:22"}:                   false,
		{Kind: KindHTTP, Target: "http://127.0.0.1"}:                 false,
		{Kind: KindTCP, Target: "1.1.1.1:443"}:                       true,
		{Kind: KindDNS, Target: "example.org", Resolver: "10.0.0.1"}: false,
		{Kind: KindDNS, Target: "example.org", Record: "A"}:          true,
	} {
		if n.Outside(t.Context(), c) != want {
			t.Errorf("%+v: outside is not %v", c, want)
		}
	}
}

// A server that knows one name, asked for real.
func TestDNS(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	_, port, _ := net.SplitHostPort(pc.LocalAddr().String())
	defer func(p string) { dnsPort = p }(dnsPort)
	dnsPort = port
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			q := buf[:n]
			end := 12 + bytes.IndexByte(q[12:], 0) + 5 // name, type, class
			known := bytes.Contains(q[12:end], []byte("known"))
			out := append([]byte{q[0], q[1], 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0}, q[12:end]...)
			if known {
				out[7] = 1
				out = append(out, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 7)
			} else {
				out[3] |= 3 // no such name
			}
			_, _ = pc.WriteTo(out, from)
		}
	}()
	n := &Net{}
	for _, x := range []struct{ name, answer, reason string }{
		{"known.example.org", "", ""}, {"known.example.org", "192.0.2.7", ""}, {"known.example.org", "192.0.2.8", ReasonAnswer}, {"other.example.org", "", ReasonDNS},
	} {
		if r := n.Probe(t.Context(), Check{Kind: KindDNS, Target: x.name, Record: "A", Answer: x.answer, Resolver: "127.0.0.1"}); r.Reason != x.reason {
			t.Errorf("%+v: %+v", x, r)
		}
	}
}

func TestAnswered(t *testing.T) {
	for _, x := range []struct {
		record, want string
		got          []string
		ok           bool
	}{
		{"A", "192.0.2.1", []string{"192.0.2.9", "192.0.2.1"}, true},
		{"A", "192.0.2.1", []string{"192.0.2.10"}, false},
		{"AAAA", "2001:DB8:0::1", []string{"2001:db8::1"}, true},
		{"MX", "Mail.example.org", []string{"mail.example.org."}, true},
		{"TXT", "v=spf1 -all", []string{"v=spf1 -all"}, true},
		{"TXT", "V=spf1 -all", []string{"v=spf1 -all"}, false},
	} {
		if got := answered(Check{Record: x.record, Answer: x.want}, x.got); got != x.ok {
			t.Errorf("%+v", x)
		}
	}
}

type fake struct {
	readings map[string]Reading
	online   bool
	asked    int
}

func (f *fake) Probe(_ context.Context, c Check) Reading { return f.readings[c.ID] }
func (f *fake) Online(context.Context) bool              { f.asked++; return f.online }
func (f *fake) Outside(_ context.Context, c Check) bool  { return c.ID != "lan" }

func TestRounds(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	up, down := Reading{OK: true, Took: 80 * time.Millisecond}, Reading{Reason: ReasonTimeout}
	checks := []Check{{ID: "site", SlowMS: 100}, {ID: "game"}, {ID: "lan"}}
	f := &fake{online: true, readings: map[string]Reading{"site": up, "game": up, "lan": up}}
	r := &Runner{Prober: f, Now: func() time.Time { return now }, Checks: func() []Check { return checks }}
	round := func(want ...status.State) {
		t.Helper()
		now = now.Add(time.Minute)
		r.Round(t.Context())
		got := r.Results()
		for i, c := range checks {
			if got[c.ID].State != want[i] {
				t.Errorf("%s: %+v, not %s", c.ID, got[c.ID], want[i])
			}
		}
	}
	const O, D, S, U = status.Operational, status.Down, status.Degraded, status.Unknown
	round(O, O, O)
	f.readings["game"] = down
	round(O, O, O) // to be confirmed
	round(O, D, O)
	since := r.Results()["game"].Since
	f.readings["site"] = Reading{OK: true, Took: time.Second}
	round(S, D, O)
	if r.Results()["game"].Since != since {
		t.Error("the start of the outage moved")
	}
	if f.asked != 0 {
		t.Error("a witness was asked for nothing")
	}
	// Everything outside is silent: the witness tells who is cut.
	f.readings["site"] = down
	round(S, D, O)
	round(D, D, O)
	f.online = false
	round(U, U, O)
	f.readings["site"], f.readings["game"] = up, up
	round(O, O, O)

	checks[1].Target = "elsewhere"
	if _, ok := r.Results()["game"]; ok {
		t.Error("the result of the former address is shown")
	}
	now = now.Add(time.Hour)
	if len(r.Results()) != 0 {
		t.Error("old results speak for the present")
	}
}
