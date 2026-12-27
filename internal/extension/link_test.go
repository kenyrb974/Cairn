package extension

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// links keeps what is asked. The console, which checks the owner, has tests of
// its own: here only what an extension may name counts.
type links struct {
	mu   sync.Mutex
	list []store.NetLink
}

func (k *links) Link(_ context.Context, l store.NetLink) (protocol.ServerLink, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !slices.ContainsFunc(k.list, func(x store.NetLink) bool { return x.Key() == l.Key() }) {
		k.list = append(k.list, l)
	}
	return protocol.ServerLink{State: protocol.LinkOpen}, nil
}

func (k *links) Unlink(_ context.Context, l store.NetLink) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.list = slices.DeleteFunc(k.list, func(x store.NetLink) bool { return x.Key() == l.Key() })
	return nil
}

func (k *links) Links(_ context.Context, id string) (out []protocol.ServerLink, _ error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, l := range k.list {
		if l.Extension == id {
			out = append(out, protocol.ServerLink{From: l.From.String(), To: l.To.String(), Port: l.Port, Protocol: l.Protocol, State: protocol.LinkOpen})
		}
	}
	return out, nil
}

func TestLink(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	k := &links{}
	b.sup.Linker = k
	b.networked()
	id := b.running("", perms(PermInfra, PermServerLink))
	link := func(p protocol.LinkParams) string {
		t.Helper()
		raw, _ := json.Marshal(p)
		return b.ask(id, "call", protocol.MethodLink+" "+string(raw))
	}
	const one, two = "pterodactyl:eu:1", "pterodactyl:eu:2"
	good := protocol.LinkParams{From: one, To: two, Port: 25565}
	for range 2 {
		if got := link(good); !strings.Contains(got, `"state":"open"`) || !strings.Contains(got, `"protocol":"tcp"`) {
			t.Fatal(got)
		}
	}
	if len(k.list) != 1 || k.list[0].Extension != id || k.list[0].CreatedBy != "extension:"+id {
		t.Errorf("%+v", k.list)
	}
	if got := b.ask(id, "call", protocol.MethodLinks+" {}"); !strings.Contains(got, one) || !strings.Contains(got, two) {
		t.Error(got)
	}
	for name, c := range map[string]struct {
		p    protocol.LinkParams
		code int
	}{
		"no port":       {protocol.LinkParams{From: one, To: two}, protocol.CodeInvalidParams},
		"icmp":          {protocol.LinkParams{From: one, To: two, Port: 1, Protocol: "icmp"}, protocol.CodeInvalidParams},
		"to itself":     {protocol.LinkParams{From: one, To: one, Port: 1}, protocol.CodeNotFound},
		"unknown":       {protocol.LinkParams{From: one, To: "pterodactyl:eu:404", Port: 1}, protocol.CodeNotFound},
		"an address":    {protocol.LinkParams{From: one, To: "10.20.0.2", Port: 1}, protocol.CodeNotFound},
		"of a customer": {protocol.LinkParams{From: tenant.ID("clientxcms:main:101"), To: two, Port: 1}, protocol.CodeNotFound},
	} {
		if got := link(c.p); !strings.Contains(got, fmt.Sprintf("(%d)", c.code)) {
			t.Errorf("%s: %s", name, got)
		}
	}
	good.Remove = true
	if got := link(good); !strings.Contains(got, `"state":"closed"`) || len(k.list) != 0 {
		t.Errorf("%s %v", got, k.list)
	}
	b.sup.Linker = nil
	good.Remove = false
	if got := link(good); !strings.Contains(got, fmt.Sprintf("(%d)", protocol.CodeUnavailable)) {
		t.Error(got)
	}
}

func TestCustomersLink(t *testing.T) {
	t.Parallel()
	needSandbox(t)
	b := newBench(t, fast)
	k := &links{}
	b.sup.Linker = k
	b.customers()
	inv, err := b.st.LatestInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	next, proxy := *inv, core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "3"}
	service := core.SourceRef{System: "clientxcms", Instance: "main", ID: "104"}
	next.CollectedAt = time.Now()
	next.Servers = append(slices.Clone(inv.Servers), core.Server{Ref: proxy, Name: "proxy"})
	next.Services = append(slices.Clone(inv.Services), core.Service{Ref: service, CustomerID: "7", Name: "svc-proxy", Status: core.StatusActive})
	next.Links = append(slices.Clone(inv.Links), core.Link{Service: service, Server: proxy, Method: core.LinkExternalID})
	if err := b.st.SaveInventory(t.Context(), &next); err != nil {
		t.Fatal(err)
	}
	id := b.running("entries", perms(PermServerLink), forms)
	b.until("the page", func() bool { return len(b.pages(alice)) == 1 })
	// Already there, for Bob: Alice is not told.
	bobs := store.NewNetLink(core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "2"}, core.SourceRef{System: "pterodactyl", Instance: "eu", ID: "9"}, 1, "tcp", "", time.Now())
	bobs.Extension = id
	k.list = append(k.list, bobs)
	no := fmt.Sprintf(" ,%d", protocol.CodeNotFound)
	if e := b.send(id, alice, "order", order("link|"+tenant.ID("clientxcms:main:102"))); e.Message != "open,0"+strings.Repeat(no, 4)+" list=1,true" {
		t.Fatalf("%+v", e)
	}
	if len(k.list) != 2 {
		t.Errorf("%+v", k.list)
	}
}
