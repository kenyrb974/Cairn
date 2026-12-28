package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/gamequery"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// games answers for the servers, and remembers who was asked.
type games struct {
	mu    sync.Mutex
	asked []string
}

func (g *games) ask(_ context.Context, how string, a netip.AddrPort) (gamequery.Answer, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, how+" "+a.String())
	switch {
	case a.Addr().Is4() && a.Addr().IsPrivate() && a.Port() == 25565:
		return gamequery.Answer{Players: 3, Max: 20}, nil
	case a.Port() == 25565:
		return gamequery.Answer{}, context.DeadlineExceeded
	}
	return gamequery.Answer{}, syscall.ECONNREFUSED
}

func (g *games) list() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.asked)
}

// networked: Alice and Bob each have a server with addresses, and there is
// one an extension brought.
func (b *bench) networked() {
	b.t.Helper()
	b.customers()
	inv, err := b.st.LatestInventory(b.t.Context())
	if err != nil {
		b.t.Fatal(err)
	}
	next := *inv
	next.CollectedAt = time.Now()
	next.Servers = slices.Clone(inv.Servers)
	at := func(list ...string) (out []netip.AddrPort) {
		for _, x := range list {
			out = append(out, netip.MustParseAddrPort(x))
		}
		return out
	}
	next.Servers[0].Endpoints = at("203.0.113.1:25565", "10.20.0.1:25565", "10.20.0.1:19132", "192.168.7.1:25565")
	next.Servers[1].Endpoints = at("10.20.0.2:25565", "127.0.0.1:27017")
	next.Servers = append(next.Servers, core.Server{Ref: core.SourceRef{System: core.SystemExtension, Instance: "org.exemple.x", ID: "1"}, Name: "lent", Endpoints: at("10.0.0.1:22")})
	if err := b.st.SaveInventory(b.t.Context(), &next); err != nil {
		b.t.Fatal(err)
	}
}

func TestProbe(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	g := &games{}
	b.sup.askGame = g.ask
	b.networked()
	id := b.running("", perms(PermInfra, PermProbe))
	probe := func(p protocol.ProbeParams) string {
		t.Helper()
		raw, _ := json.Marshal(p)
		return b.ask(id, "call", protocol.MethodProbe+" "+string(raw))
	}
	const alpha, theirs = "pterodactyl:eu:1", "pterodactyl:eu:2"
	if got := probe(protocol.ProbeParams{Target: alpha, Protocol: protocol.ProbeMinecraft}); !strings.Contains(got, `"up":true`) || !strings.Contains(got, `"players":3`) || !strings.Contains(got, `"port":25565`) {
		t.Errorf("the main port: %s", got)
	}
	if got := g.list(); len(got) != maxProbed {
		t.Errorf("asked: %v", got)
	}
	if got := probe(protocol.ProbeParams{Target: alpha, Port: 19132, Protocol: protocol.ProbeTCP}); !strings.Contains(got, `"up":false`) || !strings.Contains(got, `"why":"refused"`) || strings.Contains(got, "10.20") {
		t.Errorf("another port: %s", got)
	}
	before := len(g.list())
	for name, c := range map[string]struct {
		p    protocol.ProbeParams
		code int
	}{
		"port of nobody":        {protocol.ProbeParams{Target: alpha, Port: 22, Protocol: protocol.ProbeTCP}, protocol.CodeNotFound},
		"the machine of Cairn":  {protocol.ProbeParams{Target: theirs, Port: 27017, Protocol: protocol.ProbeTCP}, protocol.CodeNotFound},
		"an address":            {protocol.ProbeParams{Target: "10.20.0.1", Port: 25565, Protocol: protocol.ProbeTCP}, protocol.CodeNotFound},
		"nothing":               {protocol.ProbeParams{Protocol: protocol.ProbeTCP}, protocol.CodeNotFound},
		"protocol":              {protocol.ProbeParams{Target: alpha, Protocol: "http"}, protocol.CodeInvalidParams},
		"server of its own":     {protocol.ProbeParams{Target: "extension:org.exemple.x:1", Port: 22, Protocol: protocol.ProbeTCP}, protocol.CodeNotFound},
		"service of a customer": {protocol.ProbeParams{Target: tenant.ID("clientxcms:main:101"), Protocol: protocol.ProbeTCP}, protocol.CodeNotFound},
	} {
		if got := probe(c.p); !strings.Contains(got, fmt.Sprintf("(%d)", c.code)) {
			t.Errorf("%s: %s", name, got)
		}
	}
	if n := len(g.list()); n != before {
		t.Errorf("a refusal reached %v", g.list()[before:])
	}
	b.freeze()
	limited := false
	for range int(probeBurst) + 1 {
		limited = limited || strings.Contains(probe(protocol.ProbeParams{Target: theirs, Protocol: protocol.ProbeTCP}), fmt.Sprint(protocol.CodeRateLimited))
	}
	if !limited {
		t.Error("no limit")
	}
}

func TestProbeForbidden(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	g := &games{}
	b.sup.askGame = g.ask
	b.networked()
	id := b.running("", perms(PermProbe)) // cannot see the servers
	if got := b.ask(id, "call", protocol.MethodProbe+` {"target":"pterodactyl:eu:1","protocol":"tcp"}`); !strings.Contains(got, fmt.Sprint(protocol.CodeForbidden)) || len(g.list()) != 0 {
		t.Errorf("without the servers: %s", got)
	}
}

func TestCustomersProbe(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	g := &games{}
	b.sup.askGame = g.ask
	b.networked()
	id := b.running("entries", perms(PermProbe), forms)
	b.until("the page", func() bool { return len(b.pages(alice)) == 1 })
	refused := fmt.Sprintf("false,0,%d", protocol.CodeNotFound)
	what := "probe|" + tenant.ID("clientxcms:main:102") // of Bob
	if e := b.send(id, alice, "order", order(what)); e.Message != "true,3,0 "+refused+" "+refused {
		t.Fatalf("%+v", e)
	}
	for _, a := range g.list() {
		if strings.Contains(a, "10.20.0.2") {
			t.Errorf("Alice reached the server of Bob: %s", a)
		}
	}
	b.freeze()
	limit := fmt.Sprintf("false,0,%d", protocol.CodeRateLimited)
	limited := false
	for range int(customerProbeBurst) + 1 {
		limited = limited || strings.HasPrefix(b.send(id, alice, "order", order(what)).Message, limit)
	}
	if !limited {
		t.Error("no limit for Alice")
	}
	if e := b.send(id, bob, "order", order(what)); !strings.HasPrefix(e.Message, "true,3,0") {
		t.Errorf("Bob pays for Alice: %+v", e)
	}
}

func TestPortsAndPrivateAddresses(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	b.networked()
	id := b.running("", perms(PermPrivate), portalPage)
	of := func(customer string) (out protocol.PortalService) {
		t.Helper()
		pages := b.pages(customer)
		if len(pages) == 0 {
			return out
		}
		var got protocol.PortalParams
		if err := json.Unmarshal([]byte(pages[0].Views["fr"].Blocks[0].Text), &got); err != nil {
			t.Fatal(err)
		}
		return got.Customer.Services[0]
	}
	b.until("the ports", func() bool { return len(of(alice).Ports) > 0 })
	if s := of(alice); !slices.Equal(s.Ports, []uint16{25565, 19132}) || s.Private != nil {
		t.Errorf("before any range: %+v", s)
	}
	for _, bad := range [][]string{{"203.0.113.0/24"}, {"0.0.0.0/0"}, {"10.0.0.0/7"}, {"127.0.0.0/8"}, {"169.254.0.0/16"}, {"10.20.0.1"}, {"x"}, slices.Repeat([]string{"10.0.0.0/8"}, maxNetworks+1)} {
		if err := b.a.SetNetworks(t.Context(), "keny", id, bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if err := b.a.SetNetworks(t.Context(), "keny", id, []string{"10.20.0.7/16", "10.20.0.0/16"}); err != nil {
		t.Fatal(err)
	}
	if e, _ := b.st.ExtensionByID(t.Context(), id); !slices.Equal(e.Networks, []string{"10.20.0.0/16"}) {
		t.Errorf("saved: %v", e.Networks)
	}
	b.until("the private addresses", func() bool { return len(of(alice).Private) > 0 && len(of(bob).Private) > 0 })
	if s := of(alice); !slices.Equal(s.Private, []string{"10.20.0.1:25565", "10.20.0.1:19132"}) || slices.ContainsFunc(s.Addresses, func(a string) bool { return strings.HasPrefix(a, "10.") }) {
		t.Errorf("Alice: %+v", s)
	}
	if s := of(bob); !slices.Equal(s.Private, []string{"10.20.0.2:25565"}) {
		t.Errorf("Bob: %+v", s)
	}
	if err := b.a.SetNetworks(t.Context(), "keny", id, nil); err != nil {
		t.Fatal(err)
	}
	b.until("no private address", func() bool { return of(alice).Private == nil })
}

func TestNetworksForbidden(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	id := b.running("", portalPage)
	if err := b.a.SetNetworks(t.Context(), "keny", id, []string{"10.0.0.0/8"}); err == nil {
		t.Error("ranges for an extension that did not ask")
	}
}

func TestWhyNot(t *testing.T) {
	for want, err := range map[string]error{"refused": fmt.Errorf("read: %w", syscall.ECONNREFUSED), "timeout": context.DeadlineExceeded, "answer": errors.New("what is this")} {
		if got := whyNot(err); got != want {
			t.Errorf("%v: %s", err, got)
		}
	}
}
