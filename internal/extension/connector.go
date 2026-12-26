package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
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
}

// Power restarts the servers of an extension. Whether it runs and may do so
// is looked at with each order.
func (s *Supervisor) Power(id string) interface {
	core.ServerReader
	core.Restarter
} {
	return &connector{s, id, PermRestart}
}

// Vault works on the backups of a server an extension brought.
func (s *Supervisor) Vault(server core.SourceRef) core.Vault {
	return &vault{connector{s, server.Instance, PermVault}, server.ID}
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
			out[core.SystemExtension+":"+id] = &connector{s, id, PermUsage}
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
	if !ses.can(c.perm) || !ses.can(PermProvide) {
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
	out := core.PlaceState{Power: st.Power, Busy: st.Busy || st.Suspended, Snapshots: unknownSpace}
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

// refresh reads the list again, so that a new backup shows without waiting.
func (v *vault) refresh(ctx context.Context) {
	if ses := v.s.session(v.id); ses != nil {
		if err := ses.collect(ctx); err != nil && ctx.Err() == nil {
			ses.r.log.add(v.s.Now(), "cairn", "liste non lue : "+err.Error())
		}
	}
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
		x := core.Usage{At: u.At, CPU: u.CPU, MemUsed: u.MemoryUsed, MemTotal: u.MemoryTotal, DiskUsed: u.DiskUsed, DiskTotal: u.DiskTotal, NetInTotal: u.NetIn, NetOutTotal: u.NetOut}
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
