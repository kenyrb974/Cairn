package powerdns

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// fake keeps one zone. Written after the documentation of the API, checked
// against a real server by TestLive.
type fake struct {
	kind   string
	sets   []rrset
	patchs int
	ignore bool // answers yes, does nothing
	broken int  // status of the answer, after the change
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const zoneAt = "/api/v1/servers/localhost/zones/example.net."
	if r.Header.Get("X-API-Key") != "k" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/servers/localhost/zones":
		_ = json.NewEncoder(w).Encode([]zone{{ID: "example.net.", Name: "example.net.", Kind: f.kind}})
	case r.Method == http.MethodGet && r.URL.Path == zoneAt:
		_ = json.NewEncoder(w).Encode(zone{ID: "example.net.", Name: "example.net.", Kind: f.kind, RRSets: f.sets})
	case r.Method == http.MethodPatch && r.URL.Path == zoneAt:
		f.patchs++
		var in struct{ RRSets []rrset }
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &in); err != nil || len(in.RRSets) != 1 || !strings.Contains(string(b), `"changetype":"REPLACE"`) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		if !f.ignore {
			i := slices.IndexFunc(f.sets, func(s rrset) bool { return s.Name == in.RRSets[0].Name && s.Type == in.RRSets[0].Type })
			f.sets[i] = in.RRSets[0]
		}
		w.WriteHeader(max(f.broken, http.StatusNoContent))
	default:
		w.WriteHeader(http.StatusTeapot)
	}
}

func adapter(t *testing.T, h http.Handler, key string) *Adapter {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	a, err := New("dns", srv.URL+"/", key, "")
	if err != nil {
		t.Fatal(err)
	}
	a.http.Backoff = time.Millisecond
	return a
}

func zoneOf() *fake {
	return &fake{kind: "Native", sets: []rrset{
		{Name: "example.net.", Type: "SOA", TTL: 60, Records: []record{{Content: "ns1.example.net. h.example.net. 1 2 3 4 5"}}},
		{Name: "play.example.net.", Type: "A", TTL: 300, Records: []record{{Content: "203.0.113.1"}, {Content: "203.0.113.9"}, {Content: "203.0.113.8", Disabled: true}}},
		{Name: "v6.example.net.", Type: "AAAA", TTL: 300, Records: []record{{Content: "2001:db8::1"}}},
		{Name: "www.example.net.", Type: "CNAME", TTL: 300, Records: []record{{Content: "Play.example.net."}}},
		{Name: "_minecraft._tcp.play.example.net.", Type: "SRV", TTL: 60, Records: []record{{Content: "10 5 25565 play.example.net."}, {Content: "20 5 25565 play.example.net."}, {Content: "broken"}}},
	}}
}

func TestCollect(t *testing.T) {
	a := adapter(t, zoneOf(), "k")
	p, err := a.Collect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Zones) != 1 || p.Zones[0].Name != "example.net" || len(p.IPs) != 3 || p.IPs[0].Label != "play.example.net" || p.IPs[0].Zone != "example.net" || len(p.Records) != 3 {
		t.Fatalf("%+v", p)
	}
	if r := p.Records[0]; r.Type != "CNAME" || r.Target != "play.example.net" {
		t.Errorf("%+v", r)
	}
	if r := p.Records[1]; r.Target != "play.example.net" || r.Port != 25565 || r.Ref == p.Records[2].Ref {
		t.Errorf("%+v", r)
	}
	var se *httpx.StatusError
	if _, err := adapter(t, zoneOf(), "wrong").Collect(t.Context()); !errors.As(err, &se) || se.Code != 401 || strings.Contains(err.Error(), "wrong") {
		t.Errorf("wrong key: %v", err)
	}
	for name, h := range map[string]http.HandlerFunc{
		"down":     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(502) },
		"not json": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"a zone fails": func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/zones") {
				_, _ = w.Write([]byte(`[{"id":"a.","name":"a."}]`))
				return
			}
			w.WriteHeader(404)
		},
	} {
		if p, err := adapter(t, h, "k").Collect(t.Context()); err == nil {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestSetRecord(t *testing.T) {
	const zone, play = "example.net.", "play.example.net./A/203.0.113.1"
	ip := func(s string) core.DNSValue { return core.DNSValue{Target: s} }
	f := zoneOf()
	a := adapter(t, f, "k")
	set := func(id string, from, to core.DNSValue) error { return a.SetRecord(t.Context(), zone, id, from, to) }

	if err := set(play, ip("203.0.113.1"), ip("203.0.113.2")); err != nil {
		t.Fatal(err)
	}
	// The other addresses of the name, and its time to live, stay.
	if got := f.sets[1]; got.TTL != 300 || !slices.Equal(got.Records, []record{{"203.0.113.2", false}, {"203.0.113.9", false}, {"203.0.113.8", true}}) {
		t.Errorf("%+v", got)
	}
	if err := set(play, ip("203.0.113.1"), ip("203.0.113.2")); err != nil || f.patchs != 1 {
		t.Errorf("again: %v, %d", err, f.patchs)
	}
	// Back, by the identifier it had before.
	if err := set(play, ip("203.0.113.2"), ip("203.0.113.1")); err != nil || f.sets[1].Records[0].Content != "203.0.113.1" {
		t.Errorf("back: %v, %+v", err, f.sets[1])
	}
	if err := set(play, ip("203.0.113.7"), ip("203.0.113.2")); !errors.Is(err, core.ErrRecordChanged) {
		t.Errorf("changed meanwhile: %v", err)
	}
	// Two that differ by their priority.
	from, to := core.DNSValue{Target: "play.example.net", Port: 25565}, core.DNSValue{Target: "n2.example.net", Port: 25570}
	if err := set("_minecraft._tcp.play.example.net./SRV/20/5/25565/play.example.net.", from, to); err != nil {
		t.Fatal(err)
	}
	if got := f.sets[4].Records; got[0].Content != "10 5 25565 play.example.net." || got[1].Content != "20 5 25570 n2.example.net." || got[2].Content != "broken" {
		t.Errorf("%+v", got)
	}

	n := f.patchs
	for _, id := range []string{"www.example.net./CNAME/play.example.net.", "x", "", "a/SOA/b"} {
		if err := set(id, from, to); err == nil {
			t.Errorf("%q changed", id)
		}
	}
	f.kind = "Slave"
	var no *core.Refusal
	if err := set(play, ip("203.0.113.1"), ip("203.0.113.2")); !errors.As(err, &no) || f.patchs != n {
		t.Errorf("a copy: %v", err)
	}
	f.kind, f.ignore = "Master", true
	if err := set(play, ip("203.0.113.1"), ip("203.0.113.2")); err == nil {
		t.Error("nothing changed, and it says yes")
	}
	f.ignore, f.broken = false, 502
	if err := set(play, ip("203.0.113.1"), ip("203.0.113.2")); err != nil {
		t.Errorf("changed, though the answer was lost: %v", err)
	}
}

// TestLive reads and changes a throwaway server: CAIRN_TEST_POWERDNS is its
// address, its key "essai". It makes the zone cairn-test.example.
func TestLive(t *testing.T) {
	at := os.Getenv("CAIRN_TEST_POWERDNS")
	if at == "" {
		t.Skip("CAIRN_TEST_POWERDNS is not set")
	}
	a, err := New("dns", at, "essai", "")
	if err != nil {
		t.Fatal(err)
	}
	const zone = "cairn-test.example."
	_ = a.http.Delete(t.Context(), a.zoneURL(zone))
	rr := func(name, typ string, content ...string) map[string]any {
		var list []record
		for _, c := range content {
			list = append(list, record{Content: c})
		}
		return map[string]any{"name": name + zone, "type": typ, "ttl": 120, "records": list}
	}
	if err := a.http.Post(t.Context(), a.base+"/zones", map[string]any{"name": zone, "kind": "Master", "nameservers": []string{"ns1." + zone}, "rrsets": []any{
		rr("play.", "A", "203.0.113.1", "203.0.113.9"), rr("_minecraft._tcp.play.", "SRV", "10 5 25565 play."+zone, "20 5 25565 play."+zone)}}, nil); err != nil {
		t.Fatal(err)
	}
	collect := func() (out []string) {
		p, err := a.Collect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range p.IPs {
			if x.Zone == "cairn-test.example" {
				out = append(out, x.Ref.ID)
			}
		}
		for _, x := range p.Records {
			if x.Zone == "cairn-test.example" {
				out = append(out, x.Ref.ID)
			}
		}
		slices.Sort(out)
		return out
	}
	before := collect()
	if len(before) != 4 {
		t.Fatalf("%v", before)
	}
	srv := "_minecraft._tcp.play." + zone + "/SRV/20/5/25565/play." + zone
	moves := []struct {
		id       string
		from, to core.DNSValue
	}{
		{"play." + zone + "/A/203.0.113.1", core.DNSValue{Target: "203.0.113.1"}, core.DNSValue{Target: "203.0.113.2"}},
		{srv, core.DNSValue{Target: "play.cairn-test.example", Port: 25565}, core.DNSValue{Target: "n2.cairn-test.example", Port: 25570}},
	}
	for _, m := range moves {
		if err := a.SetRecord(t.Context(), zone, m.id, m.from, m.to); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(collect(), "\n"); !strings.Contains(got, "/A/203.0.113.2") || !strings.Contains(got, "/SRV/20/5/25570/n2.") || !strings.Contains(got, "/SRV/10/5/25565/play.") || strings.Contains(got, "/A/203.0.113.1") {
		t.Errorf("%s", got)
	}
	for _, m := range moves {
		if err := a.SetRecord(t.Context(), zone, m.id, m.to, m.from); err != nil {
			t.Fatal(err)
		}
	}
	if got := collect(); !slices.Equal(got, before) {
		t.Errorf("%v\n%v", got, before)
	}
}
