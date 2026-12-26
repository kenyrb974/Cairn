package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// An extension may bring servers and machines of a system Cairn does not
// know. Only `cairn web` runs extensions, but several commands save an
// inventory: what the extension gives is therefore checked and stored, and
// every command reads that copy.

const (
	maxCollected = 5000 // servers, and as many machines
	maxIPs       = 64
	// staleSource: after that, its objects are no longer believed.
	staleSource = 30 * time.Minute
	// freshWait: right after a start, the first answer is on its way.
	freshWait = 15 * time.Second
)

var nativeRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@-]{0,99}$`)

// collected turns the answer into objects of the inventory, or refuses it
// whole: half a list would look like servers that disappeared.
func collected(id string, c *protocol.Collected) (*core.Partial, error) {
	if len(c.Servers) > maxCollected || len(c.Nodes) > maxCollected {
		return nil, fmt.Errorf("plus de %d serveurs ou machines", maxCollected)
	}
	ref := func(native string) core.SourceRef {
		return core.SourceRef{System: core.SystemExtension, Instance: id, ID: native}
	}
	check := func(seen map[string]bool, what, native, name string) error {
		switch {
		case !nativeRE.MatchString(native):
			return fmt.Errorf("%s : identifiant %q invalide", what, cut(native, 60))
		case seen[native]:
			return fmt.Errorf("%s %q en double", what, native)
		case strings.TrimSpace(name) == "":
			return fmt.Errorf("%s %q sans nom", what, native)
		}
		seen[native] = true
		return nil
	}
	p, nodes, servers := &core.Partial{}, map[string]bool{}, map[string]bool{}
	for _, n := range c.Nodes {
		if err := check(nodes, "machine", n.ID, n.Name); err != nil {
			return nil, err
		}
		if n.Status != "" && n.Status != "online" && n.Status != "offline" {
			return nil, fmt.Errorf("machine %q : status attendu online ou offline", n.ID)
		}
		p.Nodes = append(p.Nodes, core.Node{Ref: ref(n.ID), Name: cut(n.Name, 120), FQDN: cut(n.FQDN, 253), Status: n.Status, Maintenance: n.Maintenance})
	}
	for _, s := range c.Servers {
		if err := check(servers, "serveur", s.ID, s.Name); err != nil {
			return nil, err
		}
		if s.NodeID != "" && !nodes[s.NodeID] {
			return nil, fmt.Errorf("serveur %q : machine %q inconnue", s.ID, cut(s.NodeID, 60))
		}
		if len(s.IPs) > maxIPs {
			return nil, fmt.Errorf("serveur %q : plus de %d adresses", s.ID, maxIPs)
		}
		out := core.Server{Ref: ref(s.ID), Name: cut(s.Name, 120), NodeID: s.NodeID, Suspended: s.Suspended}
		for _, raw := range s.IPs {
			ip, err := netip.ParseAddr(raw)
			if err != nil || ip.Zone() != "" {
				return nil, fmt.Errorf("serveur %q : adresse IP %q invalide", s.ID, cut(raw, 60))
			}
			if ip = ip.Unmap(); !slices.Contains(out.IPs, ip) {
				out.IPs = append(out.IPs, ip)
			}
		}
		p.Servers = append(p.Servers, out)
	}
	return p, nil
}

// readSource asks for the objects from time to time, and stores them.
func (ses *session) readSource(ctx context.Context) {
	if !ses.can(PermProvide) {
		return
	}
	s := ses.r.s
	for {
		if err := ses.collect(ctx); err != nil && ctx.Err() == nil {
			ses.r.log.add(s.Now(), "cairn", "serveurs et machines non lus : "+err.Error())
		}
		if !pause(ctx, s.Timing.Source) {
			return
		}
	}
}

func (ses *session) collect(ctx context.Context) error {
	c, cancel := context.WithTimeout(ctx, collectTimeout)
	defer cancel()
	var got protocol.Collected
	if err := ses.conn.call(c, protocol.MethodCollect, struct{}{}, &got); err != nil {
		return err
	}
	if _, err := collected(ses.r.ext.ID, &got); err != nil {
		return err
	}
	raw, err := json.Marshal(got)
	if err != nil {
		return err
	}
	return ses.r.s.Store.SetExtensionObjects(c, store.ExtensionObjects{ID: ses.r.ext.ID, At: ses.r.s.Now().UTC(), Objects: string(raw)})
}

const collectTimeout = time.Minute

// provides: this extension is a source of the inventory now.
func provides(e store.Extension) bool {
	if !e.Enabled || e.RevokedAt != nil || !slices.Contains(e.Granted, PermProvide) {
		return false
	}
	m, err := ManifestOf(e, e.Version)
	return err == nil && slices.Contains(m.Permissions, PermProvide)
}

// Sources are the extensions that bring servers and machines, as sources of
// the inventory. One that was stopped is no longer a source: its servers
// leave without being reported as deleted.
func Sources(ctx context.Context, st store.ExtensionStore) []core.Collector {
	list, err := st.Extensions(ctx)
	if err != nil {
		return []core.Collector{&source{id: "extensions", err: err}}
	}
	var out []core.Collector
	for _, e := range list {
		if provides(e) {
			out = append(out, &source{id: e.ID, st: st, wait: freshWait})
		}
	}
	return out
}

type source struct {
	id   string
	st   store.ExtensionStore
	wait time.Duration
	err  error
}

func (s *source) Name() string    { return s.id }
func (s *source) System() string  { return core.SystemExtension }
func (s *source) Kind() core.Kind { return core.KindPanel }

func (s *source) Collect(ctx context.Context) (*core.Partial, error) {
	if s.err != nil {
		return nil, s.err
	}
	end := time.Now().Add(s.wait)
	for {
		o, err := s.st.ExtensionObjects(ctx, s.id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if err == nil && time.Since(o.At) < staleSource {
			var c protocol.Collected
			if err := json.Unmarshal([]byte(o.Objects), &c); err != nil {
				return nil, err
			}
			return collected(s.id, &c)
		}
		if time.Now().After(end) || !pause(ctx, 500*time.Millisecond) {
			if err != nil {
				return nil, errors.New("cette extension n'a encore rien envoyé : regarde son journal")
			}
			return nil, fmt.Errorf("cette extension n'a rien envoyé depuis le %s UTC : regarde son journal", o.At.UTC().Format("02/01/2006 15:04"))
		}
	}
}
