// Package protocol is the contract between Cairn and an extension: JSON-RPC
// 2.0 messages, one per line, on the extension's standard input and output.
// docs/EXTENSION-SDK.md describes it for other languages.
//
// Both sides send requests and answer them. Everything here is part of the
// v1 contract: fields may be added, never renamed or removed.
package protocol

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Version of the contract, in compatibility.api_version.
const Version = "v1"

// MaxMessage is the largest line either side accepts.
const MaxMessage = 1 << 20

// MaxPiece is how much of a file one message carries.
const MaxPiece = 512 << 10

// Message is a request (method and id), a notification (method alone) or a
// response (id with result or error). Ids are numbers.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
	// Token accompanies every request of the extension: the one received
	// in initialize.
	Token string `json:"token,omitempty"`
}

type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s (%d)", e.Message, e.Code) }

// Error codes. The first ones are JSON-RPC's.
const (
	CodeParse          = -32700
	CodeInvalidRequest = -32600
	CodeUnknownMethod  = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
	CodeUnauthorized   = -32001 // token missing, wrong or revoked
	CodeForbidden      = -32002 // permission not granted
	CodeNotFound       = -32003
	CodeQuota          = -32004 // storage quota or value too large
	CodeRateLimited    = -32005 // too many requests: wait and retry
	CodeUnavailable    = -32006 // Cairn cannot answer now: retry later
	CodeRefused        = -32007 // from the extension: the order was refused, and nothing was done
)

// Methods Cairn calls on the extension.
const (
	MethodInitialize = "initialize" // first message; the extension must answer before anything else
	MethodHealth     = "health"
	MethodShutdown   = "shutdown"    // answer, then exit
	MethodEvent      = "event"       // EventParams
	MethodTask       = "task"        // TaskParams
	MethodPage       = "page"        // PageParams -> View
	MethodWidget     = "widget"      // -> View
	MethodForm       = "form"        // FormParams -> FormResult; sent once, never again
	MethodAPI        = "api"         // APIParams -> any JSON
	MethodCollect    = "collect"     // -> Collected; needs inventory:provide, -backups, -domains or -billing
	MethodWebhook    = "webhook"     // WebhookParams; an error makes the sender try again
	MethodPortal     = "portal"      // PortalParams -> View, links only to the pages of the manifest
	MethodPortalForm = "portal.form" // PortalFormParams -> FormResult
	MethodJob        = "job"         // JobParams; answers at the end of the work
	MethodJobStop    = "job.stop"    // JobStopParams: end this one soon
	MethodCommand    = "command"     // CommandParams -> View, shown as text in the terminal

	// About the servers Collect brings. Cairn asks, on the order of a person,
	// then checks with MethodState.
	MethodUsage      = "usage"          // -> Usages; needs inventory:provide-usage
	MethodState      = "server.state"   // ServerParams -> ServerState; needs one of the two below
	MethodRestart    = "server.restart" // ServerParams; answers once the order is taken. Needs servers:restart
	MethodBackupMake = "backup.make"    // BackupParams -> MadeBackup, at its end. This and the next ones need servers:backups
	MethodBackupBack = "backup.restore" // BackupParams; answers at its end, the server may stay stopped
	MethodBackupLink = "backup.link"    // BackupParams -> BackupLink

	// The files of the servers Collect brings, to copy a server. They need
	// servers:files, and travel by pieces of a stream whose number Cairn picks.
	MethodBackupDelete = "backup.delete" // BackupParams; not an error when it is already gone
	MethodFilesOpen    = "files.open"    // StreamParams: a backup, as a tar.gz, to read
	MethodFilesRead    = "files.read"    // StreamParams -> Piece
	MethodFilesReceive = "files.receive" // StreamParams: a tar.gz to write over the files of a server
	MethodFilesWrite   = "files.write"   // StreamParams with Data
	MethodFilesDone    = "files.done"    // StreamParams: all is sent; answers once all is written
	MethodFilesClose   = "files.close"   // StreamParams: finished with it, or given up

	// About the domains and the services Collect brings.
	MethodRecordSet = "record.set"        // RecordParams; needs domains:write
	MethodService   = "service.state"     // ServiceParams -> ServiceState; this and the next ones need services:suspend
	MethodSuspend   = "service.suspend"   // ServiceParams
	MethodUnsuspend = "service.unsuspend" // ServiceParams
	MethodInvoices  = "billing.invoices"  // InvoicesParams -> Invoices; needs payments:provide
)

// Methods the extension calls on Cairn.
const (
	MethodInventoryList = "inventory.list"
	MethodSourcesList   = "sources.list"
	MethodIssuesList    = "issues.list"
	MethodStorageGet    = "storage.get"
	MethodStorageSet    = "storage.set"
	MethodStorageDelete = "storage.delete"
	MethodStorageList   = "storage.list"
	MethodAlertPublish  = "alerts.publish"
	MethodPropose       = "actions.propose" // ProposeParams -> Proposal
	MethodProposals     = "actions.list"    // -> Proposals, its own
	MethodPublish       = "events.publish"  // PublishParams
	MethodFetch         = "network.fetch"
	MethodTransfers     = "transfers.list" // -> Transfers, newest first; needs transfers:read
	MethodJobStart      = "jobs.start"     // JobStartParams -> Job
	MethodJobList       = "jobs.list"      // -> Jobs, its own, newest first
	MethodJobCancel     = "jobs.cancel"    // JobStopParams, one of its own
	MethodJobProgress   = "jobs.progress"  // JobProgressParams, one under way

	MethodNotify = "customers.notify" // CustomerNotice -> NotifyResult
	MethodProbe  = "servers.probe"    // ProbeParams -> ProbeResult
	MethodLink   = "servers.link"     // LinkParams -> ServerLink
	MethodLinks  = "servers.links"    // -> ServerLinks, its own
)

// JobStartParams asks for a job of the manifest. While one with the same name
// and key waits or runs, that one is given back.
type JobStartParams struct {
	Name string          `json:"name"`
	Key  string          `json:"key,omitempty"`  // what it works on, 100 bytes at most
	Args json.RawMessage `json:"args,omitempty"` // 16 KiB at most; administrators do not see it, but never a secret
}

// JobParams is one run. Attempt grows each time Cairn runs the same job again
// by itself, and is 1 again when a person asks for it.
type JobParams struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Key     string          `json:"key,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
	Attempt int             `json:"attempt"` // 1 the first time
}

type JobStopParams struct {
	ID string `json:"id"`
}

// JobProgressParams replaces what the console shows of a job.
type JobProgressParams struct {
	ID    string `json:"id"`
	Done  int    `json:"done"`
	Total int    `json:"total"` // 0: unknown
	Note  string `json:"note,omitempty"`
}

// Job is where one stands: queued, running, done, failed, canceled or
// interrupted.
type Job struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Key       string     `json:"key,omitempty"`
	State     string     `json:"state"`
	Done      int        `json:"done,omitempty"`
	Total     int        `json:"total,omitempty"`
	Note      string     `json:"note,omitempty"` // its last word, or the error
	CreatedAt time.Time  `json:"created_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

type Jobs struct {
	Jobs []Job `json:"jobs"`
}

// Transfer is the copy of a server Cairn makes, as an extension may know it:
// no address of the other host, no error of a panel, nobody of the team.
type Transfer struct {
	ID      string `json:"id"`
	Request string `json:"request,omitempty"` // the TransferRequest.ID it answers
	Server  string `json:"server,omitempty"`  // Server.Ref that receives the copy; needs inventory:infra
	Service string `json:"service,omitempty"` // Service.Ref this server is surely linked to; needs inventory:customers
	// PortalService is the PortalService.ID of Service, as the pages of its
	// customer know it.
	PortalService string    `json:"portal_service,omitempty"`
	External      bool      `json:"external,omitempty"` // it comes from another host
	State         string    `json:"state"`
	CreatedAt     time.Time `json:"created_at"`
	// StartAt: a person chose to start it later.
	StartAt *time.Time `json:"start_at,omitempty"`
	// Step is what is being done, or what it stopped at: install, check,
	// source, before, copy, setup, databases, postgres, verify, or one of a
	// return. Others may be added. Done and Total count megabytes in copy, rows
	// in databases and postgres; Total is 0 when unknown.
	Step    string `json:"step,omitempty"`
	StepAt  int    `json:"step_at,omitempty"` // from 1
	StepsOf int    `json:"steps_of,omitempty"`
	Done    int    `json:"done,omitempty"`
	Total   int    `json:"total,omitempty"`
	// Remaining is an estimate for this step, in seconds, 0 without one.
	Remaining int             `json:"remaining,omitempty"`
	Report    *TransferReport `json:"report,omitempty"`
}

// States of a transfer. A person keeps a ready one, or puts the server back.
const (
	TransferWaiting   = "waiting" // for its turn, or its date
	TransferCopying   = "copying"
	TransferStopped   = "stopped" // a person has to look, and may resume it
	TransferReady     = "ready"   // copied and checked
	TransferReturning = "returning"
	TransferKept      = "kept"
	TransferReturned  = "returned" // put back as it was
)

// TransferReport is what the copy did so far. Checked: every file was the same.
type TransferReport struct {
	Checked   bool  `json:"checked,omitempty"`
	Files     int   `json:"files"`
	Bytes     int64 `json:"bytes"`
	Skipped   int   `json:"skipped,omitempty"`   // files left out on purpose
	Databases int   `json:"databases,omitempty"` // of the source
	Copied    int   `json:"copied,omitempty"`    // among them
}

// TransferRequest is what a customer asked for in the portal: waiting,
// accepted, done, failed, refused, cancelled or expired. Its customer and
// service need inventory:customers.
type TransferRequest struct {
	ID            string    `json:"id"`
	Customer      string    `json:"customer,omitempty"`       // Customer.Ref
	Service       string    `json:"service,omitempty"`        // Service.Ref
	PortalService string    `json:"portal_service,omitempty"` // its PortalService.ID
	Backup        bool      `json:"backup,omitempty"`         // of a backup of theirs, to put back
	State         string    `json:"state"`
	CreatedAt     time.Time `json:"created_at"`
}

type Transfers struct {
	Transfers []Transfer        `json:"transfers"`
	Requests  []TransferRequest `json:"requests"`
}

type InitializeParams struct {
	APIVersion   string            `json:"api_version"`
	CairnVersion string            `json:"cairn_version"`
	ExtensionID  string            `json:"extension_id"`
	Version      string            `json:"version"`
	Token        string            `json:"token"`
	Permissions  []string          `json:"permissions"` // granted
	Config       map[string]string `json:"config"`
	TimeZone     string            `json:"time_zone"`
	Demo         bool              `json:"demo,omitempty"` // fake data
	// Portal: this process only draws the page of one customer, then ends.
	// It has no inventory, no storage, no events and no tasks.
	Portal bool `json:"portal,omitempty"`
	// Command: this process only runs one command, then ends. Others of the
	// same extension run at the same time.
	Command bool `json:"command,omitempty"`
}

type InitializeResult struct {
	APIVersion string `json:"api_version"`
}

type HealthResult struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// Event is something that happened. ID is unique: an event may be
// delivered more than once, and carries the same ID each time.
type Event struct {
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	Time          time.Time       `json:"time"`
	Source        string          `json:"source"` // "cairn", or the name of a connected system
	SchemaVersion int             `json:"schema_version"`
	Data          json.RawMessage `json:"data"`
	// Attempt is 1 the first time. Above, an earlier delivery failed or was
	// cut: part of the work may be done already.
	Attempt int `json:"attempt,omitempty"`
}

// Event types of v1. Only what Cairn really observes is listed.
const (
	EventInventoryUpdated   = "inventory.updated"
	EventSourceUnreachable  = "source.unreachable"
	EventSourceRecovered    = "source.recovered"
	EventServerCreated      = "server.created"
	EventServerUpdated      = "server.updated"
	EventServerDeleted      = "server.deleted"
	EventNodeUnavailable    = "node.unavailable"
	EventNodeRecovered      = "node.recovered"
	EventServiceSuspended   = "service.suspended"
	EventServiceReactivated = "service.reactivated"
	EventBackupFailed       = "backup.failed"
	EventBackupCompleted    = "backup.completed"
	EventDriftDetected      = "drift.detected"
	EventDriftResolved      = "drift.resolved"
	EventPortalForm         = "portal.form" // PortalFormEvent, to the extension of the form only
	EventExtensionStarted   = "extension.started"
	EventExtensionStopped   = "extension.stopped"
	EventExtensionFailed    = "extension.failed"
)

var EventTypes = []string{
	EventInventoryUpdated, EventSourceUnreachable, EventSourceRecovered,
	EventServerCreated, EventServerUpdated, EventServerDeleted, EventNodeUnavailable, EventNodeRecovered,
	EventServiceSuspended, EventServiceReactivated, EventBackupFailed, EventBackupCompleted,
	EventDriftDetected, EventDriftResolved, EventPortalForm,
	EventExtensionStarted, EventExtensionStopped, EventExtensionFailed,
}

// PublishParams is an event for other extensions. They receive it like any
// other, with the type "ID:EVENT", ID being the one of the sender.
type PublishParams struct {
	Event string          `json:"event"` // one of publishes, in the manifest
	Data  json.RawMessage `json:"data"`  // 64 KiB at most
	// ID, optional, names what happened: the same event sent again with the
	// same ID within seven days is not received twice. 100 bytes at most.
	ID string `json:"id,omitempty"`
}

// WebhookParams is a message another program sent. Cairn checked the secret
// of the address, nothing else: Body is as received, so that a signature in
// Headers can be verified.
type WebhookParams struct {
	Name    string            `json:"name"`    // in the manifest
	Headers map[string]string `json:"headers"` // names in lower case; only those about the message
	Query   map[string]string `json:"query"`
	Body    string            `json:"body"` // 128 KiB at most
}

// CommandParams is a command of the manifest someone typed on the server.
type CommandParams struct {
	Name string   `json:"name"`
	Args []string `json:"args"`
}

type TaskParams struct {
	Name string `json:"name"`
}

type PageParams struct {
	Path  string            `json:"path"`  // "" for the main page
	Query map[string]string `json:"query"` // from the address
	Lang  string            `json:"lang"`  // "fr" or "en"
	// Rights are those of the manifest this person holds. Say nothing on the
	// page of what the others may do.
	Rights []string `json:"rights"`

	// Of a block: its name in ui.widgets, "" for the one of ui.widget, and the
	// reference of the server, the service or the customer whose page it is on.
	Widget string `json:"widget,omitempty"`
	Target string `json:"target,omitempty"`
}

// Has tells whether the person holds a right of the manifest.
func (p PageParams) Has(right string) bool { return slices.Contains(p.Rights, right) }

// PortalParams asks for the page of one customer, in the customer portal.
// It holds what this customer already sees there, and nothing of the others.
type PortalParams struct {
	// Path is "" for the main page, or one of ui.portal_pages.
	Path     string         `json:"path,omitempty"`
	Lang     string         `json:"lang"` // "fr" or "en"
	Customer PortalCustomer `json:"customer"`
	// Widget asks for the block of the home page instead of a page.
	Widget bool `json:"widget,omitempty"`
}

// PortalFormParams is a form of the page of a customer, sent by its owner or,
// with ui.portal_shared, by someone they work with. As for the page, the
// program that receives it knows this customer only.
type PortalFormParams struct {
	Path     string            `json:"path,omitempty"` // of the page it is on
	Lang     string            `json:"lang"`
	Customer PortalCustomer    `json:"customer"`
	Form     string            `json:"form"`
	Values   map[string]string `json:"values"` // every field, checked
	// Collaborator: the owner of the account gave this person the right to
	// send the forms of this extension. Sections are their other rights in the
	// portal, such as "restart" or "backups.restore": check them before doing
	// what the portal itself would refuse them.
	Collaborator bool     `json:"collaborator,omitempty"`
	Sections     []string `json:"sections,omitempty"`
}

// PortalFormEvent tells the program that runs all the time that a customer
// sent a form, and that PortalForm accepted it.
type PortalFormEvent struct {
	Customer string `json:"customer"` // PortalCustomer.Ref
	Path     string `json:"path,omitempty"`
	Form     string `json:"form"`

	Collaborator bool `json:"collaborator,omitempty"` // as in PortalFormParams
}

// CustomerNotice is a line of the notifications of one customer, for thirty
// days. Cairn also sends it by e-mail and to their phones, as they chose.
type CustomerNotice struct {
	Customer string `json:"customer"` // PortalCustomer.Ref
	// Key names what happened, 100 bytes at most: the same one is told once.
	Key   string            `json:"key"`
	Title map[string]string `json:"title"`          // by language, "fr" and "en"; 120 characters at most
	Body  map[string]string `json:"body,omitempty"` // 500 characters at most
	Tone  string            `json:"tone,omitempty"` // ok, warn, error, info (default)
	// Service it is about: PortalService.ID. The notice goes away with it.
	Service string `json:"service,omitempty"`
	// Link is where it leads, without a label: by default the service, or the
	// main page of the extension. Those of its collaborators who cannot open
	// this page of the extension are not told.
	Link *Link `json:"link,omitempty"`
}

// ProbeParams asks whether a server answers its players. Cairn does it, on
// a port the panel gave this server: never on an address of your own.
type ProbeParams struct {
	// Target is a Server.Ref or, in the form of a customer, the
	// PortalService.ID of one of their services.
	Target   string `json:"target"`
	Port     uint16 `json:"port,omitempty"` // 0: the main one
	Protocol string `json:"protocol"`       // one of the Probe constants
}

// Ways to ask. ProbeTCP only opens a connection.
const (
	ProbeMinecraft = "minecraft" // Java Edition, and proxies such as Velocity
	ProbeBedrock   = "bedrock"
	ProbeSource    = "source" // Steam query
	ProbeFiveM     = "fivem"
	ProbeTCP       = "tcp"
)

// ProbeResult is what Cairn saw from its own machine: a player elsewhere may
// see something else.
type ProbeResult struct {
	Up           bool   `json:"up"`
	Why          string `json:"why,omitempty"` // when not Up: refused, timeout, unreachable, answer (not this protocol)
	Port         uint16 `json:"port"`
	Milliseconds int64  `json:"milliseconds,omitempty"`
	Players      int    `json:"players,omitempty"`
	MaxPlayers   int    `json:"max_players,omitempty"` // 0: not said
}

// LinkParams lets a server open connections to a port of another one, over the
// internal network of their machine. It only matters on a machine where Cairn
// keeps the servers apart: elsewhere they reach each other anyway.
type LinkParams struct {
	// From and To are Server.Ref or, in the page of a customer, the
	// PortalService.ID of two of their services.
	From     string `json:"from"`
	To       string `json:"to"`
	Port     uint16 `json:"port"`
	Protocol string `json:"protocol,omitempty"` // tcp (default) or udp
	// Remove takes back a link of this extension. One that is not there is
	// not an error.
	Remove bool `json:"remove,omitempty"`
}

// ServerLink is a link and what Cairn makes of it now. The two servers must
// be for sure those of one customer, on one machine: Cairn checks it again
// all the time, and closes the link when it stops being true.
type ServerLink struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Port     uint16 `json:"port"`
	Protocol string `json:"protocol"`
	State    string `json:"state"`         // one of the Link constants
	Why      string `json:"why,omitempty"` // when closed: gone, machine, owner
}

// States of a link.
const (
	LinkOpen   = "open"   // the machine keeps servers apart, and lets this one through
	LinkFree   = "free"   // the machine keeps nothing apart: any server reaches any other
	LinkClosed = "closed" // it cannot be, see Why; a new one is then not kept
)

type ServerLinks struct {
	Links []ServerLink `json:"links"`
}

// NotifyResult: New is false when this key was already told.
type NotifyResult struct {
	New bool `json:"new"`
}

// CustomerPrefix starts, in the storage of the extension, the keys written
// by the pages of the customers.
const CustomerPrefix = "@customer/"

// CustomerKey is where the program that runs all the time finds what the
// page of a customer stored under key. In the page itself, the key is just key.
func CustomerKey(ref, key string) string {
	return CustomerPrefix + strings.ReplaceAll(ref, "/", CustomerSlash) + "/" + key
}

// CustomerSlash stands for "/" in the ref of a customer, so that the end of a
// ref is never read as the start of a key.
const CustomerSlash = "%2F"

type PortalCustomer struct {
	Ref      string          `json:"ref"` // system:instance:id, in the billing system
	Name     string          `json:"name"`
	Services []PortalService `json:"services"`
}

type PortalService struct {
	ID         string    `json:"id"` // as in the client API
	Name       string    `json:"name"`
	Product    string    `json:"product,omitempty"`
	Status     string    `json:"status"`
	DueDate    time.Time `json:"due_date,omitzero"`
	Server     string    `json:"server,omitempty"`    // its name
	Addresses  []string  `json:"addresses,omitempty"` // public ones, the main one first
	Hosts      []string  `json:"hosts,omitempty"`
	LastBackup time.Time `json:"last_backup,omitzero"` // last good one
	// Ports are all those of its server, the main one first, when nobody else
	// has a service on it.
	Ports []uint16 `json:"ports,omitempty"`
	// Private are its private addresses with their port, in the ranges an
	// administrator chose for this extension. With portal:private-addresses.
	Private []string `json:"private,omitempty"`
	// Backups are the 50 newest, those that failed or go on included, fewer for a
	// customer with more than 20 services.
	Backups []PortalBackup `json:"backups,omitempty"`
	// Names says how each of Hosts leads to the service.
	Names []PortalName `json:"names,omitempty"`
}

// PortalBackup is one of the backups a customer sees. Being there does not
// mean that it can be restored: only Verified "ok" says that its system
// checked it.
type PortalBackup struct {
	ID        string    `json:"id,omitempty"` // as in the client API; "" when the customer can do nothing of it
	Name      string    `json:"name"`
	Time      time.Time `json:"time"`
	Bytes     int64     `json:"bytes"`
	Running   bool      `json:"running,omitempty"`
	Failed    bool      `json:"failed,omitempty"`
	Verified  string    `json:"verified,omitempty"`  // "ok", "failed", "" when nothing checks it
	Protected bool      `json:"protected,omitempty"` // its system refuses to delete it
}

// PortalName is a hostname. When neither Web nor Direct is set, Cairn does
// not know where it leads.
type PortalName struct {
	Name   string `json:"name"`
	Web    bool   `json:"web,omitempty"`    // through a web proxy or a tunnel: a browser gets there, a game may not
	Direct bool   `json:"direct,omitempty"` // its address is that of the server
	// Ports come from its SRV records.
	Ports []PortalPort `json:"ports,omitempty"`
}

type PortalPort struct {
	Service string `json:"service"` // _minecraft._tcp
	Port    uint16 `json:"port"`
}

// APIParams is a GET on /api/v1/extensions/ID/data/PATH. Cairn has already
// checked the caller's API token.
type APIParams struct {
	Path  string            `json:"path"`
	Query map[string]string `json:"query"`
}

// View is a page or a widget. The extension describes it, Cairn draws it:
// no HTML travels.
type View struct {
	Title  string  `json:"title,omitempty"`
	Blocks []Block `json:"blocks"`
}

// Block is one element, chosen by Type.
type Block struct {
	Type string `json:"type"`           // heading, text, notice, stats, table, list, links, form, section, tabs, chart, progress, job, code, transfer_request
	Text string `json:"text,omitempty"` // heading, text, notice, section, progress, code
	Tone string `json:"tone,omitempty"` // notice, stats, progress: ok, warn, error, info

	Stats   []Stat     `json:"stats,omitempty"`
	Columns []string   `json:"columns,omitempty"` // table
	Rows    [][]string `json:"rows,omitempty"`    // table
	Items   []string   `json:"items,omitempty"`   // list
	Links   []Link     `json:"links,omitempty"`   // links; tabs: Cairn marks the one that is open
	Form    *Form      `json:"form,omitempty"`    // form, on a page only; needs ui:form

	// Table: more of the same block. Cairn sorts, searches and cuts the rows
	// by itself: the extension always gives them all.
	Table *TableOptions `json:"table,omitempty"`

	Chart *Chart `json:"chart,omitempty"`
	Done  int    `json:"done,omitempty"`  // progress
	Total int    `json:"total,omitempty"` // progress
	Job   string `json:"job,omitempty"`   // job: the id of a long work of this extension, not in the customer portal

	// Title of a code, such as the name of the file. Its Text, 16 KiB at most,
	// is shown as it is, and one click selects it all. No secret in it.
	Title string `json:"title,omitempty"`

	// Service of a transfer_request, a PortalService.ID. Cairn puts there its
	// own form, where the owner says how to read the server they have
	// elsewhere, to be copied over this one. The extension never sees what they
	// write: Transfers says that a request came. On a page of the portal only,
	// once; needs portal:requests. Cairn leaves it out for who may not ask.
	Service string `json:"service,omitempty"`
}

// BlockTransferRequest is the type of that block.
const BlockTransferRequest = "transfer_request"

// TableOptions makes a table one can work with.
type TableOptions struct {
	Name     string `json:"name"` // unique on the page
	Sort     bool   `json:"sort,omitempty"`
	Search   bool   `json:"search,omitempty"`
	PageSize int    `json:"page_size,omitempty"` // 5 to 100: 2000 rows are accepted instead of 500
	// Tones shows a cell that holds exactly this text as a state, in the
	// color of the tone: {"suspended": "warn"}.
	Tones map[string]string `json:"tones,omitempty"`
	// Paths, one for each row, make its first cell a link, like in a Link;
	// "" for none.
	Paths []string `json:"paths,omitempty"`
}

// Chart kinds.
const (
	ChartBars  = "bars"
	ChartLines = "lines"
)

// Chart is drawn by Cairn, with its figures in a table below. At most four
// series and 120 labels.
type Chart struct {
	Kind   string        `json:"kind"`
	Title  string        `json:"title"`          // also read aloud
	Unit   string        `json:"unit,omitempty"` // after each figure
	Labels []string      `json:"labels"`         // along the bottom
	Series []ChartSeries `json:"series"`
}

// ChartSeries has one value for each label; nil where there is no measure.
type ChartSeries struct {
	Name   string     `json:"name"`
	Values []*float64 `json:"values"`
}

// Values fills a series when no measure is missing.
func Values(v ...float64) []*float64 {
	out := make([]*float64, len(v))
	for i := range v {
		out[i] = &v[i]
	}
	return out
}

// Form asks a person of the team for something. Cairn draws it, checks what
// is typed against its fields, then calls "form".
type Form struct {
	Name   string  `json:"name"` // unique on the page
	Button string  `json:"button"`
	Fields []Field `json:"fields"` // none: only a button
	// Confirm is a sentence the person must tick before sending, checked by
	// Cairn: "Yes, delete the 12 orders".
	Confirm string `json:"confirm,omitempty"`
	Danger  bool   `json:"danger,omitempty"` // the button warns
	// Right, one of the manifest: Cairn hides the form from who lacks it, and
	// refuses what they send.
	Right string `json:"right,omitempty"`
}

// Field types.
const (
	FieldText     = "text"
	FieldTextarea = "textarea"
	FieldNumber   = "number"
	FieldDate     = "date"     // 2006-01-02
	FieldCheckbox = "checkbox" // "true", or "" when not ticked
	FieldSelect   = "select"
	FieldHidden   = "hidden" // Value comes back as the page gives it, never as the browser does
)

// Field is one input. There is no type for a secret: those are settings.
type Field struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Help     string   `json:"help,omitempty"`
	Value    string   `json:"value,omitempty"` // at first
	Required bool     `json:"required,omitempty"`
	Options  []Option `json:"options,omitempty"` // select
}

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// FormParams is a form someone sent, from the page at Path with Query. Every
// field of the form is in Values, and nothing else.
type FormParams struct {
	Path   string            `json:"path"`
	Query  map[string]string `json:"query"`
	Lang   string            `json:"lang"`
	Form   string            `json:"form"`
	Values map[string]string `json:"values"`
	Rights []string          `json:"rights"` // as in PageParams
}

// FormResult says how it went. With Errors, by field name, the form is shown
// again as it was typed. Otherwise Message shows above the page at Path,
// written like in a Link, or above the same page when it is nil.
type FormResult struct {
	Message string            `json:"message,omitempty"`
	Tone    string            `json:"tone,omitempty"` // ok (default), warn, error
	Path    *string           `json:"path,omitempty"`
	Errors  map[string]string `json:"errors,omitempty"`
}

// Link leads to another page of the same extension. Path is relative, and
// may hold a query: "servers?node=1".
type Link struct {
	Label string `json:"label"`
	Path  string `json:"path"`

	// Portal, one of PortalPlaces, leads to a page of the customer portal
	// instead: only there, in "links", and without Path. Cairn hides the link
	// from who cannot open that page. Service, a PortalService.ID, is for
	// PlaceServices: the page of this one.
	Portal  string `json:"portal,omitempty"`
	Service string `json:"service,omitempty"`
}

// Pages of the customer portal a Link may lead to.
const (
	PlaceHome          = "home"
	PlaceServices      = "services"
	PlaceStatistics    = "statistics"
	PlaceBackups       = "backups"
	PlaceProtections   = "protections"
	PlaceIncidents     = "incidents"
	PlaceTickets       = "tickets"
	PlaceMembers       = "members"
	PlaceRequests      = "requests"
	PlaceHandovers     = "handovers"
	PlaceHistory       = "history"
	PlaceNotifications = "notifications"
	PlaceAccount       = "account"
)

var PortalPlaces = []string{PlaceHome, PlaceServices, PlaceStatistics, PlaceBackups, PlaceProtections, PlaceIncidents, PlaceTickets,
	PlaceMembers, PlaceRequests, PlaceHandovers, PlaceHistory, PlaceNotifications, PlaceAccount}

type Stat struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Tone  string `json:"tone,omitempty"`
}

// Kinds of objects inventory.list returns, with the permission of each.
const (
	KindServers   = "servers"   // inventory:infra
	KindNodes     = "nodes"     // inventory:infra
	KindBackups   = "backups"   // inventory:infra
	KindCustomers = "customers" // inventory:customers
	KindServices  = "services"  // inventory:customers
	KindDomains   = "domains"   // inventory:network
	KindTunnels   = "tunnels"   // inventory:network
)

type InventoryListParams struct {
	Kind   string `json:"kind"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"` // default and maximum 200
}

type InventoryListResult struct {
	CollectedAt time.Time       `json:"collected_at"`
	Total       int             `json:"total"`
	Items       json.RawMessage `json:"items"` // []Server, []Node...
}

// Collected is everything the extension reads in its system: what is missing
// has disappeared. Answer an error rather than a part. Servers and machines
// need inventory:provide, backups inventory:provide-backups, zones
// inventory:provide-domains, customers and services inventory:provide-billing.
type Collected struct {
	Servers []CollectedServer `json:"servers"`
	Nodes   []CollectedNode   `json:"nodes"`
	Backups []CollectedBackup `json:"backups,omitempty"`
	Zones   []CollectedZone   `json:"zones,omitempty"`
	// Customers and Services come from a billing system.
	Customers []CollectedCustomer `json:"customers,omitempty"`
	Services  []CollectedService  `json:"services,omitempty"`
	// BackupMaxAgeHours is how old the newest backup may be before Cairn
	// reports it; 48 when it is 0.
	BackupMaxAgeHours int `json:"backup_max_age_hours,omitempty"`
}

// ServerParams names a server by its CollectedServer.ID.
type ServerParams struct {
	Server string `json:"server"`
}

// BackupParams: Backup is a CollectedBackup.ID, Name is for MethodBackupMake.
type BackupParams struct {
	Server string `json:"server"`
	Backup string `json:"backup,omitempty"`
	Name   string `json:"name,omitempty"`
}

// ServerState is what the system says now, never a remembered answer: Cairn
// tells from it whether a restart happened.
type ServerState struct {
	Power         string `json:"power"`          // running, starting, stopping, offline
	UptimeSeconds int64  `json:"uptime_seconds"` // of the present process
	Suspended     bool   `json:"suspended,omitempty"`
	Busy          bool   `json:"busy,omitempty"` // being installed, moved or restored: Cairn does nothing on it
	// Backups are those that can be restored now, by CollectedBackup.ID.
	Backups     []string `json:"backups,omitempty"`
	BackupsLeft *int     `json:"backups_left,omitempty"` // how many more it accepts; no limit when absent

	// To copy files here, with servers:files.
	DiskUsed  int64 `json:"disk_used,omitempty"`  // bytes
	DiskTotal int64 `json:"disk_total,omitempty"` // no limit when absent
	MaxUpload int64 `json:"max_upload,omitempty"` // the biggest tar.gz it takes at once; Cairn chooses when absent
	Databases int   `json:"databases,omitempty"`  // that a copy of the files leaves behind
}

// StreamParams names a stream, and what it carries when it opens.
type StreamParams struct {
	Stream int64  `json:"stream"`
	Server string `json:"server,omitempty"`
	Backup string `json:"backup,omitempty"`
	Size   int64  `json:"size,omitempty"` // of the whole tar.gz sent
	Data   []byte `json:"data,omitempty"` // MaxPiece at most
}

type Piece struct {
	Data []byte `json:"data,omitempty"`
	End  bool   `json:"end,omitempty"` // nothing comes after
}

type MadeBackup struct {
	ID string `json:"id"`
}

// BackupLink is an address that downloads one backup, and nothing else, for
// at least five minutes. Its host is one the extension may reach itself.
type BackupLink struct {
	URL string `json:"url"`
}

type Usages struct {
	Usages []Usage `json:"usages"`
}

// Usage is what a server or a machine of Collect consumes. Leave out what the
// system does not say.
type Usage struct {
	ServerID    string    `json:"server_id,omitempty"` // or NodeID
	NodeID      string    `json:"node_id,omitempty"`
	At          time.Time `json:"at,omitzero"`            // now when absent
	CPU         *float64  `json:"cpu,omitempty"`          // share of what it may use, 0 to 1
	MemoryUsed  int64     `json:"memory_used,omitempty"`  // bytes
	MemoryTotal int64     `json:"memory_total,omitempty"` // 0: unknown
	DiskUsed    int64     `json:"disk_used,omitempty"`
	DiskTotal   int64     `json:"disk_total,omitempty"`
	// NetIn and NetOut count the bytes since it started.
	NetIn  *int64 `json:"net_in,omitempty"`
	NetOut *int64 `json:"net_out,omitempty"`
	// UptimeSeconds is how long ago it started, Off that it is off. Cairn
	// counts the stops with them. Leave both out when it is not known.
	UptimeSeconds int64 `json:"uptime_seconds,omitempty"`
	Off           bool  `json:"off,omitempty"`
}

// CollectedBackup says what it is a backup of with ServerID, Server or VMID,
// one at most. Without any, Cairn tries to recognise the name, as it does
// for a folder: vzdump-qemu-100-..., or SERVER_UUID/file.tar.gz.
type CollectedBackup struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Location  string    `json:"location,omitempty"`
	Size      int64     `json:"size,omitempty"` // bytes
	CreatedAt time.Time `json:"created_at"`
	Status    string    `json:"status"`             // ok, failed, running
	Verified  string    `json:"verified,omitempty"` // ok, failed
	Encrypted bool      `json:"encrypted,omitempty"`
	ServerID  string    `json:"server_id,omitempty"` // CollectedServer.ID
	Server    string    `json:"server,omitempty"`    // Server.Ref, of another system
	VMID      string    `json:"vmid,omitempty"`      // Proxmox number
}

// CollectedCustomer is a customer of a billing system.
type CollectedCustomer struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
}

// CollectedService is what a customer pays for.
type CollectedService struct {
	ID         string    `json:"id"`
	CustomerID string    `json:"customer_id"` // CollectedCustomer.ID
	Name       string    `json:"name"`
	Product    string    `json:"product,omitempty"`
	Status     string    `json:"status"` // active, suspended, expired, cancelled, pending
	DueDate    time.Time `json:"due_date,omitzero"`
	CreatedAt  time.Time `json:"created_at,omitzero"`
	// One of these two at most. ServerID is a CollectedServer.ID; Server is a
	// Server.Ref of another system, and needs inventory:link. Without them, an
	// administrator links the service by hand.
	ServerID string   `json:"server_id,omitempty"`
	Server   string   `json:"server,omitempty"`
	IPs      []string `json:"ips,omitempty"` // given to this service alone
}

// ServiceParams names a service by its CollectedService.ID.
type ServiceParams struct {
	Service string `json:"service"`
}

// ServiceState is what the billing system says now, never a remembered answer.
type ServiceState struct {
	Status string `json:"status"` // as CollectedService.Status
}

// InvoicesParams asks for one page of the invoices, always in the same order.
type InvoicesParams struct {
	Status string `json:"status"` // InvoicesPaid or InvoicesOpen
	Page   int    `json:"page"`   // 1 for the first
}

// What Cairn asks for: refunded invoices come with the paid ones.
const (
	InvoicesPaid = "paid"
	InvoicesOpen = "open"
)

type Invoices struct {
	Invoices []Invoice `json:"invoices"`
	More     bool      `json:"more,omitempty"` // another page follows
}

// Invoice of the billing system. A paid one is written once in the receipts
// book of Cairn, under its ID, and never changes there: keep the same IDs for
// ever, and leave drafts and cancelled invoices out.
type Invoice struct {
	ID         string `json:"id"`                  // may not end with -refund
	Reference  string `json:"reference,omitempty"` // the number the customer sees; ID when absent
	CustomerID string `json:"customer_id"`         // CollectedCustomer.ID
	Customer   string `json:"customer,omitempty"`  // name, when Collect no longer lists this customer
	// Services paid, by CollectedService.ID. They may be gone since.
	Services    []string  `json:"services,omitempty"`
	AmountCents int64     `json:"amount_cents"` // paid, or left to pay
	Currency    string    `json:"currency"`     // EUR, the only one Cairn counts in
	Status      string    `json:"status"`       // open, paid, refunded (in full)
	DueAt       time.Time `json:"due_at,omitzero"`
	PaidAt      time.Time `json:"paid_at,omitzero"`     // paid and refunded
	RefundedAt  time.Time `json:"refunded_at,omitzero"` // refunded
	Method      string    `json:"method,omitempty"`     // card, transfer...
}

// RecordParams changes where a record leads, and nothing else of it.
type RecordParams struct {
	Record string       `json:"record"` // CollectedRecord.ID
	Zone   string       `json:"zone"`
	Type   string       `json:"type"`
	Name   string       `json:"name"`
	From   RecordTarget `json:"from"` // what Cairn read just before
	To     RecordTarget `json:"to"`
}

type RecordTarget struct {
	Value string `json:"value"`
	Port  uint16 `json:"port,omitempty"` // SRV
}

// CollectedZone is a domain name with its records.
type CollectedZone struct {
	Name    string            `json:"name"`
	Records []CollectedRecord `json:"records"`
}

type CollectedRecord struct {
	ID    string `json:"id"`   // unique in the whole answer
	Type  string `json:"type"` // A, AAAA, CNAME, SRV: leave the others out
	Name  string `json:"name"` // in full: play.example.com
	Value string `json:"value"`
	Port  uint16 `json:"port,omitempty"` // SRV
}

// CollectedServer has the ID its system gives it, that never changes.
type CollectedServer struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	NodeID    string   `json:"node_id,omitempty"` // CollectedNode.ID
	Suspended bool     `json:"suspended,omitempty"`
	IPs       []string `json:"ips,omitempty"`
}

type CollectedNode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	FQDN        string `json:"fqdn,omitempty"`
	Status      string `json:"status,omitempty"` // online, offline
	Maintenance bool   `json:"maintenance,omitempty"`
}

type Server struct {
	Ref       string   `json:"ref"` // system:instance:id
	Name      string   `json:"name"`
	NodeID    string   `json:"node_id,omitempty"`
	Suspended bool     `json:"suspended"`
	IPs       []string `json:"ips,omitempty"`
	Endpoints []string `json:"endpoints,omitempty"` // address:port, the main one first
	// UUID is the long one of its panel, "" elsewhere: what runs on a machine,
	// such as its container, is named after it.
	UUID string `json:"uuid,omitempty"`
}

type Node struct {
	Ref         string `json:"ref"`
	Name        string `json:"name"`
	FQDN        string `json:"fqdn,omitempty"`
	Status      string `json:"status,omitempty"`
	Maintenance bool   `json:"maintenance,omitempty"`
}

type Backup struct {
	Ref       string    `json:"ref"`
	Target    string    `json:"target,omitempty"`
	Time      time.Time `json:"time"`
	Bytes     int64     `json:"bytes"`
	Failed    bool      `json:"failed,omitempty"`
	Name      string    `json:"name,omitempty"`
	Running   bool      `json:"running,omitempty"`
	Verified  string    `json:"verified,omitempty"`  // "ok", "failed", "" when nothing checks it
	Protected bool      `json:"protected,omitempty"` // its system refuses to delete it
}

type Customer struct {
	Ref   string `json:"ref"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

type Service struct {
	Ref           string    `json:"ref"`
	CustomerEmail string    `json:"customer_email"`
	Product       string    `json:"product"`
	Name          string    `json:"name"`
	Status        string    `json:"status"`
	DueDate       time.Time `json:"due_date,omitzero"`
	// Server is the Server.Ref it surely runs on, with inventory:infra too.
	Server string `json:"server,omitempty"`
}

type Domain struct {
	Ref    string `json:"ref"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Target string `json:"target"`
}

type Tunnel struct {
	Ref    string `json:"ref"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type Source struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Kind  string `json:"kind"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// KeptAt: the source is in error, and the lists hold what it said then.
	KeptAt *time.Time `json:"kept_at,omitempty"`
}

type Issue struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Target   string `json:"target,omitempty"`
}

type StorageParams struct {
	Key    string          `json:"key,omitempty"`
	Value  json.RawMessage `json:"value,omitempty"`  // set
	Prefix string          `json:"prefix,omitempty"` // list
}

type StorageValue struct {
	Value json.RawMessage `json:"value"`
}

type StorageKeys struct {
	Keys []string `json:"keys"`
}

type AlertParams struct {
	Title    string   `json:"title"`
	Lines    []string `json:"lines,omitempty"`
	Resolved bool     `json:"resolved,omitempty"`
}

type FetchParams struct {
	Method  string            `json:"method,omitempty"` // GET when empty
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

type FetchResult struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

// Actions an extension may propose.
const (
	ActionSuspend   = "service.suspend"
	ActionUnsuspend = "service.unsuspend"
	ActionRestart   = "server.restart"
	ActionBackup    = "server.backup" // a new one, kept by the panel of the server
	ActionJob       = "job.run"       // a job of the manifest of this extension
)

// ProposeParams asks for an action. A person decides, unless an
// administrator allowed this extension to do without for this action.
//
// From PortalForm, Target is PortalService.ID, and only ActionRestart,
// ActionBackup and ActionJob can be asked for.
type ProposeParams struct {
	Action string `json:"action"`
	Target string `json:"target"` // Service.Ref, Server.Ref or the name of the job
	Reason string `json:"reason"` // plain text shown to the person, 500 characters at most
	// Customer, from the program that runs all the time and with portal:form,
	// asks for one of them, as PortalForm would: Target is then
	// PortalService.ID. For what a customer planned and is due now.
	Customer string `json:"customer,omitempty"`
	// Keep, for ActionBackup: how many of the backups your extension had made
	// of this server for this customer may stay, the new one included, 100 at
	// most. The oldest are deleted for good, never one that is protected, made
	// by someone else, or the last good one. Only once an administrator allowed
	// it: Proposal.Keep says so.
	Keep int `json:"keep,omitempty"`
	// For ActionJob only, see JobStartParams. The person sees Args.
	Key  string          `json:"key,omitempty"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Proposal states: open, running, refused, done, failed, expired, and unknown:
// sent, but its result was not seen. A job is done once it is started.
type Proposal struct {
	ID        string    `json:"id"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	Reason    string    `json:"reason"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// Customer is who asked for it from their page, if anyone.
	Customer  string     `json:"customer,omitempty"`
	DecidedAt *time.Time `json:"decided_at,omitempty"`
	// Of ActionBackup. Once done, Backup is what its panel calls the new one:
	// the end of its Backup.Ref, at the next inventory. When it was not made,
	// Problem is one of those below, or empty when there is no simple reason.
	Backup  string `json:"backup,omitempty"`
	Problem string `json:"problem,omitempty"`
	// Keep is the one asked for, 0 when nothing will be deleted.
	Keep int `json:"keep,omitempty"`
}

// Why a backup was not made. Nothing was done.
const (
	ProblemFull        = "full"        // the server has all those its panel allows
	ProblemBusy        = "busy"        // suspended, something else works on it, or its panel wants a pause: try later
	ProblemUnsupported = "unsupported" // Cairn has no way to back it up
)

type Proposals struct {
	Proposals []Proposal `json:"proposals"` // newest first, 100 at most
}
