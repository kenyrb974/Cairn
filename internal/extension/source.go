package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// An extension may bring what a system Cairn does not know holds: servers
// and machines, backups, domains, customers and their services, each with its
// own permission. Only `cairn web` runs extensions, but several commands save
// an inventory: what the extension gives is therefore checked and stored, and
// every command reads that copy.

const (
	maxCollected = 5000 // servers, and as many machines
	maxBackups   = 20000
	maxZones     = 1000
	maxBilled    = 10000 // customers, and as many services
	maxRecords   = 20000
	maxIPs       = 64
	maxAgeHours  = 365 * 24
	// ahead: a backup dated later than that would look recent for ever.
	ahead = time.Hour
	// staleSource: after that, its objects are no longer believed.
	staleSource = 30 * time.Minute
	// freshWait: right after a start, the first answer is on its way.
	freshWait = 15 * time.Second
)

var nativeRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@-]{0,99}$`)

// collected turns the answer into objects of the inventory, or refuses it
// whole: half a list would look like servers that disappeared.
func collected(id string, granted []string, c *protocol.Collected, now time.Time) (*core.Partial, error) {
	for _, x := range []struct {
		perm, what string
		n, max     int
	}{
		{PermProvide, "serveurs", len(c.Servers), maxCollected},
		{PermProvide, "machines", len(c.Nodes), maxCollected},
		{PermBackups, "sauvegardes", len(c.Backups), maxBackups},
		{PermDomains, "domaines", len(c.Zones), maxZones},
		{PermBilling, "clients", len(c.Customers), maxBilled},
		{PermBilling, "services", len(c.Services), maxBilled},
	} {
		if x.n > 0 && !slices.Contains(granted, x.perm) {
			return nil, fmt.Errorf("%s envoyés sans la permission %s", x.what, x.perm)
		}
		if x.n > x.max {
			return nil, fmt.Errorf("plus de %d %s", x.max, x.what)
		}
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
		for _, d := range []struct{ perm, does string }{{PermRestart, core.DoesRestart}, {PermVault, core.DoesBackups}} {
			if slices.Contains(granted, d.perm) {
				out.Does = append(out.Does, d.does)
			}
		}
		p.Servers = append(p.Servers, out)
	}
	if c.BackupMaxAgeHours < 0 || c.BackupMaxAgeHours > maxAgeHours {
		return nil, fmt.Errorf("backup_max_age_hours : attendu de 0 à %d", maxAgeHours)
	}
	seen := map[string]bool{}
	for _, b := range c.Backups {
		if err := check(seen, "sauvegarde", b.ID, b.Name); err != nil {
			return nil, err
		}
		out, err := backupFrom(id, b, servers, now)
		if err != nil {
			return nil, fmt.Errorf("sauvegarde %q : %w", b.ID, err)
		}
		p.Backups = append(p.Backups, out)
	}
	if err := zonesFrom(id, c.Zones, p); err != nil {
		return nil, err
	}
	if err := billingFrom(id, slices.Contains(granted, PermLink), c, servers, p); err != nil {
		return nil, err
	}
	return p, nil
}

func backupFrom(id string, b protocol.CollectedBackup, servers map[string]bool, now time.Time) (core.Backup, error) {
	out := core.Backup{Ref: core.SourceRef{System: core.SystemExtension, Instance: id + backupsSource, ID: b.ID}, Name: cut(b.Name, 300),
		Location: cut(b.Location, 200), Size: b.Size, CreatedAt: b.CreatedAt.UTC(), Status: core.BackupStatus(b.Status), Verified: b.Verified, Encrypted: b.Encrypted}
	switch out.Status {
	case core.BackupOK, core.BackupFailed, core.BackupRunning:
	default:
		return out, errors.New("status attendu ok, failed ou running")
	}
	switch {
	case b.Verified != "" && b.Verified != "ok" && b.Verified != "failed":
		return out, errors.New("verified attendu ok ou failed")
	case b.Size < 0:
		return out, errors.New("taille négative")
	case b.CreatedAt.IsZero() || b.CreatedAt.After(now.Add(ahead)):
		return out, errors.New("created_at absent ou dans le futur")
	}
	n := 0
	if b.ServerID != "" {
		if !servers[b.ServerID] {
			return out, fmt.Errorf("serveur %q inconnu", cut(b.ServerID, 60))
		}
		n, out.Hint = n+1, core.BackupHint{Kind: core.HintRef, ID: core.SourceRef{System: core.SystemExtension, Instance: id, ID: b.ServerID}.String()}
	}
	if b.Server != "" {
		n, out.Hint = n+1, core.BackupHint{Kind: core.HintRef, ID: cut(b.Server, 300)}
	}
	if b.VMID != "" {
		n, out.Hint = n+1, core.BackupHint{Kind: core.HintVMID, ID: cut(b.VMID, 20)}
	}
	if n > 1 {
		return out, errors.New("un seul de server_id, server et vmid")
	}
	if n == 0 {
		out.Hint = core.GuessHint(b.Name, "")
	}
	return out, nil
}

var (
	labelRE = `[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?`
	dnsRE   = regexp.MustCompile(`^(\*\.)?(` + labelRE + `\.)*` + labelRE + `$`)
)

func dnsName(raw string) (string, bool) {
	n := core.CleanHost(raw)
	return n, len(n) <= 253 && dnsRE.MatchString(n)
}

func zonesFrom(id string, zones []protocol.CollectedZone, p *core.Partial) error {
	ref := func(native string) core.SourceRef {
		return core.SourceRef{System: core.SystemExtension, Instance: id + domainsSource, ID: native}
	}
	names, ids := map[string]bool{}, map[string]bool{}
	for _, z := range zones {
		zone, ok := dnsName(z.Name)
		if !ok || !strings.Contains(zone, ".") || strings.HasPrefix(zone, "*") {
			return fmt.Errorf("domaine %q invalide", cut(z.Name, 60))
		}
		if names[zone] {
			return fmt.Errorf("domaine %q en double", zone)
		}
		names[zone] = true
		p.Zones = append(p.Zones, core.Zone{Ref: ref(zone), Name: zone, Status: "active"})
		for _, r := range z.Records {
			if len(ids) >= maxRecords {
				return fmt.Errorf("plus de %d enregistrements DNS", maxRecords)
			}
			if !nativeRE.MatchString(r.ID) || ids[r.ID] {
				return fmt.Errorf("domaine %q : identifiant d'enregistrement %q invalide ou en double", zone, cut(r.ID, 60))
			}
			ids[r.ID] = true
			name, ok := dnsName(r.Name)
			if !ok || name != zone && !strings.HasSuffix(name, "."+zone) {
				return fmt.Errorf("enregistrement %q : le nom %q n'est pas dans %s", r.ID, cut(r.Name, 60), zone)
			}
			switch r.Type {
			case "A", "AAAA":
				ip, err := netip.ParseAddr(r.Value)
				if err != nil || ip.Zone() != "" || ip.Is4() != (r.Type == "A") {
					return fmt.Errorf("enregistrement %q : adresse %q invalide", r.ID, cut(r.Value, 60))
				}
				p.IPs = append(p.IPs, core.IPRecord{Ref: ref(r.ID), Addr: ip.Unmap(), Assigned: true, Label: name, Zone: zone})
			case "CNAME", "SRV":
				to, ok := dnsName(r.Value)
				if !ok || r.Type == "SRV" && r.Port == 0 {
					return fmt.Errorf("enregistrement %q : cible %q invalide ou port absent", r.ID, cut(r.Value, 60))
				}
				rec := core.DNSRecord{Ref: ref(r.ID), Type: r.Type, Name: name, Target: to, Zone: zone}
				if r.Type == "SRV" {
					rec.Port = r.Port
				}
				p.Records = append(p.Records, rec)
			default:
				return fmt.Errorf("enregistrement %q : type %q, attendu A, AAAA, CNAME ou SRV", r.ID, cut(r.Type, 10))
			}
		}
	}
	return nil
}

// billingFrom adds the customers and what they pay for. A service belongs to
// a customer of the same answer: an address is never enough.
func billingFrom(id string, mayLink bool, c *protocol.Collected, servers map[string]bool, p *core.Partial) error {
	ref := func(native string) core.SourceRef {
		return core.SourceRef{System: core.SystemExtension, Instance: id + billingSource, ID: native}
	}
	customers, services := map[string]core.Customer{}, map[string]bool{}
	for _, x := range c.Customers {
		if _, twice := customers[x.ID]; twice || !nativeRE.MatchString(x.ID) {
			return fmt.Errorf("client : identifiant %q invalide ou en double", cut(x.ID, 60))
		}
		out := core.Customer{Ref: ref(x.ID), Name: cut(strings.TrimSpace(x.Name), 120)}
		if x.Email != "" {
			a, err := mail.ParseAddress(x.Email)
			if err != nil || a.Name != "" || len(a.Address) > 254 {
				return fmt.Errorf("client %q : adresse e-mail invalide", x.ID)
			}
			out.Email = a.Address
		}
		if out.Name == "" && out.Email == "" {
			return fmt.Errorf("client %q sans nom ni adresse e-mail", x.ID)
		}
		customers[x.ID] = out
		p.Customers = append(p.Customers, out)
	}
	for _, x := range c.Services {
		owner, known := customers[x.CustomerID]
		switch {
		case services[x.ID] || !nativeRE.MatchString(x.ID):
			return fmt.Errorf("service : identifiant %q invalide ou en double", cut(x.ID, 60))
		case strings.TrimSpace(x.Name) == "":
			return fmt.Errorf("service %q sans nom", x.ID)
		case !known:
			return fmt.Errorf("service %q : client %q inconnu", x.ID, cut(x.CustomerID, 60))
		case !serviceStatus(x.Status):
			return fmt.Errorf("service %q : status %q, attendu active, suspended, expired, cancelled ou pending", x.ID, cut(x.Status, 20))
		case x.ServerID != "" && x.Server != "":
			return fmt.Errorf("service %q : un seul de server_id et server", x.ID)
		case x.ServerID != "" && !servers[x.ServerID]:
			return fmt.Errorf("service %q : serveur %q inconnu", x.ID, cut(x.ServerID, 60))
		case x.Server != "" && !mayLink:
			return fmt.Errorf("service %q : server envoyé sans la permission %s", x.ID, PermLink)
		case len(x.IPs) > maxIPs:
			return fmt.Errorf("service %q : plus de %d adresses", x.ID, maxIPs)
		}
		services[x.ID] = true
		out := core.Service{Ref: ref(x.ID), CustomerID: x.CustomerID, CustomerEmail: owner.Email, Product: cut(x.Product, 120), Name: cut(x.Name, 120),
			Status: core.ServiceStatus(x.Status), DueDate: x.DueDate.UTC(), CreatedAt: x.CreatedAt.UTC()}
		for _, raw := range x.IPs {
			ip, err := netip.ParseAddr(raw)
			if err != nil || ip.Zone() != "" {
				return fmt.Errorf("service %q : adresse IP %q invalide", x.ID, cut(raw, 60))
			}
			out.IPs = append(out.IPs, ip.Unmap())
		}
		if x.ServerID != "" {
			out.ServerRef = core.SourceRef{System: core.SystemExtension, Instance: id, ID: x.ServerID}.String()
		}
		if x.Server != "" {
			// What another extension brings is not its to link.
			system, _, _ := strings.Cut(x.Server, ":")
			if system == core.SystemExtension || strings.Count(x.Server, ":") < 2 || len(x.Server) > 300 {
				return fmt.Errorf("service %q : server %q, attendu la référence d'un serveur d'un panel", x.ID, cut(x.Server, 60))
			}
			out.ServerRef, out.PanelType = x.Server, system
		}
		p.Services = append(p.Services, out)
	}
	return nil
}

func serviceStatus(s string) bool {
	return slices.Contains([]core.ServiceStatus{core.StatusActive, core.StatusSuspended, core.StatusExpired, core.StatusCancelled, core.StatusPending}, core.ServiceStatus(s))
}

// readSource asks for the objects from time to time, and stores them.
func (ses *session) readSource(ctx context.Context) {
	if !slices.ContainsFunc(parts, func(p part) bool { return ses.can(p.perm) }) {
		return
	}
	s := ses.r.s
	for {
		if err := ses.collect(ctx); err != nil && ctx.Err() == nil {
			ses.r.log.add(s.Now(), "cairn", "liste non lue : "+err.Error())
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
	if _, err := collected(ses.r.ext.ID, ses.granted, &got, ses.r.s.Now()); err != nil {
		return err
	}
	raw, err := json.Marshal(got)
	if err != nil {
		return err
	}
	return ses.r.s.Store.SetExtensionObjects(c, store.ExtensionObjects{ID: ses.r.ext.ID, At: ses.r.s.Now().UTC(), Objects: string(raw)})
}

const collectTimeout = time.Minute

// The name of a source is also the instance of what it brings, and a source
// is of one kind: the parts of an answer are as many sources.
const (
	backupsSource = core.ExtensionBackups
	domainsSource = "/domains"
	billingSource = core.ExtensionBilling
)

type part struct {
	perm, suffix string
	kind         core.Kind
}

var parts = []part{
	{PermProvide, "", core.KindPanel},
	{PermBackups, backupsSource, core.KindBackup},
	{PermDomains, domainsSource, core.KindNetwork},
	{PermBilling, billingSource, core.KindBilling},
}

// provides tells which parts of the inventory this extension brings now.
func provides(e store.Extension) (out []part) {
	if !e.Enabled || e.RevokedAt != nil {
		return nil
	}
	m, err := ManifestOf(e, e.Version)
	if err != nil {
		return nil
	}
	for _, p := range parts {
		if slices.Contains(e.Granted, p.perm) && slices.Contains(m.Permissions, p.perm) {
			out = append(out, p)
		}
	}
	return out
}

// Sources are the extensions that bring something, as sources of the
// inventory. One that was stopped is no longer a source: its servers leave
// without being reported as deleted.
func Sources(ctx context.Context, st store.ExtensionStore) []core.Collector {
	list, err := st.Extensions(ctx)
	if err != nil {
		return []core.Collector{&source{id: "extensions", part: parts[0], err: err}}
	}
	var out []core.Collector
	for _, e := range list {
		for _, p := range provides(e) {
			out = append(out, &source{id: e.ID, part: p, granted: e.Granted, st: st, wait: freshWait})
		}
	}
	return out
}

type source struct {
	id      string
	part    part
	granted []string
	st      store.ExtensionStore
	wait    time.Duration
	err     error
	maxAge  time.Duration // of a backup, as the extension says; set by Collect
}

func (s *source) Name() string          { return s.id + s.part.suffix }
func (s *source) System() string        { return core.SystemExtension }
func (s *source) Kind() core.Kind       { return s.part.kind }
func (s *source) MaxAge() time.Duration { return s.maxAge }

// only keeps what this source is for.
func (s *source) only(p *core.Partial) *core.Partial {
	switch s.part.kind {
	case core.KindBackup:
		return &core.Partial{Backups: p.Backups}
	case core.KindNetwork:
		return &core.Partial{Zones: p.Zones, IPs: p.IPs, Records: p.Records}
	case core.KindBilling:
		return &core.Partial{Customers: p.Customers, Services: p.Services}
	}
	return &core.Partial{Nodes: p.Nodes, Servers: p.Servers}
}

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
			p, err := collected(s.id, s.granted, &c, time.Now())
			if err != nil {
				return nil, err
			}
			s.maxAge = time.Duration(c.BackupMaxAgeHours) * time.Hour
			return s.only(p), nil
		}
		if time.Now().After(end) || !pause(ctx, 500*time.Millisecond) {
			if err != nil {
				return nil, errors.New("cette extension n'a encore rien envoyé : regarde son journal")
			}
			return nil, fmt.Errorf("cette extension n'a rien envoyé depuis le %s UTC : regarde son journal", o.At.UTC().Format("02/01/2006 15:04"))
		}
	}
}
