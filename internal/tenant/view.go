package tenant

import (
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
)

// Index is what the portal knows of one inventory: for each customer, their
// services as they may see them. NewIndex leaves the rest of the inventory
// out (machines, private addresses, storage places, tunnels, e-mail
// addresses): the console saves an Index, and the portal reads nothing
// else. It has no exported way to its content but View.
type Index struct{ d indexData }

// indexFormat changes with the meaning of indexData, which is stored.
const indexFormat = 1

// ErrFormat: the index was saved by another version of Cairn. The console
// of this version saves it again when it starts.
var ErrFormat = errors.New("index of the customer portal saved by another version")

type indexData struct {
	Format    int             `json:"format"`
	At        time.Time       `json:"at"`
	Partial   bool            `json:"partial,omitempty"`
	Customers []indexCustomer `json:"customers"`
	Services  []indexService  `json:"services"`
}

type indexCustomer struct {
	Ref   string `json:"ref"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"` // hash: only compared, never shown
}

type indexService struct {
	Ref      string        `json:"ref"`
	Customer string        `json:"customer"`
	Show     Service       `json:"show"` // ID and Backups.Late are left to View
	MaxAge   time.Duration `json:"max_age,omitempty"`
	Places   []string      `json:"places,omitempty"` // hashes, see places
	Since    time.Time     `json:"since,omitzero"`
	// Read before the last collection, their source being silent since.
	Unsure        bool `json:"unsure,omitempty"`
	BackupsUnsure bool `json:"backups_unsure,omitempty"`
}

func (ix *Index) MarshalJSON() ([]byte, error) { return json.Marshal(ix.d) }

func (ix *Index) UnmarshalJSON(b []byte) error {
	var v struct {
		Format int `json:"format"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v.Format != indexFormat {
		return ErrFormat
	}
	return json.Unmarshal(b, &ix.d)
}

// NewIndex prepares an inventory. manual are the hostnames attached to a
// service by hand (hostname -> SourceRef string), panels the addresses
// customers reach the panels at.
// The sources in error are there as they were (core.Kept), marked Partial.
func NewIndex(inv *core.Inventory, manual map[string]string, panels []Panel) *Index {
	was, wasBackup := map[string]bool{}, map[string]bool{}
	if inv.Kept != nil {
		for _, s := range inv.Kept.Services {
			was[s.Ref.String()] = true
		}
		for _, b := range inv.Kept.Backups {
			wasBackup[b.Ref.String()] = true
		}
	}
	inv = inv.Known()
	src := newSource(inv, manual)
	src.wasBackup = wasBackup
	for _, p := range panels {
		src.panels[p.Source] = p.URL
	}
	ix := &Index{d: indexData{Format: indexFormat, At: inv.CollectedAt, Partial: len(inv.Errors) > 0}}
	for _, c := range inv.Customers {
		email := emailHash(c.Email)
		if c.Ref.System == core.SystemExtension {
			email = "" // an extension must not choose who signs in: invited only
		}
		ix.d.Customers = append(ix.d.Customers, indexCustomer{Ref: c.Ref.String(), Name: firstOf(c.Name, c.Email), Email: email})
	}
	for _, s := range inv.Services {
		if owner := src.owner(s); owner != "" {
			show, maxAge := src.service(s)
			ix.d.Services = append(ix.d.Services, indexService{Ref: s.Ref.String(), Customer: owner, Show: show, MaxAge: maxAge, Places: src.placesOf(s), Since: s.CreatedAt,
				Unsure: was[s.Ref.String()], BackupsUnsure: src.oldBackups(s)})
		}
	}
	return ix
}

func emailHash(email string) string {
	if email = strings.ToLower(strings.TrimSpace(email)); email == "" {
		return ""
	}
	return Hash("email|" + email)
}

// source is a whole inventory, only held while NewIndex sorts it.
type source struct {
	hosts     map[string][]core.Host // by service
	backups   map[string][]core.Backup
	coverage  map[string]core.BackupCoverage
	servers   map[string]core.Server
	links     map[string]core.Link       // safe ones, by service
	vps       map[string]core.VM         // by service
	customers map[string]bool            // by reference
	panels    map[string]string          // public address, by Panel.Source
	emails    map[string][]core.Customer // by system, instance and address
	places    places
	wasBackup map[string]bool // read before the last collection
}

func newSource(inv *core.Inventory, manual map[string]string) *source {
	src := &source{hosts: map[string][]core.Host{}, backups: map[string][]core.Backup{}, coverage: map[string]core.BackupCoverage{},
		servers: map[string]core.Server{}, links: map[string]core.Link{}, vps: map[string]core.VM{}, customers: map[string]bool{}, panels: map[string]string{}, emails: map[string][]core.Customer{}, places: newPlaces(inv)}
	for _, c := range inv.Customers {
		src.customers[c.Ref.String()] = true
		if h := emailHash(c.Email); h != "" {
			k := emailKey(c.Ref, h)
			src.emails[k] = append(src.emails[k], c)
		}
	}
	dedicated := map[string][]netip.Addr{}
	for _, s := range inv.Services {
		dedicated[s.Ref.String()] = s.IPs
	}
	for _, h := range core.ResolveHosts(inv, manual) {
		if h.Service != nil && trustedHost(h, dedicated[h.Service.String()]) {
			k := h.Service.String()
			src.hosts[k] = append(src.hosts[k], h)
		}
	}
	for _, b := range inv.Backups {
		if b.Target != nil {
			k := b.Target.String()
			src.backups[k] = append(src.backups[k], b)
		}
	}
	for _, c := range core.Coverage(inv) {
		src.coverage[c.Target.String()] = c
	}
	for _, s := range inv.Servers {
		src.servers[s.Ref.String()] = s
	}
	for _, l := range inv.Links {
		if l.Safe() { // a likely link may be someone else's server
			src.links[l.Service.String()] = l
		}
	}
	for _, l := range inv.VMLinks {
		if v, ok := inv.VPS(l.Server.String()); ok {
			src.vps[l.Service.String()] = v
		}
	}
	return src
}

func emailKey(r core.SourceRef, hash string) string {
	return r.System + ":" + r.Instance + ":" + hash
}

// trustedHost: a customer often chooses the name of their service. A rule
// that goes by this name would hand them any hostname they ask for, and
// the address of a machine is shared with others. Only facts count: chosen
// by the hoster, leads to the address and port of their server, or to an
// address the billing system gives to this service alone.
func trustedHost(h core.Host, dedicated []netip.Addr) bool {
	switch {
	case h.Probable:
		return false
	case h.Method == core.HostManual, h.Method == core.HostEndpoint:
		return true
	case h.Method != core.HostAddress:
		return false
	}
	return slices.ContainsFunc(h.Records, func(r core.HostRecord) bool {
		ip, err := netip.ParseAddr(r.Value)
		return err == nil && slices.Contains(dedicated, ip)
	})
}

// View is what one access may see. Everything in it belongs to the
// customer; what is internal to the hoster (native ids, machines, private
// addresses, storage places) is not in it at all.
type View struct {
	Name     string
	At       time.Time // when the systems were read
	Partial  bool      // a system did not answer: things may be missing
	Services []Service
}

type Service struct {
	ID      string
	Name    string
	Product string // "" when the billing system only gives a number
	Status  core.ServiceStatus
	Due     time.Time
	Server  *Server // nil: no server that is surely theirs
	Hosts   []Host
	Backups Backups
	ref     string
	places  []string
	since   time.Time

	unsure, backupsUnsure bool
}

// Unsure: its billing system did not answer the last time. What is said of
// its dates may no longer hold.
func (s Service) Unsure() bool { return s.unsure }

// BackupsUnsure is the same for its backups.
func (s Service) BackupsUnsure() bool { return s.backupsUnsure }

type Server struct {
	Name         string
	Suspended    bool
	Installation string   `json:",omitempty"` // "installing" or "install_failed"
	Addresses    []string // public ones
	PanelURL     string   `json:",omitempty"` // its page in the panel; "" when the hoster gave no address
	Cannot       []string `json:",omitempty"` // core.DoesRestart, core.DoesBackups, core.DoesLocks
	// Machine is the state of a VPS, "on" or "off". "" for the server of a panel.
	Machine string `json:",omitempty"`
}

type Host struct {
	Name string
	// Hidden: visitors go through Cloudflare, the address of the server
	// does not show in the DNS.
	Hidden bool
	Direct bool
	Ports  []HostPort `json:",omitempty"` // from its SRV records
}

type HostPort struct {
	Service string // _minecraft._tcp
	Port    uint16
}

type Backups struct {
	Known  bool // Cairn reads the backups of this kind of server
	Late   bool // no good backup recent enough
	LastOK *time.Time
	List   []Backup // newest first
}

type Backup struct {
	ID       string `json:",omitempty"` // "" when only the hoster can use it
	Stored   string `json:",omitempty"` // public identifier of one kept elsewhere, that the hoster can put back
	Name     string
	At       time.Time
	Size     int64
	Status   core.BackupStatus
	Verified string // "ok", "failed", "" when not checked
	// Protected: its system refuses to delete it.
	Protected bool `json:",omitempty"`
}

// Backup finds one the customer may restore or download.
func (s Service) Backup(id string) (Backup, bool) {
	i := slices.IndexFunc(s.Backups.List, func(b Backup) bool { return id != "" && b.ID == id })
	if i < 0 {
		return Backup{}, false
	}
	return s.Backups.List[i], true
}

// StoredBackup finds one the customer may ask to put back.
func (s Service) StoredBackup(id string) (Backup, bool) {
	i := slices.IndexFunc(s.Backups.List, func(b Backup) bool { return id != "" && b.Stored == id })
	if i < 0 {
		return Backup{}, false
	}
	return s.Backups.List[i], true
}

// BackupID is the public identifier of a backup, silent like ID.
func BackupID(ref core.SourceRef) string { return Hash("backup|" + ref.String())[:16] }

func (b Backup) Failed() bool { return b.Status == core.BackupFailed || b.Verified == "failed" }

// ErrNoCustomer: the customer is not in the last inventory (closed, or the
// billing system did not answer). Nothing can be proved theirs.
var ErrNoCustomer = errors.New("customer not in the inventory")

// ID is the public identifier of a service: stable, and silent about the
// systems of the hoster.
func ID(ref string) string { return Hash("service|" + ref)[:16] }

// Of keeps one customer and what is theirs. The portal only ever holds this:
// a mistake in a page cannot show what was never read. Without the customer,
// it is empty but for its date.
func (ix *Index) Of(customer string) *Index {
	out := &Index{d: indexData{Format: indexFormat, At: ix.d.At, Partial: ix.d.Partial}}
	for _, c := range ix.d.Customers {
		if c.Ref == customer {
			out.d.Customers = append(out.d.Customers, c)
		}
	}
	for _, s := range ix.d.Services {
		if s.Customer == customer {
			out.d.Services = append(out.d.Services, s)
		}
	}
	return out
}

// Part is what is stored for one customer.
type Part struct {
	Customer string
	Email    string // see EmailKey
	Index    *Index
}

// Split cuts the index into one part per customer.
func (ix *Index) Split() []Part {
	at := make(map[string]*Index, len(ix.d.Customers))
	parts := make([]Part, 0, len(ix.d.Customers))
	for _, c := range ix.d.Customers {
		if at[c.Ref] != nil {
			continue
		}
		p := &Index{d: indexData{Format: indexFormat, At: ix.d.At, Partial: ix.d.Partial, Customers: []indexCustomer{c}}}
		at[c.Ref] = p
		parts = append(parts, Part{Customer: c.Ref, Email: c.Email, Index: p})
	}
	for _, s := range ix.d.Services {
		if p := at[s.Customer]; p != nil {
			p.d.Services = append(p.d.Services, s)
		}
	}
	return parts
}

// EmailKey is what an address is compared by. "" for no address.
func EmailKey(email string) string { return emailHash(email) }

// View returns what an access opens. The caller has checked, on this very
// request, that the access is valid.
func (ix *Index) View(a Access, now time.Time) (*View, error) {
	i := slices.IndexFunc(ix.d.Customers, func(c indexCustomer) bool { return c.Ref == a.Customer })
	if i < 0 {
		return nil, ErrNoCustomer
	}
	v := &View{Name: ix.d.Customers[i].Name, At: ix.d.At, Partial: ix.d.Partial}
	for _, s := range ix.d.Services {
		if s.Customer == a.Customer && a.service(s.Ref) {
			v.Services = append(v.Services, s.view(now))
		}
	}
	return v, nil
}

// view is a copy: the index is shared by every request.
func (s indexService) view(now time.Time) Service {
	out := s.Show
	out.ID, out.ref, out.places, out.since = ID(s.Ref), s.Ref, s.Places, s.Since
	out.unsure, out.backupsUnsure = s.Unsure, s.BackupsUnsure
	out.Hosts, out.Backups.List = slices.Clone(out.Hosts), slices.Clone(out.Backups.List)
	c := core.BackupCoverage{Covered: out.Backups.Known, MaxAge: s.MaxAge}
	if out.Backups.LastOK != nil {
		c.LastOK = &core.Backup{CreatedAt: *out.Backups.LastOK}
	}
	out.Backups.Late = c.Stale(now)
	return out
}

// owner goes by the customer number of the billing system. An inventory
// read by an earlier Cairn does not have it: the address then decides,
// when no other customer of that system has it. "" when nobody known has
// the service.
func (src *source) owner(s core.Service) string {
	ref := ""
	switch {
	case s.Ref.Manual() || s.CustomerRef != "": // typed in the console: it names its customer, of any system
		ref = s.CustomerRef
	case s.CustomerID != "":
		ref = core.SourceRef{System: s.Ref.System, Instance: s.Ref.Instance, ID: s.CustomerID}.String()
	default:
		h := emailHash(s.CustomerEmail)
		if h == "" {
			return ""
		}
		if same := src.emails[emailKey(s.Ref, h)]; len(same) == 1 {
			ref = same[0].Ref.String()
		}
	}
	if !src.customers[ref] {
		return ""
	}
	return ref
}

func (src *source) service(s core.Service) (out Service, maxAge time.Duration) {
	ref := s.Ref.String()
	out = Service{Name: firstOf(s.Name, s.Product), Product: s.Product, Status: s.Status, Due: s.DueDate}
	if strings.Trim(s.Product, "0123456789") == "" {
		out.Product = ""
	}
	for _, h := range src.hosts[ref] {
		show := Host{Name: h.Name, Hidden: h.Via == core.ViaTunnel || h.Via == core.ViaProxy, Direct: h.Via == core.ViaDirect}
		for _, r := range h.Records {
			if svc, ok := strings.CutSuffix(r.Name, "."+h.Name); ok && r.Type == "SRV" {
				show.Ports = append(show.Ports, HostPort{svc, r.Port})
			}
		}
		out.Hosts = append(out.Hosts, show)
	}
	if vm, ok := src.vps[ref]; ok {
		return out, src.machine(&out, s, vm)
	}
	l, ok := src.links[ref]
	if !ok {
		return out, 0
	}
	srv, ok := src.servers[l.Server.String()]
	if !ok {
		return out, 0
	}
	out.Server = &Server{Name: srv.Name, Suspended: srv.Suspended, Installation: srv.Installation, Addresses: publicAddresses(srv), PanelURL: src.panelURL(srv)}
	for _, what := range []string{core.DoesRestart, core.DoesBackups, core.DoesLocks} {
		if !srv.Can(what) {
			out.Server.Cannot = append(out.Server.Cannot, what)
		}
	}
	key := srv.Ref.String()
	c := src.covered(&out, key)
	for _, b := range src.backups[key] {
		show := Backup{Name: b.Name, At: b.CreatedAt, Size: b.Size, Status: b.Status, Verified: b.Verified, Protected: b.Protected}
		// Kept by the system of the server itself: the only ones Cairn can restore.
		own := b.Ref.System == srv.Ref.System+"-backups" || srv.Ref.System == core.SystemExtension && b.Ref.System == srv.Ref.System && b.Ref.Instance == srv.Ref.Instance+core.ExtensionBackups
		if own && !show.Failed() && b.Status == core.BackupOK {
			show.ID = BackupID(b.Ref)
		} else if b.Stored() {
			show.Stored = BackupID(b.Ref)
		}
		out.Backups.List = append(out.Backups.List, show)
	}
	slices.SortStableFunc(out.Backups.List, func(a, b Backup) int { return b.At.Compare(a.At) })
	return out, c.MaxAge
}

// oldBackups: some of the backups of a service come from a system that has
// not answered since.
func (src *source) oldBackups(s core.Service) bool {
	key := src.links[s.Ref.String()].Server.String()
	if vm, ok := src.vps[s.Ref.String()]; ok {
		key = vm.Ref.String()
	}
	return slices.ContainsFunc(src.backups[key], func(b core.Backup) bool { return src.wasBackup[b.Ref.String()] })
}

func (src *source) covered(out *Service, key string) core.BackupCoverage {
	c := src.coverage[key]
	out.Backups.Known = c.Covered
	if c.LastOK != nil {
		at := c.LastOK.CreatedAt
		out.Backups.LastOK = &at
	}
	return c
}

// machine shows a VPS. The name and the number the hoster gives it stay out,
// in its backups too; its addresses are those the billing system gives.
func (src *source) machine(out *Service, s core.Service, vm core.VM) time.Duration {
	out.Server = &Server{Name: out.Name, Addresses: publicAddresses(core.Server{IPs: s.IPs}), Machine: "off", Cannot: []string{core.DoesBackups, core.DoesLocks}}
	if vm.Status == "running" {
		out.Server.Machine = "on"
	}
	if !vm.Restart {
		out.Server.Cannot = append(out.Server.Cannot, core.DoesRestart)
	}
	key := vm.Ref.String()
	for _, b := range src.backups[key] {
		out.Backups.List = append(out.Backups.List, Backup{At: b.CreatedAt, Size: b.Size, Status: b.Status, Verified: b.Verified})
	}
	slices.SortStableFunc(out.Backups.List, func(a, b Backup) int { return b.At.Compare(a.At) })
	return src.covered(out, key).MaxAge
}

func (src *source) placesOf(s core.Service) []string {
	var server *core.Server
	host := s.HostRef
	if l, ok := src.links[s.Ref.String()]; ok {
		if srv, ok := src.servers[l.Server.String()]; ok {
			server = &srv
		}
	}
	if vm, ok := src.vps[s.Ref.String()]; ok {
		host = vm.Ref.String()
	}
	if srv, ok := src.servers[host]; ok && server == nil {
		server, host = &srv, ""
	}
	return src.places.of(server, host)
}

var panelUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f-]{27}$`)

// panelURL is the page of a server in its panel. Pterodactyl and Pelican
// name it there by the start of its uuid, which opens nothing by itself:
// the panel asks who is there.
func (src *source) panelURL(s core.Server) string {
	base, uuid := src.panels[PanelSource(s)], strings.ToLower(s.UUID)
	if base == "" || !panelUUID.MatchString(uuid) {
		return ""
	}
	return base + "/server/" + uuid[:8]
}

func publicAddresses(s core.Server) []string {
	var out []string
	public := func(ip netip.Addr) bool {
		return ip.IsValid() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !sharedSpace.Contains(ip.Unmap())
	}
	for _, ep := range s.Endpoints {
		if public(ep.Addr()) {
			out = append(out, ep.String())
		}
	}
	if len(s.Endpoints) == 0 {
		for _, ip := range s.IPs {
			if public(ip) {
				out = append(out, ip.String())
			}
		}
	}
	return out
}

// usualPort is that of Minecraft, which players need not type.
const usualPort = 25565

// Main is where to find the service, in short: the customer's own name that
// fits best, then the main address of the server. A port stays when it has to
// be typed. Server.Addresses and Hosts have them all.
func (s Service) Main() (out []string) {
	var main netip.AddrPort
	if s.Server != nil && len(s.Server.Addresses) > 0 {
		first := s.Server.Addresses[0] // panels give the main one first
		main, _ = netip.ParseAddrPort(first)
		if main.Port() == usualPort {
			first = main.Addr().String()
		}
		out = []string{first}
	}
	best, rank := "", 0
	for _, h := range s.Hosts {
		r := 1 // behind Cloudflare or outside: for a browser
		switch {
		case main.IsValid() && slices.ContainsFunc(h.Ports, func(p HostPort) bool { return p.Port == main.Port() }):
			r = 3
		case h.Direct:
			r = 2
		}
		if r > rank {
			best, rank = h.Name, r
		}
	}
	if best != "" {
		out = append([]string{best}, out...)
	}
	return out
}

// sharedSpace (RFC 6598) is not public, though IsPrivate says nothing of it.
var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

// ServiceRefs turns public ids into references, for the rights of a
// collaborator. An id that is not in the view is refused.
func (v *View) ServiceRefs(ids []string) ([]string, bool) {
	var out []string
	for _, id := range ids {
		s, ok := v.Service(id)
		if !ok {
			return nil, false
		}
		out = append(out, s.ref)
	}
	return out, true
}

// Service finds one of the services of the view.
func (v *View) Service(id string) (Service, bool) {
	for _, s := range v.Services {
		if s.ID == id {
			return s, true
		}
	}
	return Service{}, false
}

// HasCustomer reports whether a customer is in the last inventory.
func (ix *Index) HasCustomer(ref string) bool {
	return slices.ContainsFunc(ix.d.Customers, func(c indexCustomer) bool { return c.Ref == ref })
}

// CustomerByEmail finds the only customer, of all billing systems, with an
// address. "" when there is none or more than one.
func (ix *Index) CustomerByEmail(email string) (ref string) {
	h := emailHash(email)
	if h == "" {
		return ""
	}
	for _, c := range ix.d.Customers {
		if c.Email == h {
			if ref != "" {
				return ""
			}
			ref = c.Ref
		}
	}
	return ref
}

func firstOf(list ...string) string {
	for _, s := range list {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// ServerOf is the server of a service of the view, by the reference its
// panel gives it. "" when it is not surely theirs, or when someone else has
// a service on it too.
func (v *View) ServerOf(inv *core.Inventory, id string) string {
	s, ok := v.Service(id)
	if !ok || s.Server == nil {
		return ""
	}
	links := slices.Concat(inv.Links, inv.VMLinks)
	server := ""
	for _, l := range links {
		if l.Safe() && l.Service.String() == s.ref {
			server = l.Server.String()
		}
	}
	for _, l := range links {
		if l.Safe() && l.Server.String() == server && !slices.ContainsFunc(v.Services, func(x Service) bool { return x.ref == l.Service.String() }) {
			return ""
		}
	}
	return server
}
