package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// An extension may also act on the servers it brings, and measure them.
// Cairn decides, on the order of a person, through the same path as for a
// panel: reservation, intent written before, state read again after. The
// extension only carries the order to its own system, for its own servers.

const (
	askTimeout   = 30 * time.Second
	maxStates    = 5000 // backups named by a state
	maxLink      = 4096 // a signed address may be long
	usageTooOld  = 15 * time.Minute
	unknownSpace = 1 << 20 // backups left when there is no limit
)

// connector is what one extension can do on its servers.
type connector struct {
	s    *Supervisor
	id   string
	perm string // what lets it do so
	with string // what lets it bring what it acts on
}

// Power restarts the servers of an extension. Whether it runs and may do so
// is looked at with each order.
func (s *Supervisor) Power(id string) interface {
	core.ServerReader
	core.Restarter
} {
	return &connector{s, id, PermRestart, PermProvide}
}

// Vault works on the backups of a server an extension brought.
func (s *Supervisor) Vault(server core.SourceRef) core.Vault {
	return &vault{connector{s, server.Instance, PermVault, PermProvide}, server.ID}
}

// Records changes where the records of an extension lead, by the instance they
// have in the inventory. false when it may not.
func (s *Supervisor) Records(instance string) (core.RecordEditor, bool) {
	id := strings.TrimSuffix(instance, domainsSource)
	ses := s.session(id)
	if ses == nil || !ses.can(PermRecords) || !ses.can(PermDomains) {
		return nil, false
	}
	return &records{connector{s, id, PermRecords, PermDomains}}, true
}

// Billing suspends the services of an extension, by the instance they have in
// the inventory. false when it may not.
func (s *Supervisor) Billing(instance string) (any, bool) {
	id := strings.TrimSuffix(instance, billingSource)
	ses := s.session(id)
	if ses == nil || !ses.can(PermSuspend) || !ses.can(PermBilling) {
		return nil, false
	}
	return &billing{connector{s, id, PermSuspend, PermBilling}}, true
}

// Meters are the extensions that measure what they bring.
func (s *Supervisor) Meters() map[string]core.Meter {
	s.init()
	s.mu.Lock()
	ids := make([]string, 0, len(s.runners))
	for id := range s.runners {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	out := map[string]core.Meter{}
	for _, id := range ids {
		if ses := s.session(id); ses != nil && ses.can(PermUsage) && ses.can(PermProvide) {
			out[core.SystemExtension+":"+id] = &connector{s, id, PermUsage, PermProvide}
		}
	}
	return out
}

// ask sends an order to the program running now. The permission is looked at
// each time: it may have been taken back since.
func (c *connector) ask(ctx context.Context, method string, params, out any) error {
	ses := c.s.session(c.id)
	if ses == nil {
		return &core.Refusal{Reason: ErrNotRunning.Error()}
	}
	if !ses.can(c.perm) || !ses.can(c.with) {
		return &core.Refusal{Reason: "cette extension n'a pas la permission " + c.perm}
	}
	err := ses.conn.call(ctx, method, params, out)
	var said *protocol.Error
	if !errors.As(err, &said) {
		return err
	}
	text := cut(said.Message, 300)
	if said.Code == protocol.CodeRefused || said.Code == protocol.CodeUnknownMethod {
		return &core.Refusal{Reason: text}
	}
	return fmt.Errorf("%w: %s", core.ErrFailedThere, text)
}

// brought reads what the extension last listed.
func (c *connector) brought(ctx context.Context) (*core.Partial, error) {
	ses := c.s.session(c.id)
	if ses == nil {
		return nil, ErrNotRunning
	}
	o, err := c.s.Store.ExtensionObjects(ctx, c.id)
	if err != nil {
		return nil, err
	}
	var got protocol.Collected
	if err := json.Unmarshal([]byte(o.Objects), &got); err != nil {
		return nil, err
	}
	return collected(c.id, ses.granted, &got, c.s.Now())
}

func (c *connector) server(ctx context.Context, id string) (core.Server, error) {
	p, err := c.brought(ctx)
	if err != nil {
		return core.Server{}, err
	}
	i := slices.IndexFunc(p.Servers, func(s core.Server) bool { return s.Ref.ID == id })
	if i < 0 {
		return core.Server{}, errors.New("cette extension n'apporte plus ce serveur")
	}
	return p.Servers[i], nil
}

func (c *connector) state(ctx context.Context, id string) (*protocol.ServerState, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	var st protocol.ServerState
	if err := c.ask(ctx, protocol.MethodState, protocol.ServerParams{Server: id}, &st); err != nil {
		return nil, err
	}
	switch {
	case !slices.Contains([]string{"running", "starting", "stopping", "offline"}, st.Power):
		return nil, fmt.Errorf("power %q : attendu running, starting, stopping ou offline", cut(st.Power, 20))
	case st.UptimeSeconds < 0 || st.UptimeSeconds > math.MaxInt32:
		return nil, errors.New("uptime_seconds invalide")
	case len(st.Backups) > maxStates:
		return nil, fmt.Errorf("plus de %d sauvegardes", maxStates)
	case st.BackupsLeft != nil && *st.BackupsLeft < 0:
		return nil, errors.New("backups_left négatif")
	}
	return &st, nil
}

// Server is the server as listed, suspended or not as it is now.
func (c *connector) Server(ctx context.Context, id string) (core.Server, error) {
	srv, err := c.server(ctx, id)
	if err != nil {
		return core.Server{}, err
	}
	st, err := c.state(ctx, id)
	if err != nil {
		return core.Server{}, err
	}
	srv.Suspended = srv.Suspended || st.Suspended
	return srv, nil
}

func (c *connector) PowerState(ctx context.Context, srv core.Server) (core.PowerState, error) {
	st, err := c.state(ctx, srv.Ref.ID)
	if err != nil {
		return core.PowerState{}, err
	}
	return core.PowerState{State: st.Power, Uptime: time.Duration(st.UptimeSeconds) * time.Second}, nil
}

func (c *connector) Restart(ctx context.Context, srv core.Server) error {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	st, err := c.state(ctx, srv.Ref.ID)
	if err != nil {
		return &core.Refusal{Reason: err.Error()} // nothing was sent
	}
	if st.Busy || st.Suspended {
		return &core.Refusal{Reason: "le serveur est suspendu, en installation ou en restauration"}
	}
	return c.ask(ctx, protocol.MethodRestart, protocol.ServerParams{Server: srv.Ref.ID}, nil)
}

// vault is the backups of one server.
type vault struct {
	connector
	of string // the server
}

func (v *vault) State(ctx context.Context) (core.PlaceState, error) {
	if _, err := v.server(ctx, v.of); err != nil {
		return core.PlaceState{}, err
	}
	st, err := v.state(ctx, v.of)
	if err != nil {
		return core.PlaceState{}, err
	}
	if st.DiskUsed < 0 || st.DiskTotal < 0 || st.MaxUpload < 0 || st.Databases < 0 {
		return core.PlaceState{}, errors.New("taille ou nombre négatif dans l'état du serveur")
	}
	out := core.PlaceState{Power: st.Power, Busy: st.Busy || st.Suspended, Snapshots: unknownSpace,
		DiskUsed: st.DiskUsed, DiskTotal: st.DiskTotal, MaxPiece: st.MaxUpload, Databases: st.Databases}
	if st.BackupsLeft != nil {
		out.Snapshots = *st.BackupsLeft
	}
	return out, nil
}

// Snapshot waits for as long as ctx: the program may work for hours.
func (v *vault) Snapshot(ctx context.Context, name string) (string, error) {
	var made protocol.MadeBackup
	if err := v.ask(ctx, protocol.MethodBackupMake, protocol.BackupParams{Server: v.of, Name: name}, &made); err != nil {
		return "", err
	}
	if !nativeRE.MatchString(made.ID) {
		return "", fmt.Errorf("%w: identifiant de sauvegarde %q invalide", core.ErrUnconfirmed, cut(made.ID, 60))
	}
	v.refresh(ctx)
	return made.ID, nil
}

func (v *vault) HasSnapshot(ctx context.Context, id string) (bool, error) {
	st, err := v.state(ctx, v.of)
	if err != nil {
		return false, err
	}
	return slices.Contains(st.Backups, id), nil
}

func (v *vault) RestoreSnapshot(ctx context.Context, id string) error {
	return v.ask(ctx, protocol.MethodBackupBack, protocol.BackupParams{Server: v.of, Backup: id}, nil)
}

// SnapshotURL gives a customer an address the extension chose: only a host an
// administrator approved for it, never one it made up.
func (v *vault) SnapshotURL(ctx context.Context, id string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	var link protocol.BackupLink
	if err := v.ask(ctx, protocol.MethodBackupLink, protocol.BackupParams{Server: v.of, Backup: id}, &link); err != nil {
		return "", err
	}
	u, err := url.Parse(link.URL)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || len(link.URL) > maxLink {
		return "", errors.New("l'extension a donné une adresse de téléchargement invalide")
	}
	ses := v.s.session(v.id)
	if ses == nil {
		return "", ErrNotRunning
	}
	if _, ok := ses.allowed(link.URL); !ok {
		return "", fmt.Errorf("l'extension a donné une adresse de téléchargement chez %q, qui n'est ni dans ses permissions ni dans ses réglages", cut(u.Host, 100))
	}
	return link.URL, nil
}

// refresh reads the list again, so that a change shows without waiting.
func (c *connector) refresh(ctx context.Context) {
	if ses := c.s.session(c.id); ses != nil {
		if err := ses.collect(ctx); err != nil && ctx.Err() == nil {
			ses.r.log.add(c.s.Now(), "cairn", "liste non lue : "+err.Error())
		}
	}
}

// records are the DNS records an extension brought.
type records struct{ connector }

// find reads the list again, then tells where a record leads.
func (r *records) find(ctx context.Context, zone, id string) (typ, name string, v core.DNSValue, err error) {
	ses := r.s.session(r.id)
	if ses == nil {
		return "", "", v, ErrNotRunning
	}
	if err := ses.collect(ctx); err != nil {
		return "", "", v, err
	}
	p, err := r.brought(ctx)
	if err != nil {
		return "", "", v, err
	}
	names := map[string]string{} // of the zones, by id
	for _, z := range p.Zones {
		names[z.Ref.ID] = z.Name
	}
	for _, x := range p.IPs {
		if x.Ref.ID == id && x.Zone == names[zone] {
			typ = "A"
			if x.Addr.Is6() {
				typ = "AAAA"
			}
			return typ, x.Label, core.DNSValue{Target: x.Addr.String()}, nil
		}
	}
	for _, x := range p.Records {
		if x.Ref.ID == id && x.Zone == names[zone] {
			return x.Type, x.Name, core.DNSValue{Target: x.Target, Port: x.Port}, nil
		}
	}
	return "", "", v, core.ErrRecordChanged
}

func (r *records) SetRecord(ctx context.Context, zone, id string, from, to core.DNSValue) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	typ, name, now, err := r.find(ctx, zone, id)
	switch {
	case errors.Is(err, core.ErrRecordChanged) || err == nil && now != from:
		return core.ErrRecordChanged
	case err != nil:
		return &core.Refusal{Reason: err.Error()} // nothing was sent
	}
	target := func(v core.DNSValue) protocol.RecordTarget {
		return protocol.RecordTarget{Value: v.Target, Port: v.Port}
	}
	octx, stop := context.WithTimeout(ctx, askTimeout)
	defer stop()
	sent := r.ask(octx, protocol.MethodRecordSet, protocol.RecordParams{Record: id, Zone: zone, Type: typ, Name: name, From: target(from), To: target(to)}, nil)
	var no *core.Refusal
	if errors.As(sent, &no) {
		return sent
	}
	// What the list says now counts, not the answer.
	_, _, now, err = r.find(ctx, zone, id)
	switch {
	case err == nil && now == to:
		return nil
	case sent != nil:
		return sent
	case err != nil:
		return fmt.Errorf("%w: %w", core.ErrUnconfirmed, err)
	}
	return fmt.Errorf("%w: l'extension donne encore %s", core.ErrUnconfirmed, now)
}

// billing is the services an extension brought: an action.Billing.
type billing struct{ connector }

// Service is the service as listed, with its status now.
func (b *billing) Service(ctx context.Context, id string) (core.Service, error) {
	svc, err := b.service(ctx, id)
	if err != nil {
		return core.Service{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	var st protocol.ServiceState
	if err := b.ask(ctx, protocol.MethodService, protocol.ServiceParams{Service: id}, &st); err != nil {
		return core.Service{}, err
	}
	if !serviceStatus(st.Status) {
		return core.Service{}, fmt.Errorf("status %q : attendu active, suspended, expired, cancelled ou pending", cut(st.Status, 20))
	}
	svc.Status = core.ServiceStatus(st.Status)
	return svc, nil
}

func (b *billing) service(ctx context.Context, id string) (core.Service, error) {
	p, err := b.brought(ctx)
	if err != nil {
		return core.Service{}, err
	}
	i := slices.IndexFunc(p.Services, func(s core.Service) bool { return s.Ref.ID == id })
	if i < 0 {
		return core.Service{}, errors.New("cette extension n'apporte plus ce service")
	}
	return p.Services[i], nil
}

func (b *billing) order(ctx context.Context, method, id string) error {
	if _, err := b.service(ctx, id); err != nil {
		return &core.Refusal{Reason: err.Error()} // nothing was sent
	}
	octx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	err := b.ask(octx, method, protocol.ServiceParams{Service: id}, nil)
	if err == nil {
		b.refresh(ctx)
	}
	return err
}

func (b *billing) Suspend(ctx context.Context, id string) error {
	return b.order(ctx, protocol.MethodSuspend, id)
}

func (b *billing) Unsuspend(ctx context.Context, id string) error {
	return b.order(ctx, protocol.MethodUnsuspend, id)
}

// Usage keeps what the extension measured of its own servers and machines.
func (c *connector) Usage(ctx context.Context) ([]core.Usage, error) {
	p, err := c.brought(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil // it just started
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var got protocol.Usages
	if err := c.ask(ctx, protocol.MethodUsage, struct{}{}, &got); err != nil {
		return nil, err
	}
	nodes, servers := map[string]core.Node{}, map[string]core.Server{}
	for _, n := range p.Nodes {
		nodes[n.Ref.ID] = n
	}
	for _, s := range p.Servers {
		servers[s.Ref.ID] = s
	}
	now, seen := c.s.Now(), map[string]bool{}
	var out []core.Usage
	for _, u := range got.Usages {
		x := core.Usage{At: u.At, CPU: u.CPU, MemUsed: u.MemoryUsed, MemTotal: u.MemoryTotal, DiskUsed: u.DiskUsed, DiskTotal: u.DiskTotal, NetInTotal: u.NetIn, NetOutTotal: u.NetOut,
			Down: u.Off, Uptime: time.Duration(min(max(u.UptimeSeconds, -1), math.MaxInt32)) * time.Second}
		srv, isServer := servers[u.ServerID]
		node, isNode := nodes[u.NodeID]
		what := "s/" + u.ServerID
		switch {
		case isServer && u.NodeID == "":
			x.Ref, x.Name, x.Kind, x.Host = srv.Ref, srv.Name, core.UsageServer, nodes[srv.NodeID].Name
		case isNode && u.ServerID == "":
			x.Ref, x.Name, x.Kind, what = node.Ref, node.Name, core.UsageNode, "n/"+u.NodeID
		default: // gone since the last list
			continue
		}
		if seen[what] {
			return nil, fmt.Errorf("mesure en double : %s", cut(x.Name, 60))
		}
		seen[what] = true
		if err := plausible(x, now); err != nil {
			return nil, fmt.Errorf("mesure de %q : %w", cut(x.Name, 60), err)
		}
		out = append(out, x)
	}
	return out, nil
}

func plausible(u core.Usage, now time.Time) error {
	if u.CPU != nil && !(*u.CPU >= 0 && *u.CPU <= 64) { // also not a number
		return errors.New("cpu attendu entre 0 et 1")
	}
	for _, n := range []int64{u.MemUsed, u.MemTotal, u.DiskUsed, u.DiskTotal} {
		if n < 0 {
			return errors.New("valeur négative")
		}
	}
	if u.Uptime < 0 || u.Down && u.Uptime > 0 {
		return errors.New("uptime_seconds négatif, ou donné pour un serveur arrêté")
	}
	for _, n := range []*int64{u.NetInTotal, u.NetOutTotal} {
		if n != nil && *n < 0 {
			return errors.New("compteur négatif")
		}
	}
	if !u.At.IsZero() && (u.At.After(now.Add(time.Minute)) || now.Sub(u.At) > usageTooOld) {
		return errors.New("date trop ancienne ou dans le futur")
	}
	return nil
}
