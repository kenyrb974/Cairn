package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/agent"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
)

// The agents are programs installed on the machines that no connected
// system measures well (package agent). They send their figures here; the
// Recorder reads them like those of any other source.

const agentsPath = performancePath + "/agents"

// --- reports ------------------------------------------------------------------

// apiAgentReport takes the figures of one machine. The token says which one:
// the report cannot name another.
func (s *Server) apiAgentReport(w http.ResponseWriter, r *http.Request) {
	as, ok := s.Store.(store.AgentStore)
	if !ok {
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "ce stockage ne gère pas les agents")
		return
	}
	if !s.limiter.allow("ip:"+s.clientIP(r), s.Now()) {
		tooMany(w, r)
		return
	}
	raw, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, secret, parsed := store.ParseAgentToken(strings.TrimSpace(raw))
	if !found || !parsed {
		unauthorized(w, r, "jeton d'agent absent ou mal formé")
		return
	}
	a, err := as.AgentByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || err == nil && (!a.Matches(secret) || a.RevokedAt != nil) {
		unauthorized(w, r, "jeton d'agent invalide ou révoqué")
		return
	}
	if err != nil {
		s.agentDown(w, r, err)
		return
	}
	if !s.limiter.allow("agent:"+a.ID, s.Now()) {
		tooMany(w, r)
		return
	}
	var rep agent.Report
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, agent.MaxBytes)).Decode(&rep); err != nil {
		apiFail(w, r, http.StatusBadRequest, "bad_request", "relevé illisible ou trop gros")
		return
	}
	// The time is ours: the clock of the machine may be wrong.
	switch err := as.SaveReport(r.Context(), a.ID, rep.Clean(), s.Now().UTC().Truncate(time.Millisecond)); {
	case errors.Is(err, store.ErrNotFound):
		unauthorized(w, r, "jeton d'agent invalide ou révoqué")
	case err != nil:
		s.agentDown(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) agentDown(w http.ResponseWriter, r *http.Request, err error) {
	s.Logf("agents : %v", err)
	apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "relevé non enregistré")
}

// AgentMeter gives the last reports to the Recorder. Nil when the store
// keeps no agents.
func (s *Server) AgentMeter() core.Meter {
	if as, ok := s.Store.(store.AgentStore); ok {
		return agentMeter{as, s.Now}
	}
	return nil
}

type agentMeter struct {
	store store.AgentStore
	now   func() time.Time
}

func (m agentMeter) Usage(ctx context.Context) ([]core.Usage, error) {
	list, err := m.store.Agents(ctx)
	if err != nil {
		return nil, err
	}
	var out []core.Usage
	for _, a := range list {
		if m.now().Sub(a.SeenAt) > agent.Fresh {
			continue
		}
		r := a.Report
		u := core.Usage{Ref: a.Machine, Kind: a.Kind, Name: a.Name, At: a.SeenAt, CPU: r.CPU, MemUsed: r.MemUsed, MemTotal: r.MemTotal,
			NetIn: r.NetIn, NetOut: r.NetOut, CPUTemp: r.Hottest(agent.SensorCPU), DiskTemp: r.Hottest(agent.SensorDisk), Extra: true}
		var others []core.Usage
		for _, d := range r.Disks {
			if d.Mount == "/" {
				u.DiskUsed, u.DiskTotal = d.Used, d.Total
				continue
			}
			others = append(others, core.Usage{Ref: agentDiskRef(a.Machine, d.Mount), Kind: core.UsageStorage, Name: d.Mount, Host: a.Name,
				At: a.SeenAt, DiskUsed: d.Used, DiskTotal: d.Total, Extra: true})
		}
		out = append(append(out, u), others...)
	}
	return out, nil
}

// agentDiskRef follows the machine, not the agent: a new token does not
// start a new history.
func agentDiskRef(machine core.SourceRef, mount string) core.SourceRef {
	return core.SourceRef{System: "agent", Instance: machine.Instance, ID: machine.System + ":" + machine.ID + ":" + mount}
}

// --- silence -------------------------------------------------------------------

// silentWhat starts the key of the alert about an agent that went silent.
const silentWhat = "silent"

func silentSince(a store.Agent, now time.Time) bool {
	return !a.SeenAt.IsZero() && now.Sub(a.SeenAt) > agent.Silent
}

// agentAlerts adds the silent agents to what AlertUsage reports, and gives
// the active ones. ok is false when they could not be read: nothing can then
// be said of them.
func (s *Server) agentAlerts(ctx context.Context, current map[string]string) (active map[string]store.Agent, ok bool) {
	active = map[string]store.Agent{}
	as, has := s.Store.(store.AgentStore)
	if !has {
		return active, true
	}
	list, err := as.Agents(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.Logf("agents : %v", err)
		}
		return active, false
	}
	now := s.Now()
	if s.listening.IsZero() {
		s.listening = now
	}
	for _, a := range list {
		active[a.ID] = a
		// While Cairn was stopped, no agent could report.
		if silentSince(a, now) && now.Sub(s.listening) > agent.Silent {
			current[silentWhat+":"+a.ID] = fmt.Sprintf("%s : l'agent ne répond plus depuis le %s, la machine est peut-être arrêtée", a.Name, s.fmtTime(a.SeenAt, "02/01 à 15:04"))
		}
	}
	return active, true
}

// --- page -----------------------------------------------------------------------

type agentRow struct {
	store.Agent
	State, Tone       string
	Waiting           bool // nothing came yet
	CPUTemp, DiskTemp *float64
	Old               bool // not the version of the console
}

type agentGroup struct {
	Label    string
	Machines []option
}

type agentsData struct {
	Agents []agentRow
	Groups []agentGroup // machines without an agent
	Error  string
	URL    string // of this console
	Secure bool
}

func (s *Server) agentsView(r *http.Request, ix *index, problem string) (agentsData, error) {
	d := agentsData{Error: problem, Secure: s.secure(r)}
	d.URL = "http://" + r.Host + mountOf(r)
	if d.Secure {
		d.URL = "https://" + r.Host + mountOf(r)
	}
	as, ok := s.Store.(store.AgentStore)
	if !ok {
		return d, errors.New("no agent store")
	}
	list, err := as.Agents(r.Context())
	if err != nil {
		return d, err
	}
	taken := map[string]bool{}
	for _, a := range list {
		taken[a.Machine.String()] = true
		row := agentRow{Agent: a, State: "Reçu", Tone: "ok", CPUTemp: a.Report.Hottest(agent.SensorCPU), DiskTemp: a.Report.Hottest(agent.SensorDisk),
			Old: a.Report.Version != "" && a.Report.Version != s.Version}
		switch {
		case a.SeenAt.IsZero():
			row.State, row.Tone, row.Waiting = "En attente", "info", true
		case silentSince(a, s.Now()):
			row.State, row.Tone = "Ne répond plus", "bad"
		}
		d.Agents = append(d.Agents, row)
	}
	for _, g := range agentTargets(ix) {
		g.Machines = slices.DeleteFunc(g.Machines, func(o option) bool { return taken[o.Value] })
		if len(g.Machines) > 0 {
			d.Groups = append(d.Groups, g)
		}
	}
	return d, nil
}

func agentTargets(ix *index) []agentGroup {
	own, guests := agentGroup{Label: "Tes machines"}, agentGroup{Label: "Machines virtuelles et conteneurs"}
	for _, n := range ix.inv.Nodes {
		own.Machines = append(own.Machines, option{Value: n.Ref.String(), Label: firstNonEmpty(n.Name, n.FQDN, n.Ref.ID) + " · " + systemLabel(n.Ref.System)})
	}
	for _, v := range ix.inv.VMs {
		if !v.Template {
			guests.Machines = append(guests.Machines, option{Value: v.Ref.String(), Label: firstNonEmpty(v.Name, v.Ref.ID) + " · " + v.NodeName})
		}
	}
	for _, g := range []agentGroup{own, guests} {
		slices.SortStableFunc(g.Machines, func(a, b option) int { return cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)) })
	}
	return []agentGroup{own, guests}
}

// agentTarget finds a machine of the inventory by its reference.
func agentTarget(ix *index, ref string) (machine core.SourceRef, kind, name string, ok bool) {
	if n, ok := ix.nodes[ref]; ok {
		return n.Ref, core.UsageNode, firstNonEmpty(n.Name, n.FQDN, n.Ref.ID), true
	}
	for _, v := range ix.inv.VMs {
		if v.Ref.String() == ref && !v.Template {
			kind = core.UsageVM
			if v.Kind == "lxc" {
				kind = core.UsageContainer
			}
			return v.Ref, kind, firstNonEmpty(v.Name, v.Ref.ID), true
		}
	}
	return core.SourceRef{}, "", "", false
}

func (s *Server) agents(w http.ResponseWriter, r *http.Request) {
	s.agentsPage(w, r, http.StatusOK, "")
}

func (s *Server) agentsPage(w http.ResponseWriter, r *http.Request, status int, problem string) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	d, err := s.agentsView(r, ix, problem)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, status, "agents", view{Title: "Agents", Nav: "agents", Snapshot: snap, Data: d})
}

func (s *Server) agentCreate(w http.ResponseWriter, r *http.Request) {
	as, ok := s.Store.(store.AgentStore)
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	if !ok {
		s.fail(w, r, errors.New("no agent store"))
		return
	}
	machine, kind, name, ok := agentTarget(ix, r.PostFormValue("machine"))
	if !ok {
		s.agentsPage(w, r, http.StatusUnprocessableEntity, "Choisis une machine dans la liste.")
		return
	}
	actor := viewerOf(r).Name()
	secret, a, err := store.NewAgent(machine, kind, name, actor, s.Now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err = s.audited(ctx, actor, "agent.create", "agent:"+a.ID, "machine="+machine.String(), func() error { return as.CreateAgent(ctx, a) })
	switch {
	case errors.Is(err, store.ErrAgentExists):
		s.agentsPage(w, r, http.StatusConflict, "Cette machine a déjà un agent. Révoque-le pour en ajouter un autre.")
	case err != nil:
		s.fail(w, r, err)
	default:
		s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Agent ajouté pour « %s ». Copie son jeton maintenant : il ne sera plus jamais affiché.", name), Secret: secret})
		http.Redirect(w, r, agentsPath+"#installer", http.StatusSeeOther)
	}
}

func (s *Server) agentRevoke(w http.ResponseWriter, r *http.Request) {
	as, ok := s.Store.(store.AgentStore)
	if !ok {
		s.fail(w, r, errors.New("no agent store"))
		return
	}
	id := r.PathValue("id")
	ctx, cancel := s.detached(r)
	defer cancel()
	err := s.audited(ctx, viewerOf(r).Name(), "agent.revoke", "agent:"+id, "", func() error { return as.RevokeAgent(ctx, id, s.Now().UTC()) })
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Agent révoqué : ses relevés sont refusés. Tu peux le désinstaller de la machine."})
	http.Redirect(w, r, agentsPath, http.StatusSeeOther)
}

func celsiusText(v float64) string { return num(int(v+0.5)) + " °C" }
