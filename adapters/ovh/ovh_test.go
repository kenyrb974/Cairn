package ovh

import (
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// fake is written after the public description of the API: no real account was
// read. Its clock is two hours ahead of ours.
type fake struct {
	mu       sync.Mutex
	url      string
	records  map[int64]*record
	puts     int
	fresh    int
	busy     int // answers 429 so many times
	noPut    bool
	noFresh  bool
	unsigned int
	offset   time.Duration
}

func (f *fake) clock() time.Time { return time.Now().Add(2*time.Hour + f.offset) }

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/1.0/auth/time" {
		fmt.Fprint(w, f.clock().Unix())
		return
	}
	body, _ := io.ReadAll(r.Body)
	at := r.Header.Get("X-Ovh-Timestamp")
	want := fmt.Sprintf("$1$%x", sha1.Sum([]byte("secret+consumer+"+r.Method+"+"+f.url+r.URL.RequestURI()+"+"+string(body)+"+"+at)))
	n, _ := strconv.ParseInt(at, 10, 64)
	if d := f.clock().Unix() - n; r.Header.Get("X-Ovh-Signature") != want || r.Header.Get("X-Ovh-Application") != "app" || r.Header.Get("X-Ovh-Consumer") != "consumer" || d < -5 || d > 5 {
		f.unsigned++
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if f.busy > 0 {
		f.busy--
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	const zone = "/1.0/domain/zone/example.net"
	id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, zone+"/record/"), 10, 64)
	switch {
	case r.Method == "GET" && r.URL.Path == "/1.0/domain/zone":
		fmt.Fprint(w, `["example.net"]`)
	case r.Method == "GET" && r.URL.Path == zone+"/record":
		ids := []int64{}
		for id, x := range f.records {
			if x.Type == r.URL.Query().Get("fieldType") {
				ids = append(ids, id)
			}
		}
		_ = json.NewEncoder(w).Encode(ids)
	case r.Method == "GET" && f.records[id] != nil:
		_ = json.NewEncoder(w).Encode(f.records[id])
	case r.Method == "PUT" && f.records[id] != nil:
		if f.noPut {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.puts++
		_ = json.Unmarshal(body, f.records[id])
		fmt.Fprint(w, "null")
	case r.Method == "POST" && r.URL.Path == zone+"/refresh":
		if f.noFresh {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.fresh++
		fmt.Fprint(w, "null")
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func setup(t *testing.T) (*fake, *Adapter) {
	t.Helper()
	f := &fake{records: map[int64]*record{
		1: {1, "A", "play", "203.0.113.1", 0}, 2: {2, "AAAA", "", "2001:db8::1", 0}, 3: {3, "CNAME", "www", "play", 0}, 4: {4, "CNAME", "shop", "shop.example.com.", 60},
		5: {5, "SRV", "_minecraft._tcp.play", "10 5 25565 play.example.net.", 60}, 6: {6, "SRV", "_x._tcp", "broken", 0},
	}}
	for i := int64(100); i < 150; i++ {
		f.records[i] = &record{i, "A", "n" + strconv.FormatInt(i, 10), "203.0.113.7", 0}
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	c := httpx.New(nil)
	c.Backoff = time.Millisecond
	return f, New("ovh", srv.URL+"/1.0/", "app", "secret", "consumer").WithClient(c)
}

func TestCollect(t *testing.T) {
	f, a := setup(t)
	f.busy = 2
	p, err := a.Collect(t.Context())
	if err != nil || f.unsigned != 0 {
		t.Fatal(err, f.unsigned)
	}
	if len(p.Zones) != 1 || p.Zones[0].Ref.ID != "example.net" || len(p.IPs) != 52 || len(p.Records) != 3 {
		t.Fatalf("%d zones, %d addresses, %+v", len(p.Zones), len(p.IPs), p.Records)
	}
	names := map[string]string{}
	for _, x := range p.IPs {
		names[x.Ref.ID] = x.Label
	}
	for _, x := range p.Records {
		names[x.Ref.ID] = x.Name + " " + x.Target + " " + strconv.Itoa(int(x.Port))
	}
	for id, want := range map[string]string{"1": "play.example.net", "2": "example.net", "3": "www.example.net play.example.net 0", "4": "shop.example.net shop.example.com 0", "5": "_minecraft._tcp.play.example.net play.example.net 25565"} {
		if names[id] != want {
			t.Errorf("%s: %q", id, names[id])
		}
	}

	f.offset = -2 * time.Hour // the clock of this machine is corrected
	if _, err := a.Collect(t.Context()); err != nil {
		t.Errorf("after a clock change: %v", err)
	}

	f.busy = 1000
	if _, err := a.Collect(t.Context()); err == nil {
		t.Error("a list with holes")
	}
	f.busy = 0
	a.sign.secret = "other"
	var se *httpx.StatusError
	if _, err := a.Collect(t.Context()); !errors.As(err, &se) || se.Code != 403 || strings.Contains(err.Error(), "other") || strings.Contains(err.Error(), "consumer") {
		t.Errorf("wrong secret: %v", err)
	}
}

func TestSetRecord(t *testing.T) {
	f, a := setup(t)
	ip := func(s string) core.DNSValue { return core.DNSValue{Target: s} }
	set := func(id string, from, to core.DNSValue) error {
		return a.SetRecord(t.Context(), "example.net", id, from, to)
	}
	if err := set("1", ip("203.0.113.1"), ip("203.0.113.2")); err != nil || f.records[1].Target != "203.0.113.2" || f.records[1].Sub != "play" || f.fresh != 1 {
		t.Fatalf("%v, %+v, %d", err, f.records[1], f.fresh)
	}
	from, to := core.DNSValue{Target: "play.example.net", Port: 25565}, core.DNSValue{Target: "n2.example.net", Port: 25570}
	if err := set("5", from, to); err != nil || f.records[5].Target != "10 5 25570 n2.example.net." || f.records[5].TTL != 60 {
		t.Errorf("%v, %+v", err, f.records[5])
	}
	if err := set("1", ip("203.0.113.1"), ip("203.0.113.3")); !errors.Is(err, core.ErrRecordChanged) {
		t.Errorf("changed meanwhile: %v", err)
	}
	for _, id := range []string{"", "x", "-1", "1/../2", "3"} {
		if err := set(id, from, to); err == nil {
			t.Errorf("%q changed", id)
		}
	}

	var se *httpx.StatusError
	f.noPut = true
	if err := set("1", ip("203.0.113.2"), ip("203.0.113.1")); !errors.As(err, &se) {
		t.Errorf("a key that only reads: %v", err)
	}
	// Written, but not published: it is not a refusal, and is finished later.
	f.noPut, f.noFresh = false, true
	if err := set("1", ip("203.0.113.2"), ip("203.0.113.1")); err == nil || errors.As(err, &se) {
		t.Errorf("not published: %v", err)
	}
	f.noFresh = false
	n, puts := f.fresh, f.puts
	if err := set("1", ip("203.0.113.2"), ip("203.0.113.1")); err != nil || f.fresh != n+1 || f.puts != puts {
		t.Errorf("again: %v", err)
	}
}
