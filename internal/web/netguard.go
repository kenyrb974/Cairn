package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/netguard"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// The guards (package netguard) keep the containers of a node apart. Here are
// the links that are allowed, and who may have them: a guard only knows names
// of containers, so the check of the customer is made here, each time it asks.

const netguardPath = "/reseau/separation"

func (s *Server) netguardRoutes(mux *http.ServeMux) {
	infr := store.PermInfra
	mux.HandleFunc("GET "+netguardPath, s.space(infr, s.netguardShow))
	mux.HandleFunc("POST "+netguardPath+"/nodes", s.writer(infr, s.netNodeCreate))
	mux.HandleFunc("POST "+netguardPath+"/nodes/{id}/revoquer", s.writer(infr, s.netNodeRevoke))
	mux.HandleFunc("POST "+netguardPath+"/liens", s.writer(infr, s.netLinkCreate))
	mux.HandleFunc("POST "+netguardPath+"/liens/{id}/retirer", s.writer(infr, s.netLinkDelete))
}

// ownerOf is the customer of a server, "" when it is not certain.
func ownerOf(ix *index, srv core.Server) string {
	l, ok := ix.linkSrv[srv.Ref.String()]
	if !ok || !l.Safe() {
		return ""
	}
	svc, ok := ix.services[l.Service.String()]
	if !ok || svc.Status != core.StatusActive && svc.Status != core.StatusSuspended {
		return ""
	}
	if c := ix.customerOf(svc); c != nil {
		return c.Ref.String()
	}
	return ""
}

// Why a link does not hold, as the protocol of the extensions says it.
const (
	netGone    = "gone"
	netMachine = "machine"
	netOwner   = "owner"
)

var netWhy = map[string]string{
	netGone:    "Un des deux serveurs n'existe plus, ou le panel ne donne pas son identifiant.",
	netMachine: "Les deux serveurs ne sont pas sur le même node.",
	netOwner:   "Rien ne prouve que les deux serveurs sont au même client.",
}

// netLinkOf gives a link as its node knows it, or why it does not hold.
func netLinkOf(ix *index, l store.NetLink) (node core.SourceRef, out netguard.Link, why string) {
	from, okFrom := ix.servers[l.From.String()]
	to, okTo := ix.servers[l.To.String()]
	if !okFrom || !okTo {
		return node, out, netGone
	}
	a, b := ix.nodeOf(from), ix.nodeOf(to)
	if a == nil || b == nil || a.Ref != b.Ref {
		return node, out, netMachine
	}
	if owner := ownerOf(ix, from); owner == "" || owner != ownerOf(ix, to) {
		return node, out, netOwner
	}
	out = netguard.Link{From: from.UUID, To: to.UUID, Port: l.Port, Protocol: l.Protocol}
	if err := (&netguard.Plan{Links: []netguard.Link{out}}).Check(); err != nil {
		return node, out, netGone
	}
	return a.Ref, out, ""
}

// netUnsure tells that a link may not hold only because a system did not
// answer: the inventory then lacks what it says.
func netUnsure(ix *index, l store.NetLink) bool {
	down := slices.ContainsFunc(ix.inv.Sources, func(x core.SourceInfo) bool {
		return !x.OK && (x.Kind == core.KindBilling || x.System == l.From.System && x.Name == l.From.Instance)
	})
	if !down {
		return false
	}
	from, okFrom := ix.servers[l.From.String()]
	to, okTo := ix.servers[l.To.String()]
	return !okFrom || !okTo || ix.nodeOf(from) == nil || ix.nodeOf(to) == nil || ownerOf(ix, from) == "" || ownerOf(ix, to) == ""
}

// netExtensions are the extensions whose links hold.
func (s *Server) netExtensions(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	es, ok := s.Store.(store.ExtensionStore)
	if !ok {
		return out, nil
	}
	list, err := es.Extensions(ctx)
	for _, e := range list {
		out[e.ID] = extension.MayLink(e)
	}
	return out, err
}

// netLinksHeld are the links whose author still has the right to ask.
func (s *Server) netLinksHeld(ctx context.Context, ns store.NetguardStore) ([]store.NetLink, error) {
	list, err := ns.NetLinks(ctx)
	if err != nil {
		return nil, err
	}
	may, err := s.netExtensions(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(list, func(l store.NetLink) bool { return l.Extension != "" && !may[l.Extension] }), nil
}

// linker does for the extensions what the page does for a person.
type linker struct {
	s  *Server
	ns store.NetguardStore
}

func (k linker) index(ctx context.Context) (*index, map[string]bool, error) {
	inv, _, err := k.s.loadInventory(ctx)
	if err != nil {
		return nil, nil, err
	}
	nodes, err := k.ns.NetNodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	closed := map[string]bool{} // nodes that keep their servers apart
	for _, n := range nodes {
		closed[n.Node.String()] = !n.SeenAt.IsZero() && n.Report.Enforce
	}
	return k.s.indexOf(inv), closed, nil
}

func tellLink(ix *index, closed map[string]bool, l store.NetLink) protocol.ServerLink {
	out := protocol.ServerLink{From: l.From.String(), To: l.To.String(), Port: l.Port, Protocol: l.Protocol, State: protocol.LinkFree}
	node, _, why := netLinkOf(ix, l)
	switch {
	case why != "":
		out.State, out.Why = protocol.LinkClosed, why
	case closed[node.String()]:
		out.State = protocol.LinkOpen
	}
	return out
}

func (k linker) Link(ctx context.Context, l store.NetLink) (protocol.ServerLink, error) {
	ix, closed, err := k.index(ctx)
	if err != nil {
		return protocol.ServerLink{}, err
	}
	out := tellLink(ix, closed, l)
	if out.State == protocol.LinkClosed {
		return out, nil
	}
	list, err := k.ns.NetLinks(ctx)
	if err != nil || slices.ContainsFunc(list, func(x store.NetLink) bool { return x.Key() == l.Key() }) {
		return out, err
	}
	err = k.s.audited(ctx, l.CreatedBy, "netguard.link.create", "netlink:"+l.ID, l.Key(), func() error { return k.ns.CreateNetLink(ctx, l) })
	if errors.Is(err, store.ErrNetLinkExists) {
		err = nil
	}
	return out, err
}

func (k linker) Unlink(ctx context.Context, l store.NetLink) error {
	list, err := k.ns.NetLinks(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(x store.NetLink) bool { return x.Key() == l.Key() })
	if i < 0 {
		return nil
	}
	err = k.s.audited(ctx, l.CreatedBy, "netguard.link.delete", "netlink:"+list[i].ID, l.Key(), func() error { return k.ns.DeleteNetLink(ctx, list[i].ID) })
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return err
}

func (k linker) Links(ctx context.Context, id string) ([]protocol.ServerLink, error) {
	ix, closed, err := k.index(ctx)
	if err != nil {
		return nil, err
	}
	list, err := k.ns.NetLinks(ctx)
	if err != nil {
		return nil, err
	}
	var out []protocol.ServerLink
	for _, l := range list {
		if l.Extension == id {
			out = append(out, tellLink(ix, closed, l))
		}
	}
	return out, nil
}

type netHeld struct {
	node core.SourceRef
	link netguard.Link
}

// netPlan is the plan of a node. During an outage, a link stays as it last
// was. When that is not known, there is no plan.
func (s *Server) netPlan(ix *index, links []store.NetLink, node core.SourceRef) (p netguard.Plan, ok bool) {
	p.Links = []netguard.Link{}
	for _, l := range links {
		at, out, why := netLinkOf(ix, l)
		switch {
		case why == "":
			s.netHeld.Store(l.ID, netHeld{at, out})
		case netUnsure(ix, l):
			was, known := s.netHeld.Load(l.ID)
			if !known {
				return p, false
			}
			at, out = was.(netHeld).node, was.(netHeld).link
			if out == (netguard.Link{}) {
				continue
			}
		default:
			s.netHeld.Store(l.ID, netHeld{})
			continue
		}
		if at == node {
			p.Links = append(p.Links, out)
		}
	}
	return p, true
}

// apiNetguard takes the state of a guard and answers with the plan of its
// node, which the token says. On any doubt it gives no plan rather than an
// empty one: the guard then keeps the one it has.
func (s *Server) apiNetguard(w http.ResponseWriter, r *http.Request) {
	ns, ok := s.Store.(store.NetguardStore)
	if !ok {
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "ce stockage ne gère pas la séparation des serveurs")
		return
	}
	if !s.limiter.allow("ip:"+s.clientIP(r), s.Now()) {
		tooMany(w, r)
		return
	}
	raw, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, secret, parsed := store.ParseNetNodeToken(strings.TrimSpace(raw))
	if !found || !parsed {
		unauthorized(w, r, "jeton de node absent ou mal formé")
		return
	}
	down := func(err error) {
		s.Logf("séparation : %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "plan indisponible")
	}
	n, err := ns.NetNodeByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) || err == nil && (!n.Matches(secret) || n.RevokedAt != nil) {
		unauthorized(w, r, "jeton de node invalide ou révoqué")
		return
	}
	if err != nil {
		down(err)
		return
	}
	if !s.limiter.allow("netguard:"+n.ID, s.Now()) {
		tooMany(w, r)
		return
	}
	var rep netguard.Report
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, netguard.MaxBytes)).Decode(&rep); err != nil {
		apiFail(w, r, http.StatusBadRequest, "bad_request", "état illisible ou trop gros")
		return
	}
	if err := ns.SaveNetReport(r.Context(), n.ID, rep.Clean(), s.Now().UTC().Truncate(time.Millisecond)); err != nil {
		down(err)
		return
	}
	ix, _, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	links, err := s.netLinksHeld(r.Context(), ns)
	if err != nil {
		down(err)
		return
	}
	plan, ok := s.netPlan(ix, links, n.Node)
	if !ok {
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "un système branché ne répond pas, le plan attend")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(plan)
}

// --- alert --------------------------------------------------------------------

// netguardWhat starts the key of the alert about a guard that does not guard.
const netguardWhat = "netguard"

func netguardTrouble(n store.NetNode, now time.Time) string {
	switch {
	case n.SeenAt.IsZero():
		return ""
	case now.Sub(n.SeenAt) > netguard.Silent:
		return "le programme qui sépare les serveurs ne répond plus"
	case n.Report.Enforce && (n.Report.Error != "" || now.Sub(n.Report.At) > netguard.Silent):
		return "la séparation des serveurs n'est plus tenue à jour"
	}
	return ""
}

// netguardAlerts adds to what AlertUsage tells, like agentAlerts.
func (s *Server) netguardAlerts(ctx context.Context, current map[string]string) (active map[string]bool, ok bool) {
	active = map[string]bool{}
	ns, has := s.Store.(store.NetguardStore)
	if !has {
		return active, true
	}
	list, err := ns.NetNodes(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.Logf("séparation : %v", err)
		}
		return active, false
	}
	for _, n := range list {
		active[n.ID] = true
		// While Cairn was stopped, no guard could ask.
		if why := netguardTrouble(n, s.Now()); why != "" && s.Now().Sub(s.listening) > netguard.Silent {
			current[netguardWhat+":"+n.ID] = n.Name + " : " + why
		}
	}
	return active, true
}

// --- page -----------------------------------------------------------------------

type netNodeRow struct {
	store.NetNode
	State, Tone string
	Trouble     string
	Refused     []netRefused
	Hidden      int // refusals not shown
}

type netRefused struct {
	From, To string
	Port     uint16
	Protocol string
}

type netLinkRow struct {
	store.NetLink
	FromName, ToName, NodeName string
	Why                        string // it does not hold
}

type netguardData struct {
	Nodes   []netNodeRow
	Free    []option // nodes without a guard
	Links   []netLinkRow
	Servers []netGroup
	Error   string // of the form of the links
	Refusal string // of the form of the nodes
	Form    struct{ From, To, Port, Protocol string }
	URL     string
	Secure  bool
}

type netGroup struct {
	Label   string
	Servers []option
}

const refusedShown = 30

func (s *Server) netguardData(r *http.Request, ix *index) (d netguardData, err error) {
	ns, ok := s.Store.(store.NetguardStore)
	if !ok {
		return d, errors.New("no netguard store")
	}
	nodes, err := ns.NetNodes(r.Context())
	if err != nil {
		return d, err
	}
	links, err := ns.NetLinks(r.Context())
	if err != nil {
		return d, err
	}
	d.Secure = s.secure(r)
	d.URL = "http://" + r.Host + mountOf(r)
	if d.Secure {
		d.URL = "https://" + r.Host + mountOf(r)
	}
	names := map[string]string{} // of a container
	for _, x := range ix.inv.Servers {
		if x.UUID != "" {
			names[x.UUID] = x.Name
		}
	}
	guarded := map[string]bool{}
	for _, n := range nodes {
		guarded[n.Node.String()] = true
		row := netNodeRow{NetNode: n, State: "Observe, sans bloquer", Tone: "info", Trouble: netguardTrouble(n, s.Now())}
		switch {
		case n.SeenAt.IsZero():
			row.State = "En attente"
		case s.Now().Sub(n.SeenAt) > netguard.Silent:
			row.State, row.Tone = "Ne répond plus", "bad"
		case n.Report.Error != "" || s.Now().Sub(n.Report.At) > netguard.Silent:
			row.State, row.Tone = "Pas à jour", "bad"
		case n.Report.Enforce:
			row.State, row.Tone = "Bloque", "ok"
		}
		for i, x := range n.Report.Refused {
			if i == refusedShown {
				row.Hidden = len(n.Report.Refused) - i
				break
			}
			to := ""
			if x.To != "" {
				to = cmp.Or(names[x.To], x.To)
			}
			row.Refused = append(row.Refused, netRefused{cmp.Or(names[x.From], x.From), to, x.Port, x.Protocol})
		}
		d.Nodes = append(d.Nodes, row)
	}
	for _, n := range ix.inv.Nodes {
		if panelNode(ix, n) && !guarded[n.Ref.String()] {
			d.Free = append(d.Free, option{Value: n.Ref.String(), Label: firstNonEmpty(n.Name, n.FQDN, n.Ref.ID)})
		}
	}
	may, err := s.netExtensions(r.Context())
	if err != nil {
		return d, err
	}
	for _, l := range links {
		row := netLinkRow{NetLink: l, FromName: cmp.Or(ix.servers[l.From.String()].Name, l.From.ID), ToName: cmp.Or(ix.servers[l.To.String()].Name, l.To.ID)}
		node, _, why := netLinkOf(ix, l)
		if row.Why = netWhy[why]; why != "" && netUnsure(ix, l) {
			row.Why = "Un système branché ne répond pas : le lien reste comme il était."
		}
		if why == "" {
			row.NodeName = firstNonEmpty(ix.nodes[node.String()].Name, node.ID)
			if !guarded[node.String()] {
				row.Why = "Aucun programme n'est installé sur ce node : rien n'y est séparé."
			}
		}
		if l.Extension != "" && !may[l.Extension] {
			row.Why = "L'extension qui l'a demandé n'en a plus la permission."
		}
		d.Links = append(d.Links, row)
	}
	d.Servers = netServers(ix)
	return d, nil
}

func panelNode(ix *index, n core.Node) bool {
	return slices.ContainsFunc(ix.inv.Servers, func(x core.Server) bool {
		return x.NodeID == n.Ref.ID && x.Ref.System == n.Ref.System && x.Ref.Instance == n.Ref.Instance
	})
}

// netServers lists the servers that may be linked: those of a customer who
// has two on one node.
func netServers(ix *index) (out []netGroup) {
	at := map[string]int{}
	for _, x := range ix.inv.Servers {
		owner, node := ownerOf(ix, x), ix.nodeOf(x)
		if owner == "" || node == nil || x.UUID == "" {
			continue
		}
		key := owner + "\x00" + node.Ref.String()
		i, ok := at[key]
		if !ok {
			c := ix.customerByRef(owner)
			i, at[key] = len(out), len(out)
			out = append(out, netGroup{Label: firstNonEmpty(c.Name, c.Email, c.Ref.ID) + " · " + firstNonEmpty(node.Name, node.Ref.ID)})
		}
		out[i].Servers = append(out[i].Servers, option{Value: x.Ref.String(), Label: x.Name})
	}
	out = slices.DeleteFunc(out, func(g netGroup) bool { return len(g.Servers) < 2 })
	slices.SortFunc(out, func(a, b netGroup) int { return cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)) })
	return out
}

func (s *Server) netguardShow(w http.ResponseWriter, r *http.Request) {
	s.netguardPage(w, r, http.StatusOK, func(*netguardData) {})
}

func (s *Server) netguardPage(w http.ResponseWriter, r *http.Request, status int, change func(*netguardData)) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	d, err := s.netguardData(r, ix)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	change(&d)
	s.render(w, r, status, "netguard", view{Title: "Séparation des serveurs", Nav: "netguard", Snapshot: snap, Data: d})
}

func (s *Server) netNodeCreate(w http.ResponseWriter, r *http.Request) {
	ns, ok := s.Store.(store.NetguardStore)
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	if !ok {
		s.fail(w, r, errors.New("no netguard store"))
		return
	}
	node, ok := ix.nodes[r.PostFormValue("node")]
	if !ok || !panelNode(ix, node) {
		s.netguardPage(w, r, http.StatusUnprocessableEntity, func(d *netguardData) { d.Refusal = "Choisis un node dans la liste." })
		return
	}
	actor, name := viewerOf(r).Name(), firstNonEmpty(node.Name, node.FQDN, node.Ref.ID)
	secret, n, err := store.NewNetNode(node.Ref, name, actor, s.Now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err = s.audited(ctx, actor, "netguard.node.create", "netguard:"+n.ID, "node="+node.Ref.String(), func() error { return ns.CreateNetNode(ctx, n) })
	switch {
	case errors.Is(err, store.ErrNetNodeExists):
		s.netguardPage(w, r, http.StatusConflict, func(d *netguardData) {
			d.Refusal = "Ce node a déjà un jeton. Révoque-le pour en créer un autre."
		})
	case err != nil:
		s.fail(w, r, err)
	default:
		s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Jeton créé pour « %s ». Copie-le maintenant : il ne sera plus jamais affiché.", name), Secret: secret})
		http.Redirect(w, r, netguardPath+"#installer", http.StatusSeeOther)
	}
}

func (s *Server) netNodeRevoke(w http.ResponseWriter, r *http.Request) {
	s.netRemove(w, r, "netguard.node.revoke", "netguard:", "Jeton révoqué. Le node garde ses dernières règles : retire le programme de la machine si tu n'en veux plus.",
		func(ctx context.Context, ns store.NetguardStore, id string) error {
			return ns.RevokeNetNode(ctx, id, s.Now().UTC())
		})
}

func (s *Server) netLinkDelete(w http.ResponseWriter, r *http.Request) {
	s.netRemove(w, r, "netguard.link.delete", "netlink:", "Lien retiré. Le node le ferme à son prochain échange, dans la minute.",
		func(ctx context.Context, ns store.NetguardStore, id string) error { return ns.DeleteNetLink(ctx, id) })
}

func (s *Server) netRemove(w http.ResponseWriter, r *http.Request, act, prefix, done string, do func(context.Context, store.NetguardStore, string) error) {
	ns, ok := s.Store.(store.NetguardStore)
	if !ok {
		s.fail(w, r, errors.New("no netguard store"))
		return
	}
	id := r.PathValue("id")
	ctx, cancel := s.detached(r)
	defer cancel()
	err := s.audited(ctx, viewerOf(r).Name(), act, prefix+id, "", func() error { return do(ctx, ns, id) })
	switch {
	case errors.Is(err, store.ErrNotFound):
		s.notFound(w, r)
	case err != nil:
		s.fail(w, r, err)
	default:
		s.notify(r, &flash{Tone: "ok", Title: done})
		http.Redirect(w, r, netguardPath, http.StatusSeeOther)
	}
}

func (s *Server) netLinkCreate(w http.ResponseWriter, r *http.Request) {
	ns, ok := s.Store.(store.NetguardStore)
	ix, _ := s.load(w, r)
	if ix == nil {
		return
	}
	if !ok {
		s.fail(w, r, errors.New("no netguard store"))
		return
	}
	again := func(status int, why string) {
		s.netguardPage(w, r, status, func(d *netguardData) {
			d.Error = why
			d.Form.From, d.Form.To, d.Form.Port, d.Form.Protocol = r.PostFormValue("from"), r.PostFormValue("to"), r.PostFormValue("port"), r.PostFormValue("protocol")
		})
	}
	from, okFrom := ix.servers[r.PostFormValue("from")]
	to, okTo := ix.servers[r.PostFormValue("to")]
	port, err := strconv.ParseUint(strings.TrimSpace(r.PostFormValue("port")), 10, 16)
	protocol := r.PostFormValue("protocol")
	switch {
	case !okFrom || !okTo || from.Ref == to.Ref:
		again(http.StatusUnprocessableEntity, "Choisis deux serveurs différents.")
		return
	case err != nil || port == 0:
		again(http.StatusUnprocessableEntity, "Écris un port entre 1 et 65535.")
		return
	case protocol != "tcp" && protocol != "udp":
		again(http.StatusUnprocessableEntity, "Choisis TCP ou UDP.")
		return
	}
	actor := viewerOf(r).Name()
	l := store.NewNetLink(from.Ref, to.Ref, uint16(port), protocol, actor, s.Now())
	if _, _, why := netLinkOf(ix, l); why != "" {
		again(http.StatusUnprocessableEntity, netWhy[why])
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err = s.audited(ctx, actor, "netguard.link.create", "netlink:"+l.ID, l.Key(), func() error { return ns.CreateNetLink(ctx, l) })
	switch {
	case errors.Is(err, store.ErrNetLinkExists):
		again(http.StatusConflict, "Ce lien existe déjà.")
	case err != nil:
		s.fail(w, r, err)
	default:
		s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Lien ajouté : « %s » pourra joindre « %s » dans la minute.", from.Name, to.Name)})
		http.Redirect(w, r, netguardPath, http.StatusSeeOther)
	}
}
