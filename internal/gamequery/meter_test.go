package gamequery

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

func TestMeter(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	server := func(system string, id string, ports ...string) core.Server {
		s := core.Server{Ref: core.SourceRef{System: system, Instance: "x", ID: id}, Name: "n" + id}
		for _, p := range ports {
			s.Endpoints = append(s.Endpoints, netip.MustParseAddrPort(p))
		}
		return s
	}
	suspended := server("pterodactyl", "3", "203.0.113.3:1")
	suspended.Suspended = true
	servers := []core.Server{
		server("pterodactyl", "1", "203.0.113.1:7777", "203.0.113.1:27015"),
		server("pterodactyl", "2", "203.0.113.2:8080"), // a website
		suspended,
		server(core.SystemExtension, "4", "203.0.113.4:1"),
		server("pterodactyl", "5", "127.0.0.1:27017"),
		server("pterodactyl", "6"),
	}
	var mu sync.Mutex
	var asked []string
	up := true
	m := &Meter{Now: func() time.Time { return now }, Servers: func(context.Context) ([]core.Server, error) { return servers, nil },
		ask: func(_ context.Context, p Protocol, a netip.AddrPort) (Answer, error) {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, string(p)+" "+a.String())
			if up && p == Source && a.Port() == 27015 {
				return Answer{4, 32}, nil
			}
			return Answer{}, errors.New("nothing")
		}}
	round := func() ([]core.Usage, []string) {
		t.Helper()
		asked = nil
		out, err := m.Usage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(asked)
		return out, asked
	}
	list, all := round()
	if len(list) != 1 || list[0].Ref.ID != "1" || *list[0].Players != 4 || list[0].PlayersMax != 32 || !list[0].Extra {
		t.Fatalf("%+v", list)
	}
	if len(all) != 3*len(Protocols) || slices.ContainsFunc(all, func(s string) bool {
		return !strings.Contains(s, " 203.0.113.1:") && !strings.Contains(s, " 203.0.113.2:")
	}) {
		t.Errorf("asked %v", all)
	}
	// Then only the one that answers, in the way that worked.
	now = now.Add(time.Minute)
	if list, all = round(); len(list) != 1 || !slices.Equal(all, []string{"source 203.0.113.1:27015"}) {
		t.Errorf("%d, asked %v", len(list), all)
	}
	// Off: no measure, rather than zero. The website is asked again later
	// and later.
	up = false
	now = now.Add(4 * time.Minute)
	if list, all = round(); len(list) != 0 || len(all) != 1+3*len(Protocols) {
		t.Errorf("%+v, asked %v", list, all)
	}
	now = now.Add(5 * time.Minute)
	if _, all = round(); len(all) != 1+2*len(Protocols) {
		t.Errorf("asked %v", all)
	}
	up = true
	if list, _ = round(); len(list) != 1 {
		t.Error("back, but not seen")
	}
	// Another address: what was known is forgotten.
	servers[0] = server("pterodactyl", "1", "203.0.113.9:27015")
	if list, all = round(); len(list) != 1 || !slices.Contains(all, "source 203.0.113.9:27015") || slices.Contains(all, "source 203.0.113.1:27015") {
		t.Errorf("%+v, asked %v", list, all)
	}
}

func TestPorts(t *testing.T) {
	var s core.Server
	for _, p := range []string{"10.0.0.1:1", "203.0.113.1:1", "203.0.113.2:1", "10.0.0.1:2", "10.0.0.1:3", "10.0.0.1:4", "10.0.0.1:5", "203.0.113.1:4"} {
		s.Endpoints = append(s.Endpoints, netip.MustParseAddrPort(p))
	}
	if got := len(ports(s)); got != 6 {
		t.Errorf("%d addresses: %v", got, ports(s))
	}
}
