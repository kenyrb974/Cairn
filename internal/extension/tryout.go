package extension

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/jobs"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/store/memory"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/turn"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Tryout runs an extension for its author, as Cairn does and with the same
// refusals, on an invented inventory. Nothing is kept. Only its requests to
// other systems are real.
type Tryout struct {
	Archive         []byte
	Version         string            // of Cairn
	Config          map[string]string // settings, secrets included
	Lang            string            // fr or en
	Page            string            // "path?query": this page only
	Form            string            // sent from Page, with Values
	Values          map[string]string // what a person would type
	Job             string            // a long work to run, with JobArgs
	JobArgs         string            // JSON
	API             string            // "path?query" to ask the API
	AllowUnconfined bool
}

// TryStep is one thing that was asked.
type TryStep struct {
	Kind string         `json:"kind"` // page, widget, portal, home, collect, invoices, task, form, job, api
	Name string         `json:"name,omitempty"`
	View *protocol.View `json:"view,omitempty"`
	Note string         `json:"note,omitempty"`
	Err  string         `json:"error,omitempty"`
}

type TryResult struct {
	Confinement string    `json:"confinement"`
	Steps       []TryStep `json:"steps"`
	Alerts      []string  `json:"alerts"` // it would have sent
	Log         []string  `json:"log"`
}

// Failed counts the steps that went wrong.
func (r *TryResult) Failed() (n int) {
	for _, s := range r.Steps {
		if s.Err != "" {
			n++
		}
	}
	return n
}

// Run starts the extension, asks what its manifest announces, and stops it.
// When it does not even start, the result still holds its journal.
func (t Tryout) Run(ctx context.Context) (*TryResult, error) {
	dir, err := os.MkdirTemp("", "cairn-try-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	st := memory.New()
	inv := tryInventory(time.Now().UTC().Truncate(time.Second))
	if err := st.SaveInventory(ctx, inv); err != nil {
		return nil, err
	}
	alerts := &tryAlerts{}
	timing := DefaultTiming
	timing.Poll, timing.MaxFailures = 200*time.Millisecond, 1
	box := &secret.Box{Env: rand.Text() + rand.Text()}
	sup := &Supervisor{Store: st, Dir: dir, Version: t.Version, Secrets: box, Zone: "Europe/Paris", Demo: true, Portal: st, Timing: timing,
		Alerts: &alert.Monitor{Notifiers: []alert.Notifier{alerts}}, AllowUnconfined: t.AllowUnconfined,
		Transfers: func(context.Context) (protocol.Transfers, error) { return tryTransfers(inv), nil }}
	admin := &Admin{Store: st, Dir: dir, Version: t.Version, Secrets: box, Wake: sup.Wake, Cut: sup.Cut}

	const who = "try"
	in, err := admin.Install(ctx, who, Offer{Archive: bytes.NewReader(t.Archive), Source: "try", AllowUnsigned: true})
	if err != nil {
		return nil, err
	}
	id := in.Extension.ID
	m, err := ManifestOf(in.Extension, in.Extension.Version)
	if err != nil {
		return nil, err
	}
	if len(t.Config) > 0 {
		if err := admin.Configure(ctx, who, id, t.Config); err != nil {
			return nil, err
		}
	}
	if err := admin.Enable(ctx, who, id, m.Version, m.Permissions); err != nil {
		return nil, err
	}

	run, stop := context.WithCancel(ctx)
	var all sync.WaitGroup
	queue := &jobs.Runner{Store: st, Keys: &turn.Keys{}, Limits: JobPools, Now: time.Now}
	sup.RegisterJobs(queue)
	all.Go(func() { queue.Loop(run) })
	all.Go(func() { sup.Run(run) })
	out := &TryResult{Steps: []TryStep{}}
	ses, err := sup.started(ctx, id)
	if err == nil {
		out.Confinement = string(ses.proc.Level)
		out.Steps = t.steps(ctx, sup, ses, inv)
	}
	stop()
	all.Wait()
	out.Alerts = append([]string{}, alerts.list...)
	log, lerr := ReadLog(dir, id, 1000)
	out.Log = append([]string{}, log...)
	return out, errors.Join(err, lerr)
}

// started waits for the extension to run, or to have failed.
func (s *Supervisor) started(ctx context.Context, id string) (*session, error) {
	for {
		all, err := s.Store.ExtensionStatuses(ctx)
		if err != nil {
			return nil, err
		}
		switch st := all[id]; st.State {
		case StateRunning:
			if ses := s.session(id); ses != nil {
				return ses, nil
			}
		case StateFailed, StateIncompatible:
			return nil, fmt.Errorf("elle ne démarre pas : %s", st.Detail)
		}
		if !pause(ctx, 20*time.Millisecond) {
			return nil, ctx.Err()
		}
	}
}

func (t Tryout) steps(ctx context.Context, sup *Supervisor, ses *session, inv *core.Inventory) (out []TryStep) {
	id, m := ses.r.ext.ID, ses.m
	add := func(kind, name string, view *protocol.View, note string, err error) {
		s := TryStep{Kind: kind, Name: name, View: view, Note: note}
		if err != nil {
			s.Err = err.Error()
		}
		out = append(out, s)
	}
	var rights []string // those of an administrator
	for _, r := range m.Rights {
		rights = append(rights, r.Name)
	}
	page := func(address string) {
		path, query, err := splitAddress(address)
		var v *protocol.View
		if err == nil {
			v, err = sup.Page(ctx, id, protocol.PageParams{Path: path, Query: query, Lang: t.Lang, Rights: rights})
		}
		add("page", address, v, "", err)
	}
	if t.Form != "" {
		to, note, err := t.send(ctx, sup, id, rights)
		add("form", t.Form, nil, note, err)
		if err == nil {
			out = append(out, tryJobs(ctx, sup, id)...)
			page(to) // what the person sees next
		}
	}
	if t.Job != "" {
		err := startTryJob(ctx, ses, t.Job, t.JobArgs)
		if err != nil {
			add("job", t.Job, nil, "", err)
		} else {
			out = append(out, tryJobs(ctx, sup, id)...)
		}
	}
	if t.API != "" {
		path, query, err := splitAddress(t.API)
		var answer []byte
		if err == nil {
			answer, err = sup.API(ctx, id, protocol.APIParams{Path: path, Query: query})
		}
		add("api", t.API, nil, string(answer), err)
	}
	if t.Page != "" && t.Form == "" {
		page(t.Page)
	}
	if len(out) > 0 { // only what was asked for
		return out
	}
	if ses.can(PermPage) {
		page("")
		if m.UI != nil {
			for _, p := range m.UI.Pages {
				page(p.Path)
			}
		}
	}
	if ses.can(PermWidget) && m.UI != nil {
		widget := func(name, target string) {
			v, err := sup.Widget(ctx, id, protocol.PageParams{Lang: t.Lang, Query: map[string]string{}, Rights: rights, Widget: name, Target: target})
			add("widget", name, v, "", err)
		}
		if m.UI.Widget != "" || len(m.UI.Widgets) == 0 {
			widget("", "")
		}
		for _, w := range m.UI.Widgets {
			widget(w.Name, map[string]string{OnServer: inv.Servers[0].Ref.String(), OnService: inv.Services[0].Ref.String(), OnCustomer: inv.Customers[0].Ref.String()}[w.On])
		}
	}
	if ses.can(PermPortal) {
		customer := inv.Customers[0].Ref.String()
		view, err := tenant.NewIndex(inv, nil, nil).View(tenant.Access{Customer: customer, Rights: tenant.OwnerRights()}, sup.Now())
		if err == nil {
			err = sup.drawPage(ctx, ses.r, ses.r.ext, customer, view)
		}
		var drawn []tenant.Page
		if err == nil {
			drawn, err = sup.Portal.PortalPages(ctx, customer)
		}
		if err == nil && len(drawn) == 0 {
			err = errors.New("aucune page")
		}
		if err != nil {
			add("portal", "", nil, "", err)
		} else {
			v := drawn[0].Views[t.Lang]
			add("portal", "", &v, "", nil)
			for _, p := range drawn[0].More {
				v := p.Views[t.Lang]
				add("portal", p.Path, &v, "", nil)
			}
			if h := drawn[0].Home; h != nil {
				v := h.Views[t.Lang]
				add("home", "", &v, "", nil)
			}
		}
	}
	if len(provides(ses.r.ext)) > 0 {
		err := ses.collect(ctx)
		note := ""
		if err == nil {
			note, err = collectedNote(ctx, sup, id)
		}
		add("collect", "", nil, note, err)
	}
	if ses.can(PermInvoices) {
		note, err := invoicesNote(ctx, sup, id)
		add("invoices", "", nil, note, err)
	}
	for _, task := range m.Tasks {
		c, cancel := context.WithTimeout(ctx, taskTimeout)
		add("task", task.Name, nil, "", ses.conn.call(c, protocol.MethodTask, protocol.TaskParams{Name: task.Name}, nil))
		cancel()
	}
	return out
}

// splitAddress reads "path?a=b".
func splitAddress(address string) (path string, query map[string]string, err error) {
	path, raw, _ := strings.Cut(address, "?")
	values, err := url.ParseQuery(raw)
	query = map[string]string{}
	for k := range values {
		query[k] = values.Get(k)
	}
	return path, query, err
}

// send fills in a form as the console does, and says which page comes next.
func (t Tryout) send(ctx context.Context, sup *Supervisor, id string, rights []string) (next, note string, err error) {
	path, query, err := splitAddress(t.Page)
	if err != nil {
		return "", "", err
	}
	v, err := sup.Page(ctx, id, protocol.PageParams{Path: path, Query: query, Lang: t.Lang, Rights: rights})
	if err != nil {
		return "", "", err
	}
	f := FormOf(v, t.Form)
	if f == nil {
		return "", "", fmt.Errorf("cette page n'a pas de formulaire « %s »", t.Form)
	}
	for name := range t.Values {
		if !slices.ContainsFunc(f.Fields, func(x protocol.Field) bool { return x.Name == name && x.Type != protocol.FieldHidden }) {
			return "", "", fmt.Errorf("ce formulaire n'a pas de champ « %s » à remplir", name)
		}
	}
	typed := map[string]string{} // a field left alone keeps what the page wrote in it
	for _, x := range f.Fields {
		typed[x.Name] = x.Value
	}
	maps.Copy(typed, t.Values)
	values, problems := ReadForm(f, func(name string) string { return typed[name] })
	if len(problems) > 0 {
		return "", "", errors.New("refusé par Cairn : " + fieldErrors(problems))
	}
	r, err := sup.Submit(ctx, id, f, protocol.FormParams{Path: path, Query: query, Lang: t.Lang, Form: f.Name, Values: values, Rights: rights})
	if err != nil {
		return "", "", err
	}
	if len(r.Errors) > 0 {
		return "", "", errors.New("refusé par l'extension : " + fieldErrors(r.Errors))
	}
	if next = t.Page; r.Path != nil {
		next = *r.Path
	}
	return next, r.Message, nil
}

func fieldErrors(list map[string]string) string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(list)) {
		out = append(out, name+" : "+list[name])
	}
	return strings.Join(out, " | ")
}

func startTryJob(ctx context.Context, ses *session, name, args string) error {
	if !ses.can(PermJobs) {
		return fmt.Errorf("permission %s absente", PermJobs)
	}
	if args != "" && !json.Valid([]byte(args)) {
		return errors.New("les arguments du travail ne sont pas du JSON")
	}
	if _, e := ses.startJob(ctx, protocol.JobStartParams{Name: name, Args: json.RawMessage(args)}); e != nil {
		return e
	}
	return nil
}

// tryJobs waits for the long works that were started.
func tryJobs(ctx context.Context, sup *Supervisor, id string) (out []TryStep) {
	for {
		list, err := sup.jobs.Store.Jobs(ctx, jobsScanned)
		if err != nil {
			return []TryStep{{Kind: "job", Err: err.Error()}}
		}
		list = slices.DeleteFunc(list, func(j store.Job) bool { return j.Extension != id })
		if slices.ContainsFunc(list, store.Job.Open) {
			if !pause(ctx, 50*time.Millisecond) {
				return []TryStep{{Kind: "job", Err: "pas fini à temps : donne plus de temps avec -timeout"}}
			}
			continue
		}
		slices.Reverse(list) // oldest first
		for _, j := range list {
			name, _ := jobParts(j)
			s := TryStep{Kind: "job", Name: name, Err: j.Error}
			for _, x := range j.Steps {
				if x.Note != "" {
					s.Note = x.Note
				}
			}
			if s.Err == "" && j.State != store.JobDone {
				s.Err = cmp.Or(s.Note, j.State)
			}
			if s.Note == s.Err {
				s.Note = ""
			}
			out = append(out, s)
		}
		return out
	}
}

func collectedNote(ctx context.Context, s *Supervisor, id string) (string, error) {
	var p core.Partial
	for _, src := range Sources(ctx, s.Store) {
		if src.Name() != id && !strings.HasPrefix(src.Name(), id+"/") {
			continue
		}
		got, err := src.Collect(ctx)
		if err != nil {
			return "", err
		}
		p.Servers, p.Nodes = append(p.Servers, got.Servers...), append(p.Nodes, got.Nodes...)
		p.Backups, p.Zones = append(p.Backups, got.Backups...), append(p.Zones, got.Zones...)
		p.Customers, p.Services = append(p.Customers, got.Customers...), append(p.Services, got.Services...)
	}
	return fmt.Sprintf("%d serveur(s), %d machine(s), %d sauvegarde(s), %d domaine(s), %d client(s), %d service(s)", len(p.Servers), len(p.Nodes), len(p.Backups), len(p.Zones), len(p.Customers), len(p.Services)), nil
}

func invoicesNote(ctx context.Context, s *Supervisor, id string) (string, error) {
	b := &books{connector{s, id, PermInvoices, PermBilling}}
	paid, err := b.Payments(ctx, time.Time{})
	if err != nil {
		return "", err
	}
	open, err := b.Unpaid(ctx, time.UTC)
	return fmt.Sprintf("%d paiement(s), %d facture(s) à payer", len(paid), len(open)), err
}

// tryAlerts keeps the alerts instead of sending them.
type tryAlerts struct {
	mu   sync.Mutex
	list []string
}

func (a *tryAlerts) Name() string            { return "try" }
func (a *tryAlerts) Wants(k alert.Kind) bool { return k == alert.KindExtension }
func (a *tryAlerts) Send(_ context.Context, e alert.Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.list = append(a.list, strings.Join(slices.Concat([]string{e.Title}, e.Lines), " | "))
	return nil
}

// tryTransfers: one under way, that a customer asked for, one to look at, and
// a request that waits.
func tryTransfers(inv *core.Inventory) protocol.Transfers {
	at, ref := inv.CollectedAt, func(i int) string { return inv.Services[i].Ref.String() }
	return protocol.Transfers{
		Transfers: []protocol.Transfer{
			{ID: "t2", Request: "q1", Server: inv.Servers[0].Ref.String(), Service: ref(0), External: true, State: protocol.TransferCopying, CreatedAt: at.Add(-20 * time.Minute),
				Step: "copy", StepAt: 4, StepsOf: 5, Done: 1200, Total: 3000, Remaining: 540, Report: &protocol.TransferReport{Files: 4200, Bytes: 3000 << 20}},
			{ID: "t1", Server: inv.Servers[1].Ref.String(), Service: ref(1), State: protocol.TransferReady, CreatedAt: at.Add(-26 * time.Hour),
				Report: &protocol.TransferReport{Checked: true, Files: 180, Bytes: 90 << 20, Databases: 1, Copied: 1}}},
		Requests: []protocol.TransferRequest{
			{ID: "q2", Customer: inv.Customers[1].Ref.String(), Service: ref(2), State: tenant.RequestWaiting, CreatedAt: at.Add(-5 * time.Minute)},
			{ID: "q1", Customer: inv.Customers[0].Ref.String(), Service: ref(0), State: tenant.RequestAccepted, CreatedAt: at.Add(-3 * time.Hour)}},
	}
}

// tryInventory is a small hoster that does not exist.
func tryInventory(now time.Time) *core.Inventory {
	panel := func(id string) core.SourceRef {
		return core.SourceRef{System: "pterodactyl", Instance: "panel", ID: id}
	}
	bill := func(id string) core.SourceRef {
		return core.SourceRef{System: "clientxcms", Instance: "facturation", ID: id}
	}
	dns := func(id string) core.SourceRef { return core.SourceRef{System: "cloudflare", Instance: "dns", ID: id} }
	ip := func(s string) []netip.Addr { return []netip.Addr{netip.MustParseAddr(s)} }
	const alice, bob = "alice@example.net", "bob@example.net"
	inv := &core.Inventory{CollectedAt: now,
		Sources: []core.SourceInfo{
			{Name: "panel", System: "pterodactyl", Kind: core.KindPanel, OK: true},
			{Name: "facturation", System: "clientxcms", Kind: core.KindBilling, OK: true},
			{Name: "dns", System: "cloudflare", Kind: core.KindNetwork, OK: true}},
		Nodes: []core.Node{
			{Ref: panel("1"), Name: "node-1", FQDN: "node-1.example.net"},
			{Ref: panel("2"), Name: "node-2", FQDN: "node-2.example.net", Maintenance: true}},
		Servers: []core.Server{
			{Ref: panel("11"), Name: "minecraft-alice", OwnerEmail: alice, NodeID: "1", IPs: ip("203.0.113.11")},
			{Ref: panel("12"), Name: "rust-bob", OwnerEmail: bob, NodeID: "1", IPs: ip("203.0.113.12")},
			{Ref: panel("13"), Name: "bot-bob", OwnerEmail: bob, NodeID: "2", Suspended: true, IPs: ip("203.0.113.13")}},
		Customers: []core.Customer{{Ref: bill("1"), Name: "Alice", Email: alice}, {Ref: bill("2"), Name: "Bob", Email: bob}},
		Services: []core.Service{
			{Ref: bill("101"), CustomerEmail: alice, CustomerID: "1", Product: "Minecraft 4 Go", Name: "Minecraft", Status: core.StatusActive, DueDate: now.AddDate(0, 0, 20)},
			{Ref: bill("102"), CustomerEmail: bob, CustomerID: "2", Product: "Rust 8 Go", Name: "Rust", Status: core.StatusActive, DueDate: now.AddDate(0, 0, 3)},
			{Ref: bill("103"), CustomerEmail: bob, CustomerID: "2", Product: "Bot", Name: "Bot", Status: core.StatusSuspended, DueDate: now.AddDate(0, 0, -6)}},
		Zones:   []core.Zone{{Ref: dns("z1"), Name: "example.net", Status: "active"}},
		IPs:     []core.IPRecord{{Ref: dns("r1"), Addr: netip.MustParseAddr("203.0.113.11"), Assigned: true, Label: "play.example.net", Zone: "example.net"}},
		Tunnels: []core.Tunnel{{Ref: dns("t1"), Name: "bureau", Status: "healthy"}},
		Backups: []core.Backup{
			{Ref: core.SourceRef{System: "pterodactyl", Instance: "panel", ID: "b1"}, Name: "nuit", Size: 1 << 30, CreatedAt: now.Add(-8 * time.Hour), Status: core.BackupOK, Hint: core.BackupHint{Kind: core.HintRef, ID: panel("11").String()}},
			{Ref: core.SourceRef{System: "pterodactyl", Instance: "panel", ID: "b2"}, Name: "nuit", CreatedAt: now.Add(-8 * time.Hour), Status: core.BackupFailed, Hint: core.BackupHint{Kind: core.HintRef, ID: panel("12").String()}}},
	}
	for i, s := range inv.Services {
		inv.Links = append(inv.Links, core.Link{Service: s.Ref, Server: inv.Servers[i].Ref, Method: core.LinkMapping})
	}
	core.LinkBackups(inv)
	return inv
}
