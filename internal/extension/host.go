package extension

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/drift"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

const (
	maxPageItems  = 200
	storageQuota  = 10 << 20
	portalQuota   = 50 << 20 // when its customers write too
	customerKeys  = 50       // for each customer
	customerKey   = 64       // bytes
	customerValue = 16 << 10
	maxValue      = 64 << 10
	maxKey        = 128
	maxKeysListed = 1000
	alertRate     = 10.0 / 3600 // per second: ten an hour
	alertBurst    = 5.0
)

func fail(code int, msg string) *protocol.Error { return &protocol.Error{Code: code, Message: msg} }

// methodPerm is the permission of each call; "" for what an extension does
// with its own things.
var methodPerm = map[string]string{
	protocol.MethodSourcesList:   PermSources,
	protocol.MethodIssuesList:    PermIssues,
	protocol.MethodAlertPublish:  PermAlerts,
	protocol.MethodPropose:       PermPropose,
	protocol.MethodPublish:       PermPublish,
	protocol.MethodNotify:        PermNotify,
	protocol.MethodProbe:         PermProbe,
	protocol.MethodLink:          PermServerLink,
	protocol.MethodLinks:         PermServerLink,
	protocol.MethodProposals:     PermPropose,
	protocol.MethodTransfers:     PermTransfers,
	protocol.MethodJobStart:      PermJobs,
	protocol.MethodJobList:       PermJobs,
	protocol.MethodJobCancel:     PermJobs,
	protocol.MethodJobProgress:   PermJobs,
	protocol.MethodInventoryList: "", // depends on the kind, see kindPerm
	protocol.MethodFetch:         "", // depends on the address, see fetch
	protocol.MethodStorageGet:    "",
	protocol.MethodStorageSet:    "",
	protocol.MethodStorageDelete: "",
	protocol.MethodStorageList:   "",
}

var kindPerm = map[string]string{
	protocol.KindServers: PermInfra, protocol.KindNodes: PermInfra, protocol.KindBackups: PermInfra,
	protocol.KindCustomers: PermCustomers, protocol.KindServices: PermCustomers,
	protocol.KindDomains: PermNetwork, protocol.KindTunnels: PermNetwork,
}

func (ses *session) can(perm string) bool { return slices.Contains(ses.granted, perm) }

func (ses *session) forbidden(what string) *protocol.Error {
	ses.r.log.add(ses.r.s.Now(), "cairn", "refusé, permission absente : "+what)
	return fail(protocol.CodeForbidden, "permission not granted: "+what)
}

// handle answers a request of the extension: token first, then permission.
func (ses *session) handle(ctx context.Context, m *protocol.Message) (any, *protocol.Error) {
	got := sha256.Sum256([]byte(m.Token))
	if subtle.ConstantTimeCompare(got[:], ses.tokenHash[:]) != 1 || ses.revoked.Load() {
		return nil, fail(protocol.CodeUnauthorized, "unknown or revoked token")
	}
	if ses.customer != "" && !ses.customerMay(m.Method) {
		return nil, ses.forbidden(m.Method + " (page d'un client)")
	}
	perm, ok := methodPerm[m.Method]
	if !ok {
		return nil, fail(protocol.CodeUnknownMethod, "unknown method "+cut(m.Method, 60))
	}
	if perm != "" && !ses.can(perm) {
		return nil, ses.forbidden(perm)
	}
	decode := func(v any) *protocol.Error {
		if err := json.Unmarshal(m.Params, v); err != nil {
			return fail(protocol.CodeInvalidParams, "invalid params: "+err.Error())
		}
		return nil
	}
	switch m.Method {
	case protocol.MethodInventoryList:
		var p protocol.InventoryListParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return ses.inventoryList(ctx, p)
	case protocol.MethodSourcesList:
		inv, err := ses.r.s.inventory(ctx)
		if err != nil {
			return nil, ses.unavailable(err)
		}
		return sourcesOf(inv), nil
	case protocol.MethodIssuesList:
		inv, err := ses.r.s.inventory(ctx)
		if err != nil {
			return nil, ses.unavailable(err)
		}
		return issuesOf(inv), nil
	case protocol.MethodAlertPublish:
		var p protocol.AlertParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return struct{}{}, ses.publishAlert(ctx, p)
	case protocol.MethodPublish:
		var p protocol.PublishParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := ses.publishEvent(ctx, p); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	case protocol.MethodNotify:
		var p protocol.CustomerNotice
		if err := decode(&p); err != nil {
			return nil, err
		}
		return ses.notify(ctx, p)
	case protocol.MethodProbe:
		var p protocol.ProbeParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return ses.probe(ctx, p)
	case protocol.MethodLink:
		var p protocol.LinkParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return ses.link(ctx, p)
	case protocol.MethodLinks:
		return ses.links(ctx)
	case protocol.MethodPropose:
		var p protocol.ProposeParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return ses.propose(ctx, p)
	case protocol.MethodProposals:
		return ses.proposals(ctx)
	case protocol.MethodTransfers:
		return ses.transfers(ctx)
	case protocol.MethodJobStart:
		var p protocol.JobStartParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return ses.startJob(ctx, p)
	case protocol.MethodJobList:
		return ses.listJobs(ctx)
	case protocol.MethodJobCancel:
		var p protocol.JobStopParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return ses.cancelJob(ctx, p.ID)
	case protocol.MethodJobProgress:
		var p protocol.JobProgressParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return ses.progress(p)
	case protocol.MethodFetch:
		var p protocol.FetchParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return ses.fetch(ctx, p)
	}
	var p protocol.StorageParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	return ses.store(ctx, m.Method, p)
}

// transfers hides what the extension may not read elsewhere either.
func (ses *session) transfers(ctx context.Context) (any, *protocol.Error) {
	out := protocol.Transfers{}
	if f := ses.r.s.Transfers; f != nil {
		var err error
		if out, err = f(ctx); err != nil {
			return nil, ses.unavailable(err)
		}
	}
	out.Transfers, out.Requests = append([]protocol.Transfer{}, out.Transfers...), append([]protocol.TransferRequest{}, out.Requests...)
	for i := range out.Transfers {
		t := &out.Transfers[i]
		if !ses.can(PermInfra) {
			t.Server = ""
		}
		if !ses.can(PermCustomers) {
			t.Service = ""
		}
		t.PortalService = portalService(t.Service)
	}
	for i := range out.Requests {
		q := &out.Requests[i]
		if !ses.can(PermCustomers) {
			q.Customer, q.Service = "", ""
		}
		q.PortalService = portalService(q.Service)
	}
	return out, nil
}

// portalService is the identifier the pages of a customer have for a service.
func portalService(ref string) string {
	if ref == "" {
		return ""
	}
	return tenant.ID(ref)
}

func (ses *session) unavailable(err error) *protocol.Error {
	// The detail may name internal addresses: it goes to Cairn's log.
	ses.r.s.Logf("extension %s : %v", ses.r.ext.ID, err)
	return fail(protocol.CodeUnavailable, "Cairn cannot answer now")
}

func (ses *session) store(ctx context.Context, method string, p protocol.StorageParams) (any, *protocol.Error) {
	st, id := ses.r.s.Store, ses.r.ext.ID
	own := "" // before the keys of a customer, which it does not see
	if ses.customer != "" {
		own = protocol.CustomerKey(ses.customer, "")
		if len(p.Key) > customerKey || len(p.Prefix) > customerKey {
			return nil, fail(protocol.CodeInvalidParams, "key: 64 bytes at most for a customer")
		}
	}
	badKey := func(k string) bool { return len(k) > maxKey || !utf8.ValidString(k) || strings.ContainsRune(k, 0) }
	if method != protocol.MethodStorageList && (p.Key == "" || badKey(p.Key)) || badKey(p.Prefix) {
		return nil, fail(protocol.CodeInvalidParams, "key: 1 to 128 bytes of UTF-8")
	}
	var err error
	switch method {
	case protocol.MethodStorageGet:
		var v json.RawMessage
		if v, err = st.ExtensionData(ctx, id, own+p.Key); err == nil {
			return protocol.StorageValue{Value: v}, nil
		}
	case protocol.MethodStorageSet:
		if len(p.Value) == 0 {
			return nil, fail(protocol.CodeInvalidParams, "value: missing")
		}
		if len(p.Value) > maxValue {
			return nil, fail(protocol.CodeQuota, "value: 64 KiB at most")
		}
		if own != "" && len(p.Value) > customerValue {
			return nil, fail(protocol.CodeQuota, "value: 16 KiB at most for a customer")
		}
		if err = ses.write(ctx, own, own+p.Key, p.Value); err == nil {
			ses.touched(p.Key)
			return struct{}{}, nil
		}
	case protocol.MethodStorageDelete:
		if err = st.DeleteExtensionData(ctx, id, own+p.Key); err == nil {
			ses.touched(p.Key)
			return struct{}{}, nil
		}
	case protocol.MethodStorageList:
		var keys []string
		if keys, err = st.ExtensionKeys(ctx, id, own+p.Prefix, maxKeysListed); err == nil {
			for i := range keys {
				keys[i] = strings.TrimPrefix(keys[i], own)
			}
			return protocol.StorageKeys{Keys: append([]string{}, keys...)}, nil
		}
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, fail(protocol.CodeNotFound, "no such key")
	case errors.Is(err, store.ErrQuota):
		return nil, fail(protocol.CodeQuota, "storage is full")
	}
	return nil, ses.unavailable(err)
}

// customerMay: what a process that knows one customer can ask for. It only
// acts while it handles a form they sent, never to draw their page.
func (ses *session) customerMay(method string) bool {
	switch method {
	case protocol.MethodFetch:
		return true
	case protocol.MethodPropose, protocol.MethodProbe, protocol.MethodLink:
		return ses.can(PermEntries) && ses.acting.Load()
	case protocol.MethodProposals, protocol.MethodLinks:
		return ses.can(PermEntries)
	}
	return ses.can(PermEntries) && storageMethods[method]
}

var storageMethods = map[string]bool{protocol.MethodStorageGet: true, protocol.MethodStorageSet: true, protocol.MethodStorageDelete: true, protocol.MethodStorageList: true}

// write keeps to the quotas. Several programs of one extension may write:
// they are counted one at a time.
func (ses *session) write(ctx context.Context, own, key string, v json.RawMessage) error {
	r := ses.r
	r.storage.Lock()
	defer r.storage.Unlock()
	st, id := r.s.Store, r.ext.ID
	if own != "" {
		keys, err := st.ExtensionKeys(ctx, id, own, customerKeys+1)
		if err != nil {
			return err
		}
		if len(keys) >= customerKeys && !slices.Contains(keys, key) {
			return store.ErrQuota
		}
	}
	return st.SetExtensionData(ctx, id, key, v, quotaOf(ses.granted))
}

func quotaOf(granted []string) int {
	if slices.Contains(granted, PermEntries) {
		return portalQuota
	}
	return storageQuota
}

// touched has the page of a customer drawn again, when the program that runs
// all the time changes what it shows.
func (ses *session) touched(key string) {
	rest, ok := strings.CutPrefix(key, protocol.CustomerPrefix)
	if customer, _, found := strings.Cut(rest, "/"); ok && found && ses.customer == "" {
		ses.r.s.stale.Store([2]string{ses.r.ext.ID, strings.ReplaceAll(customer, protocol.CustomerSlash, "/")}, true)
	}
}

func (ses *session) publishAlert(ctx context.Context, p protocol.AlertParams) *protocol.Error {
	if strings.TrimSpace(p.Title) == "" || utf8.RuneCountInString(p.Title) > 200 || len(p.Lines) > 15 {
		return fail(protocol.CodeInvalidParams, "title: 1 to 200 characters; lines: 15 at most")
	}
	for i := range p.Lines {
		p.Lines[i] = cut(p.Lines[i], 300)
	}
	if !ses.alerts.take(ses.r.s.Now()) {
		return fail(protocol.CodeRateLimited, "too many alerts: 10 per hour")
	}
	log := func(what string) { ses.r.log.add(ses.r.s.Now(), "cairn", what+" : "+p.Title) }
	if !ses.r.s.Alerts.Enabled() {
		log("alerte non envoyée, aucun canal n'est réglé dans Cairn")
		return fail(protocol.CodeUnavailable, "no alert channel is configured in Cairn")
	}
	if !ses.r.s.Alerts.Extension(ctx, ses.m.Name, p.Title, p.Lines, p.Resolved) {
		log("alerte non envoyée, aucun canal ne l'a prise")
		return fail(protocol.CodeUnavailable, "no alert channel took it")
	}
	log("alerte envoyée")
	return nil
}

// --- inventory -----------------------------------------------------------------

type inventoryCache struct {
	mu   sync.Mutex
	at   time.Time // when it was checked
	inv  *core.Inventory
	time time.Time
}

const inventoryFresh = 2 * time.Second

// inventory returns the last saved inventory. It is shared by every
// extension: nobody may change it.
func (s *Supervisor) inventory(ctx context.Context) (*core.Inventory, error) {
	return s.inventorySince(ctx, inventoryFresh)
}

// inventorySince accepts a copy checked less than age ago.
func (s *Supervisor) inventorySince(ctx context.Context, age time.Duration) (*core.Inventory, error) {
	c := &s.inv
	c.mu.Lock()
	defer c.mu.Unlock()
	now := s.Now()
	if c.inv != nil && now.Sub(c.at) < age {
		return c.inv, nil
	}
	at, err := s.Store.InventoryTime(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return &core.Inventory{}, nil
	}
	if err != nil {
		return nil, err
	}
	if c.inv == nil || !at.Equal(c.time) {
		inv, err := s.Store.LatestInventory(ctx)
		if err != nil {
			return nil, err
		}
		c.inv, c.time = inv, at
	}
	c.at = now
	return c.inv, nil
}

func (ses *session) inventoryList(ctx context.Context, p protocol.InventoryListParams) (any, *protocol.Error) {
	perm, ok := kindPerm[p.Kind]
	if !ok {
		return nil, fail(protocol.CodeInvalidParams, "kind: unknown "+cut(p.Kind, 40))
	}
	if !ses.can(perm) {
		return nil, ses.forbidden(perm)
	}
	if p.Offset < 0 || p.Limit < 0 {
		return nil, fail(protocol.CodeInvalidParams, "offset, limit: 0 or more")
	}
	if p.Limit == 0 || p.Limit > maxPageItems {
		p.Limit = maxPageItems
	}
	inv, err := ses.r.s.inventory(ctx)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	inv = inv.Known()
	var items any
	total := 0
	switch p.Kind {
	case protocol.KindServers:
		items, total = page(inv.Servers, p, serverOf)
	case protocol.KindNodes:
		items, total = page(inv.Nodes, p, nodeOf)
	case protocol.KindBackups:
		items, total = page(inv.Backups, p, backupOf)
	case protocol.KindCustomers:
		items, total = page(inv.Customers, p, func(c core.Customer) protocol.Customer {
			return protocol.Customer{Ref: c.Ref.String(), Name: c.Name, Email: c.Email}
		})
	case protocol.KindServices:
		on := map[string]string{}
		if ses.can(PermInfra) {
			for _, l := range inv.Links {
				if l.Safe() {
					on[l.Service.String()] = l.Server.String()
				}
			}
		}
		items, total = page(inv.Services, p, func(s core.Service) protocol.Service {
			out := serviceOf(s)
			out.Server = on[out.Ref]
			return out
		})
	case protocol.KindDomains:
		items, total = page(domainsOf(inv), p, func(d protocol.Domain) protocol.Domain { return d })
	case protocol.KindTunnels:
		items, total = page(inv.Tunnels, p, func(t core.Tunnel) protocol.Tunnel {
			return protocol.Tunnel{Ref: t.Ref.String(), Name: t.Name, Status: t.Status}
		})
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return nil, ses.unavailable(err)
	}
	return protocol.InventoryListResult{CollectedAt: inv.CollectedAt, Total: total, Items: raw}, nil
}

func page[T, U any](list []T, p protocol.InventoryListParams, f func(T) U) ([]U, int) {
	from := min(p.Offset, len(list))
	to := min(from+p.Limit, len(list))
	out := make([]U, 0, to-from)
	for _, x := range list[from:to] {
		out = append(out, f(x))
	}
	return out, len(list)
}

// The owner's address is personal data: a server does not give it.
func serverOf(s core.Server) protocol.Server {
	out := protocol.Server{Ref: s.Ref.String(), Name: s.Name, NodeID: s.NodeID, Suspended: s.Suspended, UUID: s.UUID}
	for _, ip := range s.IPs {
		out.IPs = append(out.IPs, ip.String())
	}
	for _, ep := range s.Endpoints {
		out.Endpoints = append(out.Endpoints, ep.String())
	}
	return out
}

func nodeOf(n core.Node) protocol.Node {
	return protocol.Node{Ref: n.Ref.String(), Name: n.Name, FQDN: n.FQDN, Status: n.Status, Maintenance: n.Maintenance}
}

func backupOf(b core.Backup) protocol.Backup {
	out := protocol.Backup{Ref: b.Ref.String(), Time: b.CreatedAt, Bytes: b.Size, Failed: b.Failed(),
		Name: b.Name, Running: b.Status == core.BackupRunning, Verified: b.Verified, Protected: b.Protected}
	if b.Target != nil {
		out.Target = b.Target.String()
	}
	return out
}

func serviceOf(s core.Service) protocol.Service {
	return protocol.Service{Ref: s.Ref.String(), CustomerEmail: s.CustomerEmail, Product: s.Product, Name: s.Name, Status: string(s.Status), DueDate: s.DueDate}
}

// domainsOf puts the address records and the others together.
func domainsOf(inv *core.Inventory) []protocol.Domain {
	var out []protocol.Domain
	for _, r := range inv.IPs {
		if r.Label == "" {
			continue
		}
		typ := "A"
		if r.Addr.Is6() {
			typ = "AAAA"
		}
		out = append(out, protocol.Domain{Ref: r.Ref.String(), Name: r.Label, Type: typ, Target: r.Addr.String()})
	}
	for _, r := range inv.Records {
		out = append(out, protocol.Domain{Ref: r.Ref.String(), Name: r.Name, Type: r.Type, Target: r.Target})
	}
	return out
}

func sourcesOf(inv *core.Inventory) []protocol.Source {
	errs := map[string]string{}
	for _, e := range inv.Errors {
		errs[e.Source] = e.Err
	}
	out := []protocol.Source{}
	for _, s := range inv.Sources {
		x := protocol.Source{Name: s.Name, Type: s.System, Kind: string(s.Kind), OK: s.OK, Error: errs[s.Name]}
		if !s.KeptAt.IsZero() {
			x.KeptAt = &s.KeptAt
		}
		out = append(out, x)
	}
	return out
}

func issuesOf(inv *core.Inventory) []protocol.Issue {
	out := []protocol.Issue{}
	for _, f := range drift.Analyze(inv).Findings {
		if len(out) == 1000 {
			break
		}
		out = append(out, issueOf(f))
	}
	return out
}

func issueOf(f drift.Finding) protocol.Issue {
	i := protocol.Issue{Code: f.Code, Severity: string(f.Severity), Message: f.Message, Target: f.Source}
	for _, r := range []*core.SourceRef{f.Service, f.Server, f.DNS, f.Node, f.Backup} {
		if r != nil {
			i.Target = r.String()
			break
		}
	}
	return i
}
