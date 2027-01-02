package expiry

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
)

var t0 = time.Date(2026, 12, 24, 7, 30, 0, 0, time.UTC)

const day = 24 * time.Hour

// --- registries ---------------------------------------------------------------

// fakeRegistry is IANA's list and a registry for .test and .co.test.
func fakeRegistry(t *testing.T) (*Net, func() []string) {
	var mu sync.Mutex
	var asked []string
	mux := http.NewServeMux()
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/dns.json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"version":"1.0","services":[[["test"],["http://plain.invalid/","%s/rdap"]],[["co.test"],["%s/co/"]],[["old"],["http://plain.invalid/"]]]}`, srv.URL, srv.URL)
	})
	answers := map[string]string{
		"good.test":     `{"ldhName":"GOOD.TEST","status":["active"],"events":[{"eventAction":"registration","eventDate":"2020-01-01T00:00:00Z"},{"eventAction":"expiration","eventDate":"2027-01-10T12:00:00+02:00"}]}`,
		"nodate.test":   `{"ldhName":"nodate.test","events":[{"eventAction":"registration","eventDate":"2020-01-01T00:00:00Z"}]}`,
		"lost.test":     `{"ldhName":"lost.test","status":["redemption period","auto renew period"],"events":[{"eventAction":"expiration","eventDate":"2027-12-01T00:00:00Z"}]}`,
		"extended.test": `{"ldhName":"extended.test","status":["auto renew period"],"events":[{"eventAction":"expiration","eventDate":"2027-12-01T00:00:00Z"}]}`,
		"other.test":    `{"ldhName":"good.test","events":[{"eventAction":"expiration","eventDate":"2027-12-01T00:00:00Z"}]}`,
		"bad.test":      `{"ldhName":"bad.test","events":[{"eventAction":"expiration","eventDate":"demain"}]}`,
		"html.test":     `<html>`,
	}
	mux.HandleFunc("/rdap/domain/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		mu.Lock()
		asked = append(asked, name)
		mu.Unlock()
		switch name {
		case "busy.test":
			w.Header().Set("Retry-After", "600")
			w.WriteHeader(http.StatusTooManyRequests)
		case "away.test":
			http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusFound)
		case "refused.test":
			w.WriteHeader(http.StatusForbidden)
		case "down.test":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			if a, ok := answers[name]; ok {
				fmt.Fprint(w, a)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}
	})
	mux.HandleFunc("/co/domain/{name}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"ldhName":%q,"events":[{"eventAction":"expiration","eventDate":"2028-02-03T00:00:00Z"}]}`, r.PathValue("name"))
	})
	c := srv.Client()
	c.CheckRedirect = httpsRedirects
	return &Net{List: srv.URL + "/dns.json", Client: c, Pause: -1, Now: func() time.Time { return t0 }}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
}

func TestDomainDates(t *testing.T) {
	n, _ := fakeRegistry(t)
	ctx := context.Background()
	for name, want := range map[string]struct{ date, flag, reason string }{
		"good.test":     {date: "2027-01-10T10:00:00Z"},
		"shop.co.test":  {date: "2028-02-03T00:00:00Z"}, // the longest ending wins
		"lost.test":     {date: "2027-12-01T00:00:00Z", flag: FlagLost},
		"extended.test": {date: "2027-12-01T00:00:00Z", flag: FlagAutoRenew},
		"nodate.test":   {reason: ReasonNoDate},
		"bad.test":      {reason: ReasonNoDate},
		"other.test":    {reason: ReasonRegistry},
		"html.test":     {reason: ReasonRegistry},
		"down.test":     {reason: ReasonRegistry},
		"refused.test":  {reason: ReasonRefused},
		"away.test":     {reason: ReasonRegistry}, // redirected outside HTTPS
		"absent.test":   {reason: ReasonNotFound},
		"name.unlisted": {reason: ReasonNoRegistry},
		"name.old":      {reason: ReasonNoRegistry}, // only in plain HTTP
		"forêt.test":    {reason: ReasonIDN},
		"a/../b.test":   {reason: ReasonIDN},
	} {
		r, err := n.Domain(ctx, name)
		if want.reason != "" {
			if err == nil || reasonOf(err) != want.reason || !r.Expires.IsZero() {
				t.Errorf("%s: %+v, %v, want %s", name, r, err, want.reason)
			}
			continue
		}
		if err != nil || r.Expires.Format(time.RFC3339) != want.date || r.Flag != want.flag {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
	}
}

// Registries that IANA does not name are known, until it names them.
func TestUnlistedRegistries(t *testing.T) {
	n, _ := fakeRegistry(t)
	old := unlisted
	t.Cleanup(func() { unlisted = old })
	unlisted = map[string]string{"extra": strings.TrimSuffix(n.List, "dns.json") + "co/", "test": "https://127.0.0.1:1/"}
	for name, want := range map[string]string{"shop.extra": "2028-02-03", "good.test": "2027-01-10"} {
		if r, err := n.Domain(context.Background(), name); err != nil || r.Expires.Format("2006-01-02") != want {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
	}
	for ending, base := range old {
		if !strings.HasPrefix(base, "https://") || !strings.HasSuffix(base, "/") {
			t.Errorf("%s: %s", ending, base)
		}
	}
}

func TestRegistryAsksToWait(t *testing.T) {
	n, asked := fakeRegistry(t)
	now := t0
	n.Now = func() time.Time { return now }
	ctx := context.Background()
	for _, name := range []string{"busy.test", "good.test"} {
		if _, err := n.Domain(ctx, name); reasonOf(err) != ReasonLimited {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := asked(); len(got) != 1 {
		t.Errorf("asked again although told to wait: %v", got)
	}
	if _, err := n.Domain(ctx, "x.co.test"); err != nil {
		t.Errorf("another registry is blocked too: %v", err)
	}
	now = now.Add(11 * time.Minute)
	if _, err := n.Domain(ctx, "good.test"); err != nil {
		t.Errorf("still blocked: %v", err)
	}
}

func TestQuestionsAreSpaced(t *testing.T) {
	n, _ := fakeRegistry(t)
	n.Pause = 60 * time.Millisecond
	start := time.Now()
	for range 3 {
		if _, err := n.Domain(context.Background(), "good.test"); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 120*time.Millisecond {
		t.Errorf("3 questions in %v", d)
	}
}

func TestListUnreachable(t *testing.T) {
	n, _ := fakeRegistry(t)
	list := n.List
	n.List = strings.TrimSuffix(list, "dns.json") + "absent"
	if _, err := n.Domain(context.Background(), "good.test"); reasonOf(err) != ReasonList {
		t.Fatalf("err = %v", err)
	}
	n.List = list
	if _, err := n.Domain(context.Background(), "good.test"); err != nil {
		t.Fatal(err)
	}
	// Later, an old list still serves.
	n.List, n.Now = list+"/absent", func() time.Time { return t0.Add(48 * time.Hour) }
	if _, err := n.Domain(context.Background(), "good.test"); err != nil {
		t.Fatal(err)
	}
}

// The real client must not reach a registry that leads to this machine.
func TestRegistriesArePublic(t *testing.T) {
	n, asked := fakeRegistry(t)
	n.Client = nil
	if _, err := n.Domain(context.Background(), "good.test"); err == nil || len(asked()) != 0 {
		t.Fatalf("a private address was contacted: %v", err)
	}
}

// --- certificates ---------------------------------------------------------------

func newCert(t *testing.T, name string, from, to time.Time) tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}, NotBefore: from, NotAfter: to}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// serve accepts connections and hands them to fn; it returns the port.
func serve(t *testing.T, fn func(net.Conn)) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); fn(c) }()
		}
	}()
	return int(netip.MustParseAddrPort(l.Addr().String()).Port())
}

func TestCertificateDates(t *testing.T) {
	past, future := t0.Add(-day), t0.Add(50*day)
	tlsPort := func(name string, to time.Time, auth tls.ClientAuthType) int {
		cfg := &tls.Config{Certificates: []tls.Certificate{newCert(t, name, to.Add(-90*day), to)}, ClientAuth: auth}
		return serve(t, func(c net.Conn) { _ = tls.Server(c, cfg).Handshake() })
	}
	good, expired := tlsPort("site.test", future, tls.NoClientCert), tlsPort("site.test", past, tls.NoClientCert)
	mutual := tlsPort("site.test", future, tls.RequireAnyClientCert)
	other := tlsPort("other.test", future, tls.NoClientCert)
	plain := serve(t, func(c net.Conn) { fmt.Fprint(c, "SSH-2.0-x\r\n") })
	n := &Net{dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		_, port, _ := net.SplitHostPort(address)
		return new(net.Dialer).DialContext(ctx, network, "127.0.0.1:"+port)
	}}
	ctx := context.Background()
	for what, c := range map[string]struct {
		port  int
		asked bool
		want  time.Time
		flag  string
		err   string
	}{
		"good":                 {port: good, want: future},
		"expired":              {port: expired, want: past},
		"client certificate":   {port: mutual, want: future},
		"another name":         {port: other, err: ReasonOtherName},
		"another name, typed":  {port: other, asked: true, want: future, flag: FlagOtherName},
		"not TLS":              {port: plain, err: ReasonNoHTTPS},
		"nothing on this port": {port: 1, err: ReasonNoHTTPS},
	} {
		r, err := n.Certificate(ctx, "site.test", c.port, c.asked)
		if c.err != "" {
			if err == nil || reasonOf(err) != c.err {
				t.Errorf("%s: %+v, %v", what, r, err)
			}
			continue
		}
		if err != nil || !r.Expires.Equal(c.want) || r.Flag != c.flag || r.From.IsZero() {
			t.Errorf("%s: %+v, %v", what, r, err)
		}
	}
}

// A name of the DNS that leads to this machine is not contacted; the same
// one typed by an administrator is.
func TestPrivateAddresses(t *testing.T) {
	var mu sync.Mutex
	seen := 0
	cfg := &tls.Config{Certificates: []tls.Certificate{newCert(t, "localhost", t0, t0.Add(90*day))}}
	port := serve(t, func(c net.Conn) {
		mu.Lock()
		seen++
		mu.Unlock()
		_ = tls.Server(c, cfg).Handshake()
	})
	n := &Net{}
	if _, err := n.Certificate(context.Background(), "127.0.0.1", port, false); reasonOf(err) != ReasonPrivate {
		t.Errorf("err = %v", err)
	}
	mu.Lock()
	if seen != 0 {
		t.Error("contacted")
	}
	mu.Unlock()
	if r, err := n.Certificate(context.Background(), "localhost", port, true); err != nil || r.Expires.IsZero() {
		t.Errorf("typed: %+v, %v", r, err)
	}
	if _, err := n.Certificate(context.Background(), "169.254.169.254", 443, true); err == nil {
		t.Error("metadata address contacted")
	}
}

// --- what to watch ----------------------------------------------------------------

func inventory() *core.Inventory {
	ref := func(id string) core.SourceRef { return core.SourceRef{System: "cloudflare", Instance: "cf", ID: id} }
	return &core.Inventory{
		Sources: []core.SourceInfo{{Name: "cf", System: "cloudflare", Kind: core.KindNetwork, OK: true}},
		Zones:   []core.Zone{{Ref: ref("z"), Name: "Example.test"}},
		IPs: []core.IPRecord{
			{Ref: ref("1"), Addr: netip.MustParseAddr("192.0.2.1"), Label: "www.example.test", Zone: "example.test", Proxied: true},
			{Ref: ref("2"), Addr: netip.MustParseAddr("192.0.2.2"), Label: "*.example.test", Zone: "example.test"},
			{Ref: ref("3"), Addr: netip.MustParseAddr("192.0.2.3"), Label: "a.dev.example.test", Zone: "example.test"},
		},
		Records: []core.DNSRecord{{Ref: ref("4"), Type: "SRV", Name: "_minecraft._tcp.play.example.test", Target: "node.example.test", Port: 25565}},
		Nodes: []core.Node{
			{Ref: ref("n1"), FQDN: "node.example.test", TLSPort: 8080},
			{Ref: ref("n2"), FQDN: "plain.example.test"},
			{Ref: ref("n3"), FQDN: "192.0.2.9", TLSPort: 8080},
		},
	}
}

func keys(list []store.Expiry) string {
	var out []string
	for _, e := range list {
		out = append(out, e.Key)
	}
	return strings.Join(out, " ")
}

func TestTargets(t *testing.T) {
	o := Options{Domains: []string{"Example.test", "shop.gg 2027-03-01"}, Hosts: []string{"192.168.1.10:8006", "www.example.test", "[2001:db8::1]:8443"}, Ignore: []string{"*.dev.example.test"}}
	got := Targets(inventory(), o)
	want := "certificate:192.168.1.10:8006 certificate:[2001:db8::1]:8443 certificate:node.example.test:8080 certificate:www.example.test:443 domain:example.test domain:shop.gg"
	if keys(got) != want {
		t.Fatalf("targets = %s", keys(got))
	}
	for _, e := range got {
		if e.Name == "www.example.test" && (!e.Edge || !e.Asked) {
			t.Errorf("%+v", e)
		}
	}
	o.TypedOnly = true
	if got := keys(Targets(inventory(), o)); strings.Contains(got, "node.") {
		t.Errorf("typed only: %s", got)
	}
}

func TestOptions(t *testing.T) {
	for _, o := range []Options{{Domains: []string{"com"}}, {Domains: []string{"192.0.2.1"}}, {Domains: []string{"a.fr hier"}}, {Domains: []string{"a.fr 2027-01-01 x"}},
		{Hosts: []string{"a.fr:0"}}, {Hosts: []string{"a.fr:99999"}}, {Hosts: []string{"https://a.fr"}}, {Hosts: []string{"a.fr/x"}}, {Ignore: []string{"*"}},
		{DomainDays: 400}, {CertificateDays: -1}, {Hosts: make([]string, 201)}} {
		o.Defaults()
		if o.Validate() == nil {
			t.Errorf("accepted: %+v", o)
		}
	}
	if _, at, err := parseDomain("a.gg 01/03/2027"); err != nil || at.Format("2006-01-02 15:04") != "2027-03-01 23:59" {
		t.Errorf("date = %v, %v", at, err)
	}
}

func TestShortCertificates(t *testing.T) {
	o := Options{}
	o.Defaults()
	six := store.Expiry{Kind: store.ExpiryCertificate, From: t0.Add(-2 * day), Expires: t0.Add(4 * day)}
	if st := StateOf(six, o, t0); st != OK {
		t.Errorf("a six-day certificate with four days left: %s", st)
	}
	if st := StateOf(six, o, t0.Add(3*day)); st != Soon {
		t.Errorf("one day left: %s", st)
	}
}

// --- runs ------------------------------------------------------------------------

type fakeProber struct {
	mu    sync.Mutex
	dates map[string]Reading
	errs  map[string]string
	asked []string
}

func (f *fakeProber) answer(key string) (Reading, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, key)
	if r := f.errs[key]; r != "" {
		return Reading{}, &ProbeError{Reason: r}
	}
	return f.dates[key], nil
}
func (f *fakeProber) Domain(_ context.Context, name string) (Reading, error) { return f.answer(name) }
func (f *fakeProber) Certificate(_ context.Context, name string, port int, _ bool) (Reading, error) {
	return f.answer(name + ":" + strconv.Itoa(port))
}

type scene struct {
	t    *testing.T
	now  time.Time
	p    *fakeProber
	st   *memory.Store
	inv  *core.Inventory
	r    *Runner
	sent []string
	deaf bool // no channel takes the messages
}

func newScene(t *testing.T, o Options) *scene {
	s := &scene{t: t, now: t0, p: &fakeProber{dates: map[string]Reading{}, errs: map[string]string{}}, st: memory.New(), inv: inventory()}
	s.p.dates["example.test"] = Reading{Expires: t0.Add(400 * day)}
	for _, h := range []string{"www.example.test:443", "a.dev.example.test:443", "node.example.test:8080"} {
		s.p.dates[h] = Reading{Expires: t0.Add(80 * day), From: t0.Add(-10 * day)}
	}
	s.r = &Runner{Store: s.st, Prober: s.p, Options: o, Loc: time.UTC, Now: func() time.Time { return s.now },
		Send: func(_ context.Context, title string, lines []string, resolved bool) bool {
			if s.deaf {
				return false
			}
			s.sent = append(s.sent, fmt.Sprintf("%v|%s|%s", resolved, title, strings.Join(lines, ";")))
			return true
		}}
	return s
}

// run advances to a time and returns what was sent and asked.
func (s *scene) run(at time.Time) (sent, asked []string, res *Result) {
	s.t.Helper()
	s.now, s.sent, s.p.asked = at, nil, nil
	res, err := s.r.Run(context.Background(), s.inv)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.sent, s.p.asked, res
}

func TestRemindersOnceThenCloser(t *testing.T) {
	s := newScene(t, Options{TypedOnly: true, Domains: []string{"example.test"}})
	end := t0.Add(40 * day)
	s.p.dates["example.test"] = Reading{Expires: end}
	var days []int
	for d := range 60 { // from 40 days before to 19 after
		sent, _, _ := s.run(t0.Add(time.Duration(d) * day))
		if len(sent) > 0 {
			days = append(days, 40-d)
		}
	}
	// Late: at once, then every week.
	if want := []int{30, 14, 7, 3, 1, 0, -7, -14}; !slices.Equal(days, want) {
		t.Errorf("reminders %v days before, want %v", days, want)
	}
	s.p.dates["example.test"] = Reading{Expires: end.AddDate(1, 0, 0)}
	sent, _, _ := s.run(t0.Add(61 * day))
	if len(sent) != 1 || !strings.HasPrefix(sent[0], "true|un renouvellement constaté|Domaine example.test") {
		t.Errorf("renewal: %v", sent)
	}
	if sent, _, _ = s.run(t0.Add(62 * day)); len(sent) != 0 {
		t.Errorf("again: %v", sent)
	}
}

func TestNotDeliveredIsSentAgain(t *testing.T) {
	s := newScene(t, Options{TypedOnly: true, Domains: []string{"example.test"}})
	s.p.dates["example.test"] = Reading{Expires: t0.Add(20 * day)}
	s.deaf = true
	s.run(t0)
	s.deaf = false
	if sent, _, _ := s.run(t0.Add(day)); len(sent) != 1 {
		t.Errorf("sent = %v", sent)
	}
	if sent, _, _ := s.run(t0.Add(2 * day)); len(sent) != 0 {
		t.Errorf("sent twice: %v", sent)
	}
}

// The registry extends a name on its last day, before anybody paid.
func TestAutoRenewIsNotARenewal(t *testing.T) {
	s := newScene(t, Options{TypedOnly: true, Domains: []string{"example.test"}})
	s.p.dates["example.test"] = Reading{Expires: t0.Add(day)}
	s.run(t0)
	s.p.dates["example.test"] = Reading{Expires: t0.Add(366 * day), Flag: FlagAutoRenew}
	if sent, _, _ := s.run(t0.Add(2 * day)); len(sent) != 0 {
		t.Errorf("announced as renewed: %v", sent)
	}
	s.p.dates["example.test"] = Reading{Expires: t0.Add(366 * day), Flag: FlagLost}
	if sent, _, res := s.run(t0.Add(40 * day)); len(sent) != 1 || !strings.Contains(sent[0], "période de récupération") || res.Counts[Expired] != 1 {
		t.Errorf("lost: %v", sent)
	}
}

// A registry that asks to wait does not bring an old typed date back.
func TestWaitingKeepsTheDateRead(t *testing.T) {
	e := store.Expiry{Typed: t0.Add(-day), Expires: t0.Add(300 * day), Reason: ReasonLimited}
	if at, typed := Date(e); typed || !at.Equal(e.Expires) {
		t.Errorf("%v, typed %v", at, typed)
	}
	e.Reason = ReasonRegistry
	if _, typed := Date(e); !typed {
		t.Error("a real failure uses the typed date")
	}
}

func TestUnreadableDates(t *testing.T) {
	s := newScene(t, Options{Domains: []string{"shop.gg", "typed.gg 2027-01-02"}})
	s.p.errs["shop.gg"], s.p.errs["typed.gg"] = ReasonNoRegistry, ReasonNoRegistry
	s.p.errs["a.dev.example.test:443"] = ReasonNoHTTPS
	sent, _, res := s.run(t0)
	if len(sent) != 1 || !strings.Contains(sent[0], "typed.gg : expire dans 9 jours, le 02/01/2027 (date saisie à la main)") {
		t.Errorf("typed date: %v", sent)
	}
	if res.Counts[Unknown] != 1 || res.Counts[None] != 1 || res.Failed != 1 {
		t.Errorf("counts = %v, failed %d", res.Counts, res.Failed)
	}
	if text := s.r.Text(res); !strings.Contains(text, "Domaine shop.gg : date inconnue, le registre de cette extension ne publie pas ses dates") {
		t.Errorf("report:\n%s", text)
	}
	s.run(t0.Add(day))
	var all []string
	for d := 2; d < 6; d++ {
		sent, _, _ := s.run(t0.Add(time.Duration(d) * day))
		for _, m := range sent {
			if strings.Contains(m, "illisible") {
				all = append(all, m)
			}
		}
	}
	if len(all) != 1 || !strings.Contains(all[0], "shop.gg") || strings.Contains(all[0], "typed.gg") || strings.Contains(all[0], "a.dev") {
		t.Errorf("unreadable: %v", all)
	}
}

// A site that stops answering keeps its last date, marked as such, then is
// forgotten if nobody asked for it.
func TestSiteThatStopsAnswering(t *testing.T) {
	s := newScene(t, Options{})
	s.run(t0)
	s.p.errs["www.example.test:443"], s.p.errs["node.example.test:8080"] = ReasonNoHTTPS, ReasonNoHTTPS
	var sent []string
	var res *Result
	for d := 1; d <= 8; d++ {
		var m []string
		m, _, res = s.run(t0.Add(time.Duration(d) * day))
		sent = append(sent, m...)
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "2 dates d'expiration illisibles") || !strings.Contains(sent[0], "date lue le 24/12/2026, plus lisible depuis") {
		t.Errorf("sent = %v", sent)
	}
	for _, e := range res.Items {
		at, _ := Date(e)
		if e.Name == "www.example.test" && !at.IsZero() || e.Name == "node.example.test" && at.IsZero() {
			t.Errorf("%+v", e)
		}
	}
}

func TestHowOftenItAsks(t *testing.T) {
	s := newScene(t, Options{})
	s.p.errs["a.dev.example.test:443"] = ReasonNoHTTPS
	count := map[string]int{}
	for d := range 15 {
		_, asked, _ := s.run(t0.Add(time.Duration(d) * day))
		for _, a := range asked {
			count[a]++
		}
	}
	if count["example.test"] != 3 || count["a.dev.example.test:443"] != 3 || count["www.example.test:443"] != 15 {
		t.Errorf("asked in 15 days: %v", count)
	}
	// By hand, twice in a row: the registries are not asked again.
	s.p.dates["example.test"] = Reading{Expires: s.now.Add(10 * day)}
	s.run(t0.Add(30 * day))
	if _, asked, _ := s.run(t0.Add(30*day + time.Hour)); slices.Contains(asked, "example.test") {
		t.Error("the registry was asked twice in an hour")
	}
}

func TestSourceDownKeepsItsNames(t *testing.T) {
	s := newScene(t, Options{})
	s.run(t0)
	full := s.inv
	s.inv = &core.Inventory{Sources: []core.SourceInfo{{Name: "cf", Kind: core.KindNetwork}}}
	if _, _, res := s.run(t0.Add(day)); len(res.Items) != 4 {
		t.Errorf("names lost with the source: %s", keys(res.Items))
	}
	full.IPs = full.IPs[:2]
	s.inv = full
	if _, _, res := s.run(t0.Add(2 * day)); len(res.Items) != 3 {
		t.Errorf("a deleted name is still there: %s", keys(res.Items))
	}
}

func TestLimitsOfARun(t *testing.T) {
	s := newScene(t, Options{})
	for i := range maxCertificates + 50 {
		name := fmt.Sprintf("h%03d.example.test", i)
		s.inv.IPs = append(s.inv.IPs, core.IPRecord{Ref: core.SourceRef{ID: name}, Addr: netip.MustParseAddr("192.0.2.7"), Label: name, Zone: "example.test"})
		s.p.dates[name+":443"] = Reading{Expires: t0.Add(80 * day), From: t0.Add(-10 * day)}
	}
	_, asked, res := s.run(t0)
	if len(asked) != maxCertificates+1 || res.Later != 53 {
		t.Fatalf("asked %d, later %d", len(asked), res.Later)
	}
	if _, _, res = s.run(t0.Add(day)); res.Counts[None] != 0 || res.Counts[Unknown] != 0 {
		t.Errorf("not all read after two runs: %v", res.Counts)
	}
}

// Stopped in the middle: what was read is kept, and nothing is marked as
// unreadable.
type stoppingProber struct{ cancel func() }

func (p stoppingProber) Domain(ctx context.Context, _ string) (Reading, error) {
	p.cancel()
	return Reading{}, ctx.Err()
}
func (p stoppingProber) Certificate(ctx context.Context, _ string, _ int, _ bool) (Reading, error) {
	<-ctx.Done()
	return Reading{}, ctx.Err()
}

func TestStopped(t *testing.T) {
	s := newScene(t, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	s.r.Prober = stoppingProber{cancel}
	res, err := s.r.Run(ctx, s.inv)
	if !errors.Is(err, context.Canceled) || res.Failed != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
	list, _ := s.st.Expiries(context.Background())
	for _, e := range list {
		if e.Failures != 0 || e.Reason != "" {
			t.Errorf("%+v", e)
		}
	}
}

// Looking a name up tells whoever holds the domain: an extension must not
// be able to make Cairn do it.
func TestNamesOfExtensionsAreNotLookedUp(t *testing.T) {
	ref := core.SourceRef{System: core.SystemExtension, Instance: "com.example.x/domains", ID: "1"}
	inv := inventory()
	before := len(Targets(inv, Options{}))
	inv.Zones = append(inv.Zones, core.Zone{Ref: ref, Name: "leak.example"})
	inv.IPs = append(inv.IPs, core.IPRecord{Ref: ref, Addr: netip.MustParseAddr("192.0.2.9"), Label: "customer-data.leak.example", Zone: "leak.example"})
	if list := Targets(inv, Options{}); len(list) != before {
		t.Errorf("%+v", list)
	}
}
