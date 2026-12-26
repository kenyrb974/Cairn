package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/adapters/cloudflare"
	"github.com/kenyrb974/cairn/internal/cflink"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/store"
)

// Réseau space: hostnames with the customer, service, server and tunnel
// behind each, tunnels with what they serve, and the Cloudflare accounts
// linked from the console. The only write to Cloudflare is in
// transfer_dns.go.

func (s *Server) networkStore() (store.NetworkStore, bool) {
	ns, ok := s.Store.(store.NetworkStore)
	return ns, ok
}

// hostRow is a hostname with the objects behind it.
type hostRow struct {
	core.Host
	Tun      *core.Tunnel
	Svc      *core.Service
	Srv      *core.Server
	Cust     *core.Customer
	Nod      *core.Node
	Findings []drift.Finding
	Issues   int
	Worst    drift.Severity
	// What the viewer may open: other names show without a link.
	Billing, Infra, Network bool
}

// ToCheck tells a hostname with a problem or an anomaly.
func (h hostRow) ToCheck() bool { return len(h.Problems) > 0 || h.Issues > 0 }

// Owner is how the hostname is attached: linked, probable, shared, node, none.
func (h hostRow) Owner() string {
	switch {
	case h.Node != nil:
		return "node"
	case h.Service != nil && h.Probable:
		return "probable"
	case h.Service != nil:
		return "linked"
	case len(h.Candidates) > 0:
		return "shared"
	}
	return "none"
}

// Lead is the record that shows best where the name goes.
func (h hostRow) Lead() string {
	for _, r := range h.Records {
		if r.Type != "SRV" {
			return r.Value
		}
	}
	if len(h.Records) > 0 {
		return fmt.Sprintf("%s:%d", h.Records[0].Value, h.Records[0].Port)
	}
	return ""
}

var viaLabels = map[string]string{
	core.ViaTunnel:   "Tunnel",
	core.ViaProxy:    "Proxy Cloudflare",
	core.ViaDirect:   "IP exposée",
	core.ViaExternal: "Domaine externe",
	core.ViaNone:     "Aucun DNS",
}

var hostMethodLabels = map[string]string{
	core.HostManual:   "Choisi à la main",
	core.HostName:     "Nom du service",
	core.HostEndpoint: "Adresse et port du serveur",
	core.HostAddress:  "Adresse IP du serveur ou du service",
	core.HostLabel:    "Même nom que le service",
}

var hostProblemLabels = map[string]string{
	core.HostTunnelUnknown: "Tunnel inconnu",
	core.HostTunnelDown:    "Tunnel hors ligne",
	core.HostNoRoute:       "Aucune route",
	core.HostNoDNS:         "Aucun DNS",
	core.HostStopped:       "Service arrêté",
}

var hostProblemTexts = map[string]string{
	core.HostTunnelUnknown: "Le DNS mène à un tunnel que Cairn ne voit pas : il a été supprimé, il appartient à un compte non lié, ou le jeton ne peut pas lire les tunnels.",
	core.HostTunnelDown:    "Le tunnel n'est pas connecté : ce nom ne répond pas.",
	core.HostNoRoute:       "Le DNS mène au tunnel, mais le tunnel n'a pas de route pour ce nom.",
	core.HostNoDNS:         "Le tunnel a une route pour ce nom, mais aucun enregistrement DNS n'y mène.",
	core.HostStopped:       "Le service du client est suspendu, expiré ou résilié, mais le nom existe toujours.",
}

// hostLinks are the services chosen by hand, by hostname.
func (s *Server) hostLinks(ctx context.Context) map[string]string {
	manual := map[string]string{}
	if ns, ok := s.networkStore(); ok {
		links, err := ns.HostLinks(ctx)
		if err != nil {
			s.Logf("web: host links: %v", err)
		}
		for _, l := range links {
			manual[l.Host] = l.Service
		}
	}
	return manual
}

// hosts resolves every hostname, with the links made by hand.
func (s *Server) hosts(ctx context.Context, v *viewer, ix *index) []hostRow {
	manual := s.hostLinks(ctx)
	tunnels := map[string]core.Tunnel{}
	for _, t := range ix.inv.Tunnels {
		tunnels[t.Ref.String()] = t
	}
	resolved := core.ResolveHosts(ix.inv, manual)
	rows := make([]hostRow, len(resolved))
	for i, h := range resolved {
		row := hostRow{Host: h, Billing: v.CanRead(store.PermCustomers), Infra: v.CanRead(store.PermInfra), Network: v.CanRead(store.PermNetwork)}
		if h.Tunnel != nil {
			row.Tun = found(tunnels, *h.Tunnel)
		}
		if h.Service != nil {
			if row.Svc = found(ix.services, *h.Service); row.Svc != nil {
				row.Cust = ix.customerOf(*row.Svc)
			}
		}
		if h.Server != nil {
			row.Srv = found(ix.servers, *h.Server)
		}
		if h.Node != nil {
			row.Nod = found(ix.nodes, *h.Node)
		}
		for _, rec := range h.Records {
			row.Findings = append(row.Findings, ix.findings[rec.Ref.String()]...)
		}
		row.Issues, row.Worst = len(row.Findings), worst(row.Findings)
		rows[i] = row
	}
	return rows
}

func found[T any](m map[string]T, ref core.SourceRef) *T {
	if v, ok := m[ref.String()]; ok {
		return &v
	}
	return nil
}

func (s *Server) hostsWhere(r *http.Request, ix *index, keep func(hostRow) bool) []hostRow {
	var out []hostRow
	for _, h := range s.hosts(r.Context(), viewerOf(r), ix) {
		if keep(h) {
			out = append(out, h)
		}
	}
	return out
}

// filterHosts: q, zone, via, owner, tunnel (ref), issues=1. What needs a
// look comes first.
func filterHosts(rows []hostRow, qv url.Values) []hostRow {
	q, zone, via, owner, tunnel := query(qv), qv.Get("zone"), qv.Get("via"), qv.Get("owner"), qv.Get("tunnel")
	var out []hostRow
	for _, h := range rows {
		if zone != "" && h.Zone != zone || via != "" && h.Via != via || owner != "" && h.Owner() != owner {
			continue
		}
		if tunnel != "" && (h.Tunnel == nil || h.Tunnel.String() != tunnel) {
			continue
		}
		if qv.Get("issues") == "1" && !h.ToCheck() {
			continue
		}
		if q != "" && !contains(h.haystack(), q) {
			continue
		}
		out = append(out, h)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ToCheck() && !out[j].ToCheck() })
	return out
}

func (h hostRow) haystack() string {
	parts := []string{h.Name}
	for _, r := range h.Records {
		parts = append(parts, r.Value)
	}
	for _, r := range h.Routes {
		parts = append(parts, r.Service)
	}
	if h.Tun != nil {
		parts = append(parts, h.Tun.Name)
	}
	if h.Svc != nil {
		parts = append(parts, h.Svc.Name, h.Svc.Product, h.Svc.CustomerEmail)
	}
	if h.Cust != nil {
		parts = append(parts, h.Cust.Name)
	}
	if h.Srv != nil {
		parts = append(parts, h.Srv.Name)
	}
	return strings.Join(parts, " ")
}

// --- hostnames, tunnels and zones -------------------------------------------

type tunnelRow struct {
	core.Tunnel
	Hosts     int
	Customers int
}

type zoneRow struct {
	core.Zone
	Hosts int
}

type networkData struct {
	KPIs     []kpi
	Hosts    []hostRow
	Tunnels  []tunnelRow
	Zones    []zoneRow
	Pager    pager
	Q        string
	ZoneOpt  []option
	Via      []option
	Owner    []option
	Tunnel   []option
	Issues   bool
	Warnings []core.CollectError
	Linked   bool // a network source exists
}

func (s *Server) network(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	qv := r.URL.Query()
	all := s.hosts(r.Context(), viewerOf(r), ix)
	rows := filterHosts(all, qv)
	p, lo, hi := paginate(r, len(rows), pageSize)
	d := networkData{Hosts: rows[lo:hi], Pager: p, Q: qv.Get("q"), Issues: qv.Get("issues") == "1", Warnings: ix.warningsOf(core.KindNetwork)}
	for _, src := range ix.inv.Sources {
		d.Linked = d.Linked || src.Kind == core.KindNetwork
	}

	perZone := map[string]int{}
	owned, probable, tunnelled, exposed, check := 0, 0, 0, 0, 0
	for _, h := range all {
		perZone[h.Zone]++
		switch h.Owner() {
		case "linked":
			owned++
		case "probable":
			probable++
		}
		switch h.Via {
		case core.ViaTunnel:
			tunnelled++
		case core.ViaDirect:
			exposed++
		}
		if h.ToCheck() {
			check++
		}
	}
	healthy := 0
	for _, t := range ix.inv.Tunnels {
		if t.Status == "healthy" {
			healthy++
		}
		d.Tunnels = append(d.Tunnels, newTunnelRow(t, all))
	}
	for _, z := range ix.inv.Zones {
		d.Zones = append(d.Zones, zoneRow{Zone: z, Hosts: perZone[z.Name]})
	}
	tone := ""
	if check > 0 {
		tone = "bad"
	}
	d.KPIs = []kpi{
		{Label: "Sous-domaines", Value: num(len(all)), Sub: fmt.Sprintf("dans %d zone(s)", len(ix.inv.Zones)), URL: "/reseau"},
		{Label: "Reliés à un service", Value: num(owned), Sub: fmt.Sprintf("%d à confirmer", probable), URL: "/reseau?owner=linked"},
		{Label: "Via un tunnel", Value: num(tunnelled), Sub: fmt.Sprintf("%d tunnel(s) sain(s) sur %d", healthy, len(ix.inv.Tunnels)), URL: "/reseau?via=tunnel"},
		{Label: "IP exposée", Value: num(exposed), Sub: "adresse visible dans le DNS", URL: "/reseau?via=direct"},
		{Label: "À vérifier", Value: num(check), Sub: "tunnel, route, DNS ou service", Tone: tone, URL: "/reseau?issues=1"},
	}

	zone, tunnel := qv.Get("zone"), qv.Get("tunnel")
	d.ZoneOpt = []option{{Value: "", Label: "Toutes les zones", Selected: zone == ""}}
	for _, z := range ix.inv.Zones {
		d.ZoneOpt = append(d.ZoneOpt, option{Value: z.Name, Label: z.Name, Selected: z.Name == zone})
	}
	d.Tunnel = []option{{Value: "", Label: "Tous les tunnels", Selected: tunnel == ""}}
	for _, t := range ix.inv.Tunnels {
		d.Tunnel = append(d.Tunnel, option{Value: t.Ref.String(), Label: t.Name, Selected: t.Ref.String() == tunnel})
	}
	d.Via = options(qv.Get("via"), "", "Tous les chemins", core.ViaTunnel, "Tunnel", core.ViaProxy, "Proxy Cloudflare", core.ViaDirect, "IP exposée", core.ViaExternal, "Domaine externe", core.ViaNone, "Aucun DNS")
	d.Owner = options(qv.Get("owner"), "", "Tous les rattachements", "linked", "Relié à un service", "probable", "À confirmer", "shared", "IP partagée", "node", "Node", "none", "Sans service")
	s.render(w, r, http.StatusOK, "network", view{Title: "Domaines et réseau", Nav: "network", Snapshot: snap, Data: d})
}

// warningsOf: what the sources of a kind refused at the last reading.
func (ix *index) warningsOf(kind core.Kind) []core.CollectError {
	var out []core.CollectError
	for _, w := range ix.inv.Warnings {
		if ix.kinds[w.Source] == kind {
			out = append(out, w)
		}
	}
	return out
}

func newTunnelRow(t core.Tunnel, all []hostRow) tunnelRow {
	row := tunnelRow{Tunnel: t}
	customers := map[string]bool{}
	for _, h := range all {
		if h.Tunnel == nil || *h.Tunnel != t.Ref {
			continue
		}
		row.Hosts++
		if h.Svc != nil {
			customers[emailKey(h.Svc.Ref, h.Svc.CustomerEmail)] = true
		}
	}
	row.Customers = len(customers)
	return row
}

type tunnelData struct {
	Row      tunnelRow
	Hosts    []hostRow
	Warnings []core.CollectError
}

func (s *Server) tunnelPage(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	for _, t := range ix.inv.Tunnels {
		if t.Ref.String() != r.PathValue("ref") {
			continue
		}
		all := s.hosts(r.Context(), viewerOf(r), ix)
		d := tunnelData{Row: newTunnelRow(t, all), Hosts: filterHosts(all, url.Values{"tunnel": {t.Ref.String()}})}
		s.render(w, r, http.StatusOK, "tunnel", view{Title: t.Name, Nav: "network", Snapshot: snap, Crumbs: []crumb{{"Domaines et réseau", "/reseau"}}, Data: d})
		return
	}
	s.notFound(w, r)
}

// --- one hostname -------------------------------------------------------------

type hostData struct {
	Row        hostRow
	Problems   []string
	Candidates []serverRow
	More       int
	Findings   []findingRow
	Services   []option // for the form
	Manual     bool
	Error      string
}

const maxCandidates = 20

func (s *Server) hostView(r *http.Request, ix *index, snap snapshotInfo, name, problem string) (view, bool) {
	all := s.hosts(r.Context(), viewerOf(r), ix)
	i := slices.IndexFunc(all, func(h hostRow) bool { return h.Name == name })
	if i < 0 {
		return view{}, false
	}
	h := all[i]
	d := hostData{Row: h, Findings: ix.findingRows(h.Findings), Manual: h.Method == core.HostManual, Error: problem}
	for _, p := range h.Problems {
		d.Problems = append(d.Problems, hostProblemTexts[p])
	}
	for _, ref := range h.Candidates {
		if len(d.Candidates) == maxCandidates {
			d.More = len(h.Candidates) - maxCandidates
			break
		}
		if srv, ok := ix.servers[ref.String()]; ok {
			d.Candidates = append(d.Candidates, ix.serverRow(srv))
		}
	}
	if viewerOf(r).CanWrite(store.PermNetwork) {
		for _, sv := range ix.inv.Services {
			label := firstNonEmpty(sv.Name, sv.Product, sv.Ref.ID)
			if c := ix.customerOf(sv); c != nil {
				label += " · " + firstNonEmpty(c.Name, c.Email)
			}
			d.Services = append(d.Services, option{Value: sv.Ref.String(), Label: label})
		}
	}
	return view{Title: h.Name, Nav: "network", Snapshot: snap, Crumbs: []crumb{{"Domaines et réseau", "/reseau"}}, Data: d}, true
}

func (s *Server) hostPage(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	v, ok := s.hostView(r, ix, snap, r.PathValue("host"), "")
	if !ok {
		s.notFound(w, r)
		return
	}
	s.render(w, r, http.StatusOK, "host", v)
}

// hostAssign attaches a hostname to a service by hand, or gives it back
// to the automatic rules when service is empty.
func (s *Server) hostAssign(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	host, ref := r.PathValue("host"), strings.TrimSpace(r.PostFormValue("service"))
	refuse := func(problem string) {
		v, ok := s.hostView(r, ix, snap, host, problem)
		if !ok {
			s.notFound(w, r)
			return
		}
		s.render(w, r, http.StatusUnprocessableEntity, "host", v)
	}
	ns, ok := s.networkStore()
	if !ok {
		refuse("Le stockage configuré ne gère pas les rattachements.")
		return
	}
	if !slices.ContainsFunc(core.ResolveHosts(ix.inv, nil), func(h core.Host) bool { return h.Name == host }) {
		s.notFound(w, r)
		return
	}
	if _, ok := ix.services[ref]; ref != "" && !ok {
		refuse("Ce service n'est pas dans le dernier inventaire : choisis-le dans la liste.")
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	f := &flash{Tone: "ok", Title: "Sous-domaine relié au service choisi."}
	var err error
	if ref == "" {
		f.Title = "Rattachement automatique rétabli."
		err = s.audited(ctx, actor, "hostname.auto", "hostname:"+host, "", func() error { return ns.DeleteHostLink(ctx, host) })
	} else {
		err = s.audited(ctx, actor, "hostname.link", "hostname:"+host, "service="+ref, func() error {
			return ns.SetHostLink(ctx, store.HostLink{Host: host, Service: ref, By: actor, At: s.Now().UTC()})
		})
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, f)
	http.Redirect(w, r, "/reseau/domaines/"+url.PathEscape(host), http.StatusSeeOther)
}

// --- Cloudflare accounts -------------------------------------------------------

// cloudflareTokenURL opens Cloudflare's token form with read rights on
// zones, DNS and tunnels already chosen.
var cloudflareTokenURL = "https://dash.cloudflare.com/profile/api-tokens?permissionGroupKeys=" +
	url.QueryEscape(`[{"key":"zone","type":"read"},{"key":"dns","type":"read"},{"key":"argotunnel","type":"read"}]`) +
	"&accountId=*&zoneId=all&name=Cairn"

type cloudflareRow struct {
	store.CloudflareAccount
	Read  bool   // in the last inventory
	OK    bool   // and without error
	Error string // of the last collection
	Notes []string
}

type cloudflareData struct {
	Accounts   []cloudflareRow
	Configured []core.SourceInfo // sources of cairn.json
	CanLink    bool
	Name       string
	Error      string
	TokenURL   string
}

func (s *Server) cloudflareView(r *http.Request, ix *index, snap snapshotInfo, name, problem string) (view, error) {
	d := cloudflareData{Name: name, Error: problem, TokenURL: cloudflareTokenURL, CanLink: s.Cloudflare != nil}
	if ns, ok := s.networkStore(); ok {
		list, err := ns.CloudflareAccounts(r.Context())
		if err != nil {
			return view{}, err
		}
		for _, a := range list {
			d.Accounts = append(d.Accounts, cloudflareRow{CloudflareAccount: a})
		}
	}
	for _, src := range ix.inv.Sources {
		if src.System != "cloudflare" {
			continue
		}
		i := slices.IndexFunc(d.Accounts, func(a cloudflareRow) bool { return a.Name == src.Name })
		if i < 0 {
			d.Configured = append(d.Configured, src)
			continue
		}
		row := &d.Accounts[i]
		row.Read, row.OK = true, src.OK
		for _, e := range ix.inv.Errors {
			if e.Source == src.Name {
				row.Error = e.Err
			}
		}
		for _, e := range ix.inv.Warnings {
			if e.Source == src.Name {
				row.Notes = append(row.Notes, e.Err)
			}
		}
	}
	return view{Title: "Comptes Cloudflare", Nav: "cloudflare", Snapshot: snap, Crumbs: []crumb{{"Domaines et réseau", "/reseau"}}, Data: d}, nil
}

func (s *Server) renderCloudflare(w http.ResponseWriter, r *http.Request, status int, name, problem string) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	v, err := s.cloudflareView(r, ix, snap, name, problem)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, status, "cloudflare", v)
}

func (s *Server) cloudflarePage(w http.ResponseWriter, r *http.Request) {
	s.renderCloudflare(w, r, http.StatusOK, "cloudflare", "")
}

// cloudflareErrorFR explains why an account was not linked. It never
// repeats what was typed.
func cloudflareErrorFR(err error) string {
	switch {
	case errors.Is(err, cflink.ErrName):
		return "Nom invalide : 32 caractères au plus, en minuscules, chiffres, tirets ou soulignés."
	case errors.Is(err, cflink.ErrReserved):
		return "Ce nom est déjà celui d'un autre système : choisis-en un autre."
	case errors.Is(err, store.ErrAccountExists):
		return "Un compte est déjà lié sous ce nom : retire-le d'abord, ou choisis un autre nom."
	case errors.Is(err, cflink.ErrNoToken):
		return "Colle le jeton créé chez Cloudflare."
	case errors.Is(err, cloudflare.ErrToken):
		return "Cloudflare refuse ce jeton : vérifie qu'il est complet, actif, et qu'il a le droit Zone Read."
	case errors.Is(err, cloudflare.ErrNoZone):
		return "Ce jeton ne voit aucune zone : ajoute le droit Zone Read et choisis les zones à lire."
	case errors.Is(err, cloudflare.ErrDNS):
		return "Ce jeton ne peut pas lire le DNS : ajoute le droit DNS Read."
	}
	return "Compte non lié : " + err.Error()
}

func (s *Server) cloudflareLink(w http.ResponseWriter, r *http.Request) {
	name := strings.ToLower(strings.TrimSpace(r.PostFormValue("name")))
	if s.Cloudflare == nil {
		s.renderCloudflare(w, r, http.StatusConflict, name, "Cette console ne peut pas lier de compte : elle a été lancée sans configuration.")
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	check, stop := context.WithTimeout(ctx, 40*time.Second)
	acc, err := s.Cloudflare.Prepare(check, name, r.PostFormValue("token"), actor, s.Now())
	stop()
	if err == nil {
		err = s.audited(ctx, actor, "cloudflare.link", "cloudflare:"+name, fmt.Sprintf("%d zone(s), tunnels=%t", len(acc.Zones), acc.Tunnels), func() error {
			return s.Cloudflare.Store.AddCloudflareAccount(ctx, acc)
		})
	}
	if err != nil {
		s.renderCloudflare(w, r, http.StatusUnprocessableEntity, name, cloudflareErrorFR(err))
		return
	}
	f := &flash{Tone: "ok", Title: "Compte Cloudflare lié.", Lines: []string{fmt.Sprintf("Zones lues : %s", strings.Join(acc.Zones, ", "))}}
	if !acc.Tunnels {
		f.Tone = "warn"
		f.Lines = append(f.Lines, "Le jeton ne peut pas lire les tunnels : ajoute-lui le droit Cloudflare Tunnel Read, chez Cloudflare. Rien à refaire ici.")
	}
	s.collectAfter(ctx, actor, f)
	s.notify(r, f)
	http.Redirect(w, r, "/reseau/cloudflare", http.StatusSeeOther)
}

func (s *Server) cloudflareUnlink(w http.ResponseWriter, r *http.Request) {
	ns, ok := s.networkStore()
	if !ok {
		s.notFound(w, r)
		return
	}
	name := r.PathValue("name")
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	err := s.audited(ctx, actor, "cloudflare.unlink", "cloudflare:"+name, "", func() error { return ns.DeleteCloudflareAccount(ctx, name) })
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := &flash{Tone: "ok", Title: "Compte Cloudflare retiré, son jeton est effacé de Cairn.", Lines: []string{"Pense à supprimer aussi le jeton chez Cloudflare."}}
	s.collectAfter(ctx, actor, f)
	s.notify(r, f)
	http.Redirect(w, r, "/reseau/cloudflare", http.StatusSeeOther)
}

// collectAfter reads the sources again so that the change shows at once.
func (s *Server) collectAfter(ctx context.Context, actor string, f *flash) {
	if _, err := s.refreshInventory(ctx, actor); err != nil {
		f.Tone = "warn"
		f.Lines = append(f.Lines, "Inventaire pas encore actualisé : "+err.Error())
	}
}

// --- API ------------------------------------------------------------------------

type hostOut struct {
	core.Host
	Customer *core.SourceRef `json:"customer,omitempty"` // customers scope only
	Findings []string        `json:"findings"`
}

func (s *Server) apiHosts(w http.ResponseWriter, r *http.Request, c *apiCall) {
	ix, _, ok := s.apiIndex(w, r)
	if !ok {
		return
	}
	rows := filterHosts(s.hosts(r.Context(), nil, ix), r.URL.Query())
	pageOf(w, r, mapSlice(rows, func(h hostRow) hostOut {
		o := hostOut{Host: h.Host, Findings: codes(h.Findings)}
		if h.Cust != nil && c.token.Has(store.PermCustomers) {
			ref := h.Cust.Ref
			o.Customer = &ref
		}
		return o
	}))
}
