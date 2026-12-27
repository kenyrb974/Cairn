// Package sdk is the official way to write a Cairn extension in Go. It
// only uses the standard library.
//
//	func main() {
//		sdk.Run(sdk.Extension{
//			Page: func(ctx context.Context, c *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
//				servers, err := c.Servers(ctx)
//				...
//			},
//		})
//	}
//
// The program talks to Cairn on its standard output: write messages for
// the journal with Cairn.Logf or on the standard error, never with
// fmt.Println. See docs/EXTENSION-SDK.md.
package sdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Extension holds what the program does. Every function is optional and
// may be called at the same time as the others.
type Extension struct {
	// Start runs once, before anything else. An error stops the extension.
	Start func(ctx context.Context, c *Cairn) error
	// Event receives the events of the manifest. After an error Cairn sends
	// the event again, a few times. The SDK drops those already handled.
	Event func(ctx context.Context, c *Cairn, e protocol.Event) error
	// Tasks are the scheduled tasks of the manifest, by name.
	Tasks map[string]func(ctx context.Context, c *Cairn) error
	// Commands are those of the manifest, by name, typed on the server of
	// Cairn: cairn extensions run ID NAME ARGS. Each runs in a process of its
	// own, for five minutes at most, where Start and Stop do not run. It reads
	// the inventory and the storage, and may use Fetch; an error is shown, and
	// the command then fails. A nil View shows nothing.
	Commands map[string]func(ctx context.Context, c *Cairn, args []string) (*protocol.View, error)
	// PortalForm receives a form of the page Portal draws, in the same kind of
	// process. Its storage only holds what belongs to this customer.
	PortalForm func(ctx context.Context, c *Cairn, p protocol.PortalFormParams) (*protocol.FormResult, error)
	// Jobs are the long ones of the manifest, by name, started with
	// Cairn.StartJob. ctx ends when someone stops the job: return soon.
	Jobs map[string]func(ctx context.Context, c *Cairn, j *Job) error
	// Page and Widget describe what the console shows.
	Page   func(ctx context.Context, c *Cairn, p protocol.PageParams) (*protocol.View, error)
	Widget func(ctx context.Context, c *Cairn, p protocol.PageParams) (*protocol.View, error)
	// Form receives what someone typed in a form of a page. It is called once
	// per sending: two people may send the same form.
	Form func(ctx context.Context, c *Cairn, p protocol.FormParams) (*protocol.FormResult, error)
	// Collect lists what another system holds, for the inventory: servers and
	// machines, backups, domains, customers and services. Return an error rather than an incomplete list.
	Collect func(ctx context.Context, c *Cairn) (*protocol.Collected, error)
	// Connector acts on what Collect brings, and measures the servers.
	Connector Connector
	// Webhook receives a message of another program. After an error that
	// program is told to try again: the same message may come twice.
	Webhook func(ctx context.Context, c *Cairn, p protocol.WebhookParams) error
	// Portal describes the page of one customer in the customer portal. It
	// runs in a process of its own for each customer, where only p, the
	// settings and Fetch are available; Start and Stop do not run there.
	Portal func(ctx context.Context, c *Cairn, p protocol.PortalParams) (*protocol.View, error)
	// PortalWidget is the block of ui.portal_widget, on the home page of the
	// customer portal. It is asked for like a page, and has no form.
	PortalWidget func(ctx context.Context, c *Cairn, p protocol.PortalParams) (*protocol.View, error)
	// API answers GET /api/v1/extensions/ID/data/... with any value that
	// encoding/json accepts. ErrNotFound for an unknown path.
	API func(ctx context.Context, c *Cairn, p protocol.APIParams) (any, error)
	// Health returns what is wrong, or nil. Three problems in a row and
	// Cairn restarts the extension.
	Health func(ctx context.Context) error
	// Stop runs before the program ends, for a few seconds at most.
	Stop func(ctx context.Context, c *Cairn)
}

// Connector lets Cairn do with the servers of Collect what it does with those
// of a panel. Each function needs its permission: servers:restart for Restart,
// servers:backups for the backups, both of them State, and
// inventory:provide-usage for Usage.
//
// Return Refused when nothing was done. After any other error, Cairn does not
// know: it reads State again after a restart, and tells the person to look.
type Connector struct {
	State func(ctx context.Context, c *Cairn, server string) (*protocol.ServerState, error)
	// Restart returns once the order is taken, without waiting for the end.
	Restart func(ctx context.Context, c *Cairn, server string) error
	// Backup and Restore return at the end, which may take hours.
	Backup  func(ctx context.Context, c *Cairn, server, name string) (id string, err error)
	Restore func(ctx context.Context, c *Cairn, server, backup string) error
	// Link gives an https address to download a backup, for five minutes at least.
	Link  func(ctx context.Context, c *Cairn, server, backup string) (url string, err error)
	Usage func(ctx context.Context, c *Cairn) ([]protocol.Usage, error)

	// Copying a server, with servers:files. OpenBackup gives a backup as a
	// tar.gz whose paths start at the root of the server. Unpack writes a
	// tar.gz over the files of the server, and leaves the others alone: refuse
	// a path that leads out of it. DeleteBackup only ever gets those that
	// Cairn asked for. Restore must then also remove what was added since the
	// backup, and leave the server stopped.
	OpenBackup   func(ctx context.Context, c *Cairn, server, backup string) (io.ReadCloser, error)
	DeleteBackup func(ctx context.Context, c *Cairn, server, backup string) error
	Unpack       func(ctx context.Context, c *Cairn, server string, size int64, r io.Reader) error

	// SetRecord makes a DNS record of Collect lead to p.To. Refuse when it no
	// longer leads to p.From. Cairn calls Collect again to check. It needs
	// domains:write.
	SetRecord func(ctx context.Context, c *Cairn, p protocol.RecordParams) error

	// The services of Collect, with services:suspend. Service gives the status
	// as it is now: Cairn reads it after each order.
	Service   func(ctx context.Context, c *Cairn, service string) (status string, err error)
	Suspend   func(ctx context.Context, c *Cairn, service string) error
	Unsuspend func(ctx context.Context, c *Cairn, service string) error

	// Invoices gives one page of the invoices of the billing system, with
	// payments:provide. Cairn asks for the paid ones, then for those to pay,
	// each time it reads the billing. Return an error rather than a part.
	Invoices func(ctx context.Context, c *Cairn, p protocol.InvoicesParams) (*protocol.Invoices, error)
}

// Refused is the error of an order that was refused before anything was done.
func Refused(format string, args ...any) error {
	return &protocol.Error{Code: protocol.CodeRefused, Message: fmt.Sprintf(format, args...)}
}

func (k *Connector) dispatch(ctx context.Context, c *Cairn, m *protocol.Message) (any, error) {
	unknown := &protocol.Error{Code: protocol.CodeUnknownMethod, Message: "not handled by this extension: " + m.Method}
	switch m.Method {
	case protocol.MethodFilesOpen, protocol.MethodFilesRead, protocol.MethodFilesReceive, protocol.MethodFilesWrite, protocol.MethodFilesDone, protocol.MethodFilesClose:
		return k.files(ctx, c, m)
	case protocol.MethodRecordSet:
		var p protocol.RecordParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		if k.SetRecord == nil {
			return nil, unknown
		}
		return struct{}{}, k.SetRecord(ctx, c, p)
	case protocol.MethodInvoices:
		var p protocol.InvoicesParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		if k.Invoices == nil {
			return nil, unknown
		}
		got, err := k.Invoices(ctx, c, p)
		if got == nil && err == nil {
			err = errors.New("Invoices returned nothing")
		}
		return got, err
	case protocol.MethodService, protocol.MethodSuspend, protocol.MethodUnsuspend:
		var p protocol.ServiceParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		order := map[string]func(context.Context, *Cairn, string) error{protocol.MethodSuspend: k.Suspend, protocol.MethodUnsuspend: k.Unsuspend}[m.Method]
		switch {
		case order != nil:
			return struct{}{}, order(ctx, c, p.Service)
		case m.Method == protocol.MethodService && k.Service != nil:
			status, err := k.Service(ctx, c, p.Service)
			return protocol.ServiceState{Status: status}, err
		}
		return nil, unknown
	}
	var p protocol.BackupParams // holds ServerParams
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return nil, err
	}
	switch {
	case m.Method == protocol.MethodState && k.State != nil:
		st, err := k.State(ctx, c, p.Server)
		if st == nil && err == nil {
			err = errors.New("State returned nothing")
		}
		return st, err
	case m.Method == protocol.MethodRestart && k.Restart != nil:
		return struct{}{}, k.Restart(ctx, c, p.Server)
	case m.Method == protocol.MethodBackupMake && k.Backup != nil:
		id, err := k.Backup(ctx, c, p.Server, p.Name)
		return protocol.MadeBackup{ID: id}, err
	case m.Method == protocol.MethodBackupBack && k.Restore != nil:
		return struct{}{}, k.Restore(ctx, c, p.Server, p.Backup)
	case m.Method == protocol.MethodBackupDelete && k.DeleteBackup != nil:
		return struct{}{}, k.DeleteBackup(ctx, c, p.Server, p.Backup)
	case m.Method == protocol.MethodBackupLink && k.Link != nil:
		url, err := k.Link(ctx, c, p.Server, p.Backup)
		return protocol.BackupLink{URL: url}, err
	case m.Method == protocol.MethodUsage && k.Usage != nil:
		list, err := k.Usage(ctx, c)
		return protocol.Usages{Usages: list}, err
	}
	return nil, unknown
}

// ErrNotFound answers 404 to a caller of the API.
var ErrNotFound error = &protocol.Error{Code: protocol.CodeNotFound, Message: "not found"}

// Run talks to Cairn until it says to stop, then ends the program.
func Run(e Extension) {
	out := os.Stdout
	os.Stdout = os.Stderr // a stray fmt.Println must not break the dialogue
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
		fmt.Fprintln(os.Stderr, "This program is a Cairn extension: install it with `cairn extensions install`.")
		os.Exit(2)
	}
	if err := Serve(context.Background(), e, os.Stdin, out); err != nil {
		fmt.Fprintln(os.Stderr, "extension:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// Cairn is the extension's access to Cairn. It is safe for concurrent use.
type Cairn struct {
	Info protocol.InitializeParams // what Cairn said at the start; Config is there

	mu      sync.Mutex
	w       io.Writer
	next    int64
	pending map[int64]chan *protocol.Message
	streams map[int64]*stream
	closed  chan struct{}
}

// Serve is Run on any pair of streams, for tests.
func Serve(ctx context.Context, e Extension, r io.Reader, w io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := &Cairn{w: w, pending: map[int64]chan *protocol.Message{}, closed: make(chan struct{})}
	defer close(c.closed)
	seen, working := &recent{}, &running{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), protocol.MaxMessage+1)
	started := false
	for sc.Scan() {
		var m protocol.Message
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			return fmt.Errorf("unreadable message from Cairn: %w", err)
		}
		if m.Method == "" {
			if m.ID != nil {
				c.mu.Lock()
				ch := c.pending[*m.ID]
				delete(c.pending, *m.ID)
				c.mu.Unlock()
				if ch != nil {
					ch <- &m
				}
			}
			continue
		}
		if m.ID == nil {
			continue
		}
		switch {
		case m.Method == protocol.MethodInitialize && !started:
			if err := json.Unmarshal(m.Params, &c.Info); err != nil {
				return err
			}
			started = true
			// In its own goroutine: Start may call Cairn, whose answers
			// this loop reads.
			go func() {
				var err error
				if e.Start != nil && !c.Info.Portal && !c.Info.Command {
					err = safely(func() error { return e.Start(ctx, c) })
				}
				c.answer(m.ID, protocol.InitializeResult{APIVersion: protocol.Version}, err)
			}()
		case !started:
			c.answer(m.ID, nil, &protocol.Error{Code: protocol.CodeInvalidRequest, Message: "initialize first"})
		case m.Method == protocol.MethodShutdown:
			go func() {
				if e.Stop != nil && !c.Info.Portal && !c.Info.Command {
					_ = safely(func() error { e.Stop(ctx, c); return nil })
				}
				c.answer(m.ID, struct{}{}, nil)
			}()
		default:
			go func() {
				var v any
				err := safely(func() (err error) { v, err = e.dispatch(ctx, c, &m, seen, working); return })
				c.answer(m.ID, v, err)
			}()
		}
	}
	return sc.Err() // nil when Cairn closed the stream: time to end
}

func safely(f func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			fmt.Fprintf(os.Stderr, "panic: %v\n%s", v, debug.Stack())
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	return f()
}

func (e *Extension) dispatch(ctx context.Context, c *Cairn, m *protocol.Message, seen *recent, working *running) (any, error) {
	unknown := &protocol.Error{Code: protocol.CodeUnknownMethod, Message: "not handled by this extension: " + m.Method}
	switch m.Method {
	case protocol.MethodHealth:
		if e.Health != nil {
			if err := e.Health(ctx); err != nil {
				return protocol.HealthResult{OK: false, Detail: err.Error()}, nil
			}
		}
		return protocol.HealthResult{OK: true}, nil
	case protocol.MethodEvent:
		var ev protocol.Event
		if err := json.Unmarshal(m.Params, &ev); err != nil {
			return nil, err
		}
		if e.Event == nil {
			return nil, unknown
		}
		if seen.has(ev.ID) {
			return struct{}{}, nil
		}
		if err := e.Event(ctx, c, ev); err != nil {
			return nil, err
		}
		seen.add(ev.ID)
		return struct{}{}, nil
	case protocol.MethodTask:
		var p protocol.TaskParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		f := e.Tasks[p.Name]
		if f == nil {
			return nil, unknown
		}
		return struct{}{}, f(ctx, c)
	case protocol.MethodJob:
		var p protocol.JobParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		f := e.Jobs[p.Name]
		if f == nil {
			return nil, unknown
		}
		jctx, done := working.add(ctx, p.ID)
		defer done()
		return struct{}{}, f(jctx, c, &Job{JobParams: p, c: c})
	case protocol.MethodCommand:
		var p protocol.CommandParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		f := e.Commands[p.Name]
		if f == nil {
			return nil, unknown
		}
		v, err := f(ctx, c, p.Args)
		if v == nil {
			v = &protocol.View{Blocks: []protocol.Block{}}
		}
		return v, err
	case protocol.MethodJobStop:
		var p protocol.JobStopParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		working.stop(p.ID)
		return struct{}{}, nil
	case protocol.MethodAPI:
		var p protocol.APIParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		if e.API == nil {
			return nil, unknown
		}
		return e.API(ctx, c, p)
	case protocol.MethodForm:
		var p protocol.FormParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		if e.Form == nil {
			return nil, unknown
		}
		r, err := e.Form(ctx, c, p)
		if r == nil && err == nil {
			r = &protocol.FormResult{}
		}
		return r, err
	case protocol.MethodCollect:
		if e.Collect == nil {
			return nil, unknown
		}
		got, err := e.Collect(ctx, c)
		if got == nil && err == nil {
			err = errors.New("Collect returned nothing")
		}
		return got, err
	case protocol.MethodState, protocol.MethodRestart, protocol.MethodBackupMake, protocol.MethodBackupBack, protocol.MethodBackupLink, protocol.MethodBackupDelete,
		protocol.MethodFilesOpen, protocol.MethodFilesRead, protocol.MethodFilesReceive, protocol.MethodFilesWrite, protocol.MethodFilesDone, protocol.MethodFilesClose, protocol.MethodUsage,
		protocol.MethodRecordSet, protocol.MethodService, protocol.MethodSuspend, protocol.MethodUnsuspend, protocol.MethodInvoices:
		return e.Connector.dispatch(ctx, c, m)
	case protocol.MethodWebhook:
		var p protocol.WebhookParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		if e.Webhook == nil {
			return nil, unknown
		}
		return struct{}{}, e.Webhook(ctx, c, p)
	case protocol.MethodPortal:
		var p protocol.PortalParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		if p.Widget {
			if e.PortalWidget == nil {
				return nil, unknown
			}
			return e.PortalWidget(ctx, c, p)
		}
		if e.Portal == nil {
			return nil, unknown
		}
		return e.Portal(ctx, c, p)
	case protocol.MethodPortalForm:
		var p protocol.PortalFormParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		if e.PortalForm == nil {
			return nil, unknown
		}
		return e.PortalForm(ctx, c, p)
	case protocol.MethodPage, protocol.MethodWidget:
		var p protocol.PageParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		f := e.Page
		if m.Method == protocol.MethodWidget {
			f = e.Widget
		}
		if f == nil {
			return nil, unknown
		}
		return f(ctx, c, p)
	}
	return nil, unknown
}

// running holds what stops each job under way.
type running struct {
	mu sync.Mutex
	m  map[string]context.CancelFunc
}

func (r *running) add(ctx context.Context, id string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]context.CancelFunc{}
	}
	r.m[id] = cancel
	return ctx, func() {
		cancel()
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.m, id)
	}
}

func (r *running) stop(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cancel := r.m[id]; cancel != nil {
		cancel()
	}
}

// Job is one run of a long work.
type Job struct {
	protocol.JobParams
	c *Cairn

	mu   sync.Mutex
	at   time.Time
	note string
}

// progressEvery: a loop may report each turn without flooding Cairn.
const progressEvery = 500 * time.Millisecond

// Decode reads the arguments given to StartJob.
func (j *Job) Decode(v any) error { return json.Unmarshal(j.Args, v) }

// Progress tells how much is done; total 0 when unknown. It may be called
// often. A report that cannot be made does not stop the work.
func (j *Job) Progress(ctx context.Context, done, total int) {
	j.mu.Lock()
	if now := time.Now(); done != total && now.Sub(j.at) < progressEvery {
		j.mu.Unlock()
		return
	} else {
		j.at = now
	}
	note := j.note
	j.mu.Unlock()
	_ = j.c.Call(ctx, protocol.MethodJobProgress, protocol.JobProgressParams{ID: j.ID, Done: done, Total: total, Note: note}, nil)
}

// Finish reports the end and the result, in a sentence, before returning nil.
func (j *Job) Finish(ctx context.Context, done, total int, note string) {
	j.mu.Lock()
	j.note, j.at = note, time.Time{}
	j.mu.Unlock()
	j.Progress(ctx, done, total)
}

// recent remembers the last events handled.
type recent struct {
	mu  sync.Mutex
	ids []string
}

func (r *recent) has(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.ids, id)
}

func (r *recent) add(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ids = append(r.ids, id); len(r.ids) > 1000 {
		r.ids = r.ids[1:]
	}
}

func (c *Cairn) write(m protocol.Message) error {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b) > protocol.MaxMessage {
		return &protocol.Error{Code: protocol.CodeQuota, Message: "message larger than 1 MiB"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err = c.w.Write(append(b, '\n'))
	return err
}

func (c *Cairn) answer(id *int64, v any, err error) {
	m := protocol.Message{ID: id}
	if err == nil {
		m.Result, err = json.Marshal(v)
	}
	if err != nil {
		var pe *protocol.Error
		if !errors.As(err, &pe) {
			pe = &protocol.Error{Code: protocol.CodeInternal, Message: err.Error()}
		}
		m.Result, m.Error = nil, pe
	}
	if err := c.write(m); err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) {
			_ = c.write(protocol.Message{ID: id, Error: pe})
		}
	}
}

// Call sends any request of the protocol. The methods below are simpler.
// An error answered by Cairn is a *protocol.Error.
func (c *Cairn) Call(ctx context.Context, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ch := make(chan *protocol.Message, 1)
	c.mu.Lock()
	c.next++
	id := c.next
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if err := c.write(protocol.Message{ID: &id, Method: method, Params: raw, Token: c.Info.Token}); err != nil {
		return err
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return m.Error
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(m.Result, out)
	case <-ctx.Done():
		return ctx.Err()
	case <-c.closed:
		return io.ErrClosedPipe
	}
}

// Code returns the protocol code of an error, 0 when it has none.
func Code(err error) int {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	return 0
}

// Can reports whether a permission was granted.
func (c *Cairn) Can(perm string) bool { return slices.Contains(c.Info.Permissions, perm) }

// Config returns a setting, "" when it was left empty.
func (c *Cairn) Config(key string) string { return c.Info.Config[key] }

// Logf writes a line in the extension's journal, which administrators
// read in the console. Never write a secret there.
func (c *Cairn) Logf(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }

func list[T any](ctx context.Context, c *Cairn, kind string) ([]T, error) {
	var out []T
	for {
		var r protocol.InventoryListResult
		if err := c.Call(ctx, protocol.MethodInventoryList, protocol.InventoryListParams{Kind: kind, Offset: len(out)}, &r); err != nil {
			return nil, err
		}
		var items []T
		if err := json.Unmarshal(r.Items, &items); err != nil {
			return nil, err
		}
		out = append(out, items...)
		if len(items) == 0 || len(out) >= r.Total {
			return out, nil
		}
	}
}

// Servers and the following read Cairn's last inventory, page after page.
func (c *Cairn) Servers(ctx context.Context) ([]protocol.Server, error) {
	return list[protocol.Server](ctx, c, protocol.KindServers)
}

func (c *Cairn) Nodes(ctx context.Context) ([]protocol.Node, error) {
	return list[protocol.Node](ctx, c, protocol.KindNodes)
}

func (c *Cairn) Backups(ctx context.Context) ([]protocol.Backup, error) {
	return list[protocol.Backup](ctx, c, protocol.KindBackups)
}

func (c *Cairn) Customers(ctx context.Context) ([]protocol.Customer, error) {
	return list[protocol.Customer](ctx, c, protocol.KindCustomers)
}

func (c *Cairn) Services(ctx context.Context) ([]protocol.Service, error) {
	return list[protocol.Service](ctx, c, protocol.KindServices)
}

func (c *Cairn) Domains(ctx context.Context) ([]protocol.Domain, error) {
	return list[protocol.Domain](ctx, c, protocol.KindDomains)
}

func (c *Cairn) Tunnels(ctx context.Context) ([]protocol.Tunnel, error) {
	return list[protocol.Tunnel](ctx, c, protocol.KindTunnels)
}

// Count returns how many objects of a kind the inventory holds, and when
// it was collected (zero: never).
func (c *Cairn) Count(ctx context.Context, kind string) (int, time.Time, error) {
	var r protocol.InventoryListResult
	err := c.Call(ctx, protocol.MethodInventoryList, protocol.InventoryListParams{Kind: kind, Limit: 1}, &r)
	return r.Total, r.CollectedAt, err
}

func (c *Cairn) Sources(ctx context.Context) (out []protocol.Source, err error) {
	err = c.Call(ctx, protocol.MethodSourcesList, struct{}{}, &out)
	return out, err
}

func (c *Cairn) Issues(ctx context.Context) (out []protocol.Issue, err error) {
	err = c.Call(ctx, protocol.MethodIssuesList, struct{}{}, &out)
	return out, err
}

// Get reads a stored value into v. False when the key does not exist.
func (c *Cairn) Get(ctx context.Context, key string, v any) (bool, error) {
	var r protocol.StorageValue
	err := c.Call(ctx, protocol.MethodStorageGet, protocol.StorageParams{Key: key}, &r)
	if Code(err) == protocol.CodeNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(r.Value, v)
}

// Set stores a value as JSON: 64 KiB each, 10 MiB in all.
func (c *Cairn) Set(ctx context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Call(ctx, protocol.MethodStorageSet, protocol.StorageParams{Key: key, Value: raw}, nil)
}

func (c *Cairn) Delete(ctx context.Context, key string) error {
	return c.Call(ctx, protocol.MethodStorageDelete, protocol.StorageParams{Key: key}, nil)
}

// Keys lists up to 1000 keys that start with prefix, in order.
func (c *Cairn) Keys(ctx context.Context, prefix string) ([]string, error) {
	var r protocol.StorageKeys
	err := c.Call(ctx, protocol.MethodStorageList, protocol.StorageParams{Prefix: prefix}, &r)
	return r.Keys, err
}

// Alert sends a message on the alert channels of Cairn, ten an hour at most.
func (c *Cairn) Alert(ctx context.Context, a protocol.AlertParams) error {
	return c.Call(ctx, protocol.MethodAlertPublish, a, nil)
}

// Publish sends an event, one of publishes in the manifest, to the
// extensions that asked for it.
func (c *Cairn) Publish(ctx context.Context, event string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return c.Call(ctx, protocol.MethodPublish, protocol.PublishParams{Event: event, Data: raw}, nil)
}

// PublishOnce is Publish for something that has an id of its own, like an
// order: after an error or a restart it can be called again, and the others
// receive it once.
func (c *Cairn) PublishOnce(ctx context.Context, event, id string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return c.Call(ctx, protocol.MethodPublish, protocol.PublishParams{Event: event, Data: raw, ID: id}, nil)
}

// Propose asks for an action: a person decides, or Cairn does it at once
// (state "running") when an administrator allowed that. Proposing the same
// thing again gives back the proposal that is still open, or was refused
// today.
//
// A customer page may also call it, from PortalForm, for their own server.
func (c *Cairn) Propose(ctx context.Context, p protocol.ProposeParams) (out protocol.Proposal, err error) {
	err = c.Call(ctx, protocol.MethodPropose, p, &out)
	return out, err
}

// Proposals lists what this extension proposed, and what became of it. In
// the page of a customer: what they asked for.
func (c *Cairn) Proposals(ctx context.Context) ([]protocol.Proposal, error) {
	var out protocol.Proposals
	err := c.Call(ctx, protocol.MethodProposals, struct{}{}, &out)
	return out.Proposals, err
}

// Notify tells a customer something, in their portal and as they chose to be
// told. It is false when this key was already told to them. It needs
// portal:notify, and is not for the pages of the customers.
func (c *Cairn) Notify(ctx context.Context, n protocol.CustomerNotice) (bool, error) {
	var out protocol.NotifyResult
	err := c.Call(ctx, protocol.MethodNotify, n, &out)
	return out.New, err
}

// Probe asks whether a server answers its players, within a few seconds. It
// needs servers:probe, and in PortalForm only works for the services of the
// customer who sent the form.
func (c *Cairn) Probe(ctx context.Context, p protocol.ProbeParams) (out protocol.ProbeResult, err error) {
	err = c.Call(ctx, protocol.MethodProbe, p, &out)
	return out, err
}

// Link lets a server reach a port of another one over the internal network of
// their machine, or takes that back. It needs servers:link, and in PortalForm
// only works between two services of the customer who sent the form. Asking
// twice changes nothing.
func (c *Cairn) Link(ctx context.Context, p protocol.LinkParams) (out protocol.ServerLink, err error) {
	err = c.Call(ctx, protocol.MethodLink, p, &out)
	return out, err
}

// Links lists the links of this extension. In the page of a customer: those
// between their services.
func (c *Cairn) Links(ctx context.Context) ([]protocol.ServerLink, error) {
	var out protocol.ServerLinks
	err := c.Call(ctx, protocol.MethodLinks, struct{}{}, &out)
	return out.Links, err
}

// Transfers lists the last copies of servers and what customers asked for in
// the portal, newest first. Read it from a task: nothing tells when one moves.
func (c *Cairn) Transfers(ctx context.Context) (out protocol.Transfers, err error) {
	err = c.Call(ctx, protocol.MethodTransfers, struct{}{}, &out)
	return out, err
}

// StartJob starts a long work of the manifest, in the background. While one
// with the same name and key waits or runs, it gives that one back.
func (c *Cairn) StartJob(ctx context.Context, name, key string, args any) (out protocol.Job, err error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return out, err
	}
	err = c.Call(ctx, protocol.MethodJobStart, protocol.JobStartParams{Name: name, Key: key, Args: raw}, &out)
	return out, err
}

// Jobs lists the last long works of this extension, newest first.
func (c *Cairn) Jobs(ctx context.Context) ([]protocol.Job, error) {
	var out protocol.Jobs
	err := c.Call(ctx, protocol.MethodJobList, struct{}{}, &out)
	return out.Jobs, err
}

// CancelJob stops one of them.
func (c *Cairn) CancelJob(ctx context.Context, id string) error {
	return c.Call(ctx, protocol.MethodJobCancel, protocol.JobStopParams{ID: id}, nil)
}

// Fetch makes an HTTP request through Cairn: extensions have no network.
// Redirects are not followed.
func (c *Cairn) Fetch(ctx context.Context, p protocol.FetchParams) (*protocol.FetchResult, error) {
	var r protocol.FetchResult
	if err := c.Call(ctx, protocol.MethodFetch, p, &r); err != nil {
		return nil, err
	}
	return &r, nil
}
