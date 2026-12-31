package extension

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/gamequery"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// What an extension learns of the network of a server: its ports, its private
// addresses where an administrator allows it, and whether it answers. It
// names a server and one of its ports, never an address.

const (
	maxNetworks = 10
	probeRate   = 1.0 // per second, for the main program
	probeBurst  = 30.0
	// A customer who tries again and again gets one answer every ten seconds.
	customerProbeRate  = 0.1
	customerProbeBurst = 6.0
	// maxProbed: the same port on the address of the panel and on its alias.
	maxProbed = 2
)

type askGame func(ctx context.Context, how string, addr netip.AddrPort) (gamequery.Answer, error)

func ask(ctx context.Context, how string, addr netip.AddrPort) (gamequery.Answer, error) {
	if how == protocol.ProbeTCP {
		return gamequery.Answer{}, gamequery.Open(ctx, addr)
	}
	return gamequery.Ask(ctx, gamequery.Protocol(how), addr)
}

var probeWays = []string{protocol.ProbeMinecraft, protocol.ProbeBedrock, protocol.ProbeSource, protocol.ProbeFiveM, protocol.ProbeTCP}

func serverIn(inv *core.Inventory, ref string) (core.Server, bool) {
	i := slices.IndexFunc(inv.Servers, func(s core.Server) bool { return s.Ref.String() == ref })
	if ref == "" || i < 0 {
		return core.Server{}, false
	}
	return inv.Servers[i], true
}

func (ses *session) probe(ctx context.Context, p protocol.ProbeParams) (any, *protocol.Error) {
	s := ses.r.s
	if !slices.Contains(probeWays, p.Protocol) {
		return nil, fail(protocol.CodeInvalidParams, "protocol: "+strings.Join(probeWays, ", "))
	}
	if s.Demo {
		return nil, fail(protocol.CodeUnavailable, "the servers of the demonstration do not exist")
	}
	ref, rate, burst := p.Target, probeRate, probeBurst
	gone := fail(protocol.CodeNotFound, "target: not in the inventory")
	inv, err := s.inventory(ctx)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	if ses.customer != "" {
		view := ses.view.Load()
		if view == nil {
			return nil, gone
		}
		if !ses.sender.Can(tenant.SecServices) {
			return nil, fail(protocol.CodeForbidden, "this collaborator may not see the services of the customer")
		}
		ref, rate, burst = view.ServerOf(inv, p.Target), customerProbeRate, customerProbeBurst
	} else if !ses.can(PermInfra) {
		return nil, ses.forbidden(PermInfra)
	}
	// The addresses of a server an extension brought are only its word: they
	// could name any machine of the network.
	srv, ok := serverIn(inv, ref)
	if !ok || srv.Ref.System == core.SystemExtension {
		return nil, gone
	}
	if p.Port == 0 && len(srv.Endpoints) > 0 {
		p.Port = srv.Endpoints[0].Port()
	}
	var addrs []netip.AddrPort
	for _, ep := range srv.Endpoints {
		if ep.Port() == p.Port && gamequery.Allowed(ep) && !slices.Contains(addrs, ep) && len(addrs) < maxProbed {
			addrs = append(addrs, ep)
		}
	}
	if len(addrs) == 0 {
		return nil, fail(protocol.CodeNotFound, "port: not one of this server")
	}
	b, _ := s.probes.LoadOrStore([2]string{ses.r.ext.ID, ses.customer}, newBucket(rate, burst))
	if !b.(*bucket).take(s.Now()) {
		return nil, fail(protocol.CodeRateLimited, "too many tests: wait a few seconds")
	}
	game := s.askGame
	if game == nil {
		game = ask
	}
	return probeAll(ctx, game, p, addrs), nil
}

// probeAll asks at each address at once: one that answers is enough.
func probeAll(ctx context.Context, game askGame, p protocol.ProbeParams, addrs []netip.AddrPort) protocol.ProbeResult {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type answer struct {
		gamequery.Answer
		err  error
		took time.Duration
	}
	got := make(chan answer, len(addrs))
	for _, a := range addrs {
		go func() {
			start := time.Now()
			g, err := game(ctx, p.Protocol, a)
			got <- answer{g, err, time.Since(start)}
		}()
	}
	out := protocol.ProbeResult{Port: p.Port}
	for range addrs {
		a := <-got
		if a.err == nil {
			return protocol.ProbeResult{Up: true, Port: p.Port, Milliseconds: a.took.Milliseconds(), Players: a.Players, MaxPlayers: a.Max}
		}
		// The most telling reason: something is there, but not this.
		if why := whyNot(a.err); out.Why == "" || slices.Index(reasons, why) < slices.Index(reasons, out.Why) {
			out.Why = why
		}
	}
	return out
}

var reasons = []string{"answer", "refused", "timeout", "unreachable"}

// whyNot never repeats the error: it names the address.
func whyNot(err error) string {
	var op *net.OpError
	switch {
	case errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.Errno(10061)): // that of Windows
		return "refused"
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) || errors.As(err, &op) && op.Timeout():
		return "timeout"
	case errors.As(err, &op) && op.Op == "dial":
		return "unreachable"
	}
	return "answer"
}

// customerOf is what an extension receives of a customer: what they see in
// the portal, and the network of the servers that are surely theirs alone.
func (s *Supervisor) customerOf(ctx context.Context, e store.Extension, view *tenant.View, ref string) (protocol.PortalCustomer, error) {
	out := view.Protocol(ref)
	inv, err := s.inventory(ctx)
	if err != nil {
		return out, err
	}
	inv = inv.Known()
	var ranges []netip.Prefix
	if MayShowPrivate(e) {
		for _, n := range e.Networks {
			if p, err := netip.ParsePrefix(n); err == nil {
				ranges = append(ranges, p)
			}
		}
	}
	for i := range out.Services {
		p := &out.Services[i]
		srv, ok := serverIn(inv, view.ServerOf(inv, p.ID))
		if !ok {
			continue
		}
		for _, ep := range srv.Endpoints {
			if !slices.Contains(p.Ports, ep.Port()) {
				p.Ports = append(p.Ports, ep.Port())
			}
			if slices.ContainsFunc(ranges, func(r netip.Prefix) bool { return r.Contains(ep.Addr().Unmap()) }) {
				p.Private = append(p.Private, ep.String())
			}
		}
	}
	return out, nil
}

// MayShowPrivate reports whether ranges of private addresses can be chosen
// for an extension.
func MayShowPrivate(e store.Extension) bool { return slices.Contains(e.Granted, PermPrivate) }

// privateSpace: a range outside of it has nothing to hide, or leads to the
// machine of Cairn.
var privateSpace = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fc00::/7")}

// SetNetworks chooses the private ranges whose addresses an extension may
// show to the customer of a server.
func (a *Admin) SetNetworks(ctx context.Context, actor, id string, networks []string) error {
	if len(networks) > maxNetworks {
		return fmt.Errorf("%d plages au plus", maxNetworks)
	}
	var clean []string
	for _, n := range networks {
		p, err := netip.ParsePrefix(n)
		if err != nil {
			return fmt.Errorf("plage %q : attendu par exemple 10.20.0.0/16", cut(n, 60))
		}
		p = p.Masked()
		if !slices.ContainsFunc(privateSpace, func(x netip.Prefix) bool { return x.Bits() <= p.Bits() && x.Contains(p.Addr()) }) {
			return fmt.Errorf("plage %q : elle n'est pas privée", cut(n, 60))
		}
		if !slices.Contains(clean, p.String()) {
			clean = append(clean, p.String())
		}
	}
	detail := "aucune"
	if len(clean) > 0 {
		detail = strings.Join(clean, ", ")
	}
	return a.audited(ctx, actor, "networks", id, cut(detail, 300), func() error {
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error {
			if len(clean) > 0 && !MayShowPrivate(*e) {
				return errors.New("cette extension n'a pas la permission de voir des adresses privées")
			}
			e.Networks = clean
			return nil
		})
		return err
	})
}
