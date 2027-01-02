// Package core holds the shared data model, the merge of partial inventories
// and the service <-> server linking rules.
package core

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"time"
)

// Kind is the family of an external system.
type Kind string

const (
	KindBilling    Kind = "billing"
	KindPanel      Kind = "panel"
	KindHypervisor Kind = "hypervisor"
	KindNetwork    Kind = "network"
	KindBackup     Kind = "backup"
	KindLogs       Kind = "logs"    // searched on demand: it adds nothing to the inventory
	KindMetrics    Kind = "metrics" // measures of machines: the same
)

// SystemExtension is the system of what an extension brings; the instance is
// its id.
const SystemExtension = "extension"

// SystemPufferPanel: Cairn restarts its servers, and nothing else.
const SystemPufferPanel = "pufferpanel"

// ExtensionBackups ends the instance of the backups an extension brings.
const ExtensionBackups = "/backups"

// ExtensionBilling ends the instance of the customers and services an
// extension brings.
const ExtensionBilling = "/billing"

// SourceRef identifies an object in the system that owns it.
// Cairn never invents identifiers: ID is always the native one.
type SourceRef struct {
	System   string `json:"system"`   // "pterodactyl", "pelican", "clientxcms", ...
	Instance string `json:"instance"` // instance name from the configuration
	ID       string `json:"id"`       // native identifier
}

func (r SourceRef) String() string { return r.System + ":" + r.Instance + ":" + r.ID }

type Customer struct {
	Ref   SourceRef `json:"ref"`
	Email string    `json:"email"`
	Name  string    `json:"name"`
}

type ServiceStatus string

const (
	StatusActive    ServiceStatus = "active"
	StatusSuspended ServiceStatus = "suspended"
	StatusExpired   ServiceStatus = "expired"
	StatusCancelled ServiceStatus = "cancelled"
	StatusPending   ServiceStatus = "pending"
)

// Service is a billing-side subscription.
type Service struct {
	Ref           SourceRef     `json:"ref"`
	CustomerEmail string        `json:"customer_email"`
	CustomerID    string        `json:"customer_id,omitempty"` // native id of its customer, in the same system
	Product       string        `json:"product"`
	Name          string        `json:"name"`
	Status        ServiceStatus `json:"status"`
	DueDate       time.Time     `json:"due_date"`
	CreatedAt     time.Time     `json:"created_at,omitzero"`   // zero: the source does not say
	PanelType     string        `json:"panel_type,omitempty"`  // e.g. "pterodactyl"
	ServerHint    string        `json:"server_hint,omitempty"` // native panel server id, if known
	IPs           []netip.Addr  `json:"ips,omitempty"`
	// ServerRef is the server an extension gives to a service it brings.
	ServerRef string `json:"server_ref,omitempty"`

	// Typed in the console only (see manual.go).
	CustomerRef string `json:"customer_ref,omitempty"`
	HostRef     string `json:"host_ref,omitempty"` // the server or the machine it runs on
	Note        string `json:"note,omitempty"`
}

// Server is a panel or hypervisor workload.
type Server struct {
	Ref          SourceRef    `json:"ref"`
	Name         string       `json:"name"`
	ExternalID   string       `json:"external_id,omitempty"`
	UUID         string       `json:"uuid,omitempty"` // panel servers: long uuid (Wings backup paths)
	OwnerEmail   string       `json:"owner_email,omitempty"`
	NodeID       string       `json:"node_id,omitempty"`
	Suspended    bool         `json:"suspended"`
	Installation string       `json:"installation,omitempty"` // installing or install_failed when reported by a panel
	IPs          []netip.Addr `json:"ips,omitempty"`
	// Endpoints are the allocations with their port, public alias included.
	Endpoints []netip.AddrPort `json:"endpoints,omitempty"`
	// Does is what the extension that brought this server was allowed to do on
	// it. Empty for the others: ask Can.
	Does []string `json:"does,omitempty"`
	// Size is what its panel gives it; nil: its system does not say, or the
	// inventory is older than this field.
	Size *Size `json:"size,omitempty"`
	// Own: a person said that nobody pays for this server, and why.
	Own *OwnUse `json:"own,omitempty"`
}

// What a server that is not sold is for.
const (
	UseInternal = "internal" // of the team
	UseTest     = "test"     // a copy to try things on
)

// OwnUse is typed in the console.
type OwnUse struct {
	Use   string    `json:"use"`
	From  string    `json:"from,omitempty"` // reference of the server it is a copy of
	Until time.Time `json:"until,omitzero"` // last day; zero: no end
	Note  string    `json:"note,omitempty"`
}

// Over tells whether its last day has passed.
func (o OwnUse) Over(now time.Time) bool {
	return !o.Until.IsZero() && !now.Before(o.Until.AddDate(0, 0, 1))
}

// Size is the limits of a server. 0 of memory or disk: no limit.
type Size struct {
	Memory int64 `json:"memory_mib"`
	Disk   int64 `json:"disk_mib"`
	Ports  int   `json:"ports,omitempty"` // it holds; 0: unknown
}

// What Cairn may do on a server.
const (
	DoesRestart = "restart"
	DoesBackups = "backups"
	DoesLocks   = "locks" // protects a backup from deletion
	DoesMove    = "move"  // copies, clones and exports its files
)

// Can is false when an extension brought the server without a way to do this,
// or when its panel has none.
// The other systems say it when they are asked.
func (s Server) Can(what string) bool {
	switch s.Ref.System {
	case SystemExtension:
		return slices.Contains(s.Does, what)
	case SystemPufferPanel:
		return what == DoesRestart
	}
	return true
}

type Node struct {
	Ref              SourceRef `json:"ref"`
	Name             string    `json:"name"`
	FQDN             string    `json:"fqdn"`
	Status           string    `json:"status,omitempty"` // hypervisor nodes: online, offline
	AllocationsTotal int       `json:"allocations_total"`
	AllocationsUsed  int       `json:"allocations_used"`
	// Maintenance: the panel does not place new servers on this node.
	Maintenance bool       `json:"maintenance,omitempty"`
	TLSPort     int        `json:"tls_port,omitempty"`  // panel nodes: where Wings answers in HTTPS
	Resources   *Resources `json:"resources,omitempty"` // panel nodes; nil: unknown
	Machine     *Machine   `json:"machine,omitempty"`   // typed in the console
	Hardware    *Hardware  `json:"hardware,omitempty"`  // hypervisor nodes; nil: not read
}

// Hardware is what a machine is made of, as its system tells it.
type Hardware struct {
	CPU     string `json:"cpu,omitempty"` // model
	Sockets int    `json:"sockets,omitempty"`
	Threads int    `json:"threads,omitempty"`
	Memory  int64  `json:"memory_bytes,omitempty"`
	System  string `json:"system,omitempty"` // e.g. "Proxmox VE 8.2.2"
	Kernel  string `json:"kernel,omitempty"`
	// DisksRead: Disks is what the system sees, even when empty.
	DisksRead bool   `json:"disks_read"`
	Disks     []Disk `json:"disks,omitempty"`
}

// Health of a disk, as the disk itself says (SMART).
const (
	DiskOK      = "ok"
	DiskFailing = "failing"
)

type Disk struct {
	Path   string `json:"path"` // e.g. /dev/sda
	Model  string `json:"model,omitempty"`
	Serial string `json:"serial,omitempty"`
	Type   string `json:"type,omitempty"` // hdd, ssd, nvme, usb
	Size   int64  `json:"size,omitempty"`
	Health string `json:"health,omitempty"` // "": the disk does not say
	// Worn is how much of its life an SSD has used, in percent.
	Worn *int `json:"worn_pct,omitempty"`
}

// WornOut tells an SSD to be replaced soon.
func (d Disk) WornOut() bool { return d.Worn != nil && *d.Worn >= 90 }

// Resources is what a panel node offers and what its servers were promised
// (their limits, not their real usage), in MiB.
type Resources struct {
	MemoryTotal int64 `json:"memory_total_mib"` // the machine
	MemoryLimit int64 `json:"memory_limit_mib"` // with the allowed over-allocation
	MemorySold  int64 `json:"memory_sold_mib"`
	DiskTotal   int64 `json:"disk_total_mib"`
	DiskLimit   int64 `json:"disk_limit_mib"`
	DiskSold    int64 `json:"disk_sold_mib"`
	// Unlimited counts the servers without a memory or disk limit: they are
	// worth 0 in the sums above but can fill the node.
	Unlimited int `json:"unlimited_servers"`
}

// IPRecord comes from DNS. Who has an address: AddressBook.
type IPRecord struct {
	Ref      SourceRef  `json:"ref"`
	Addr     netip.Addr `json:"addr"`
	Assigned bool       `json:"assigned"`
	Label    string     `json:"label,omitempty"` // DNS name
	Zone     string     `json:"zone,omitempty"`
	Proxied  bool       `json:"proxied,omitempty"`
}

// DNSRecord is a record that names another host (CNAME) or a host and a
// port (SRV). A and AAAA records are IPRecords.
type DNSRecord struct {
	Ref     SourceRef `json:"ref"`
	Type    string    `json:"type"` // CNAME, SRV
	Name    string    `json:"name"`
	Target  string    `json:"target"`
	Port    uint16    `json:"port,omitempty"` // SRV
	Zone    string    `json:"zone,omitempty"`
	Proxied bool      `json:"proxied,omitempty"`
}

// VM is a hypervisor workload (Proxmox VM or container). It is kept apart
// from panel servers: a VM is often infrastructure (a Wings node), not a
// customer service, so it must not be reported as an orphan server.
type VM struct {
	Ref      SourceRef `json:"ref"`
	Name     string    `json:"name"`
	Kind     string    `json:"kind"` // "qemu" or "lxc"
	NodeName string    `json:"node"`
	Status   string    `json:"status"` // running, stopped, paused...
	Template bool      `json:"template,omitempty"`
	// Restart: the key Cairn holds may restart it.
	Restart bool `json:"restart,omitempty"`
}

type Zone struct {
	Ref    SourceRef `json:"ref"`
	Name   string    `json:"name"`
	Status string    `json:"status"`
}

type Tunnel struct {
	Ref    SourceRef `json:"ref"`
	Name   string    `json:"name"`
	Status string    `json:"status"` // healthy, degraded, down, inactive
	// Local: the routes live in a file next to cloudflared, Cloudflare does
	// not know them.
	Local bool `json:"local,omitempty"`
	// RoutesRead: Routes is what Cloudflare holds, even when empty.
	RoutesRead bool          `json:"routes_read,omitempty"`
	Routes     []TunnelRoute `json:"routes,omitempty"`
}

// TunnelRoute sends a public hostname to an address behind the tunnel.
type TunnelRoute struct {
	Hostname string `json:"hostname"`
	Path     string `json:"path,omitempty"`
	Service  string `json:"service"` // e.g. http://10.0.0.5:8080
}

// Link methods, from most to least trusted.
const (
	LinkMapping    = "mapping"
	LinkExternalID = "external_id"
	LinkServerHint = "server_hint"
	LinkExtension  = "extension" // given by an extension allowed to
	LinkProbable   = "email+name"
)

type Link struct {
	Service SourceRef `json:"service"`
	Server  SourceRef `json:"server"`
	Method  string    `json:"method"`
}

// Safe reports whether the link may be used for an action.
func (l Link) Safe() bool { return l.Method != LinkProbable }

type CollectError struct {
	Source string `json:"source"`
	Err    string `json:"error"`
}

// Partial is what one collector knows. It is merged into an Inventory.
type Partial struct {
	Customers []Customer
	Services  []Service
	Servers   []Server
	Nodes     []Node
	IPs       []IPRecord
	Records   []DNSRecord
	Zones     []Zone
	Tunnels   []Tunnel
	VMs       []VM
	Backups   []Backup
	// UnreadBackups: what has backups the source would not list.
	UnreadBackups []BackupHint
	Tickets       int // open tickets; their content is never collected
	// Warnings: what the source refused without making the rest useless.
	Warnings []string
}

type Inventory struct {
	CollectedAt time.Time    `json:"collected_at"`
	Sources     []SourceInfo `json:"sources"`
	Customers   []Customer   `json:"customers"`
	Services    []Service    `json:"services"`
	Servers     []Server     `json:"servers"`
	Nodes       []Node       `json:"nodes"`
	IPs         []IPRecord   `json:"ips"`
	Records     []DNSRecord  `json:"records,omitempty"`
	Zones       []Zone       `json:"zones"`
	Tunnels     []Tunnel     `json:"tunnels"`
	VMs         []VM         `json:"vms"`
	Backups     []Backup     `json:"backups"`
	// See Partial.UnreadBackups.
	UnreadBackups []BackupHint `json:"unread_backups,omitempty"`
	Links         []Link       `json:"links"`
	// VMLinks are the services that are a whole VM (see LinkVMs).
	VMLinks []Link `json:"vm_links,omitempty"`
	// Typed in the console (see addresses.go).
	Ranges   []IPRange       `json:"ranges,omitempty"`
	Reserved []IPReservation `json:"reserved,omitempty"`
	Errors   []CollectError  `json:"errors"`
	Warnings []CollectError  `json:"warnings,omitempty"`
	// Kept is what the sources in error said before. See Known.
	Kept  *Kept      `json:"kept,omitempty"`
	known *Inventory // by WithManual
}

type SourceInfo struct {
	Name   string `json:"name"`
	System string `json:"system"`
	Kind   Kind   `json:"kind"`
	OK     bool   `json:"ok"`
	// Unreachable: the source did not answer, or answered with a server
	// error. False when it answered but refused (token, rights).
	Unreachable bool `json:"unreachable,omitempty"`
	// MaxAge is the expected backup interval of a backup source (0: default).
	MaxAge  time.Duration `json:"max_age,omitempty"`
	Tickets int           `json:"tickets,omitempty"` // open tickets of a support source
	// KeptAt is when a source in error last answered, if Kept has its word.
	KeptAt time.Time `json:"kept_at,omitzero"`
}

// Collector reads a system. It must never write to it.
type Collector interface {
	Name() string
	System() string
	Kind() Kind
	Collect(ctx context.Context) (*Partial, error)
}

// PowerState is what the panel says of a server's process, now.
type PowerState struct {
	State  string        `json:"state"` // offline, starting, running, stopping
	Uptime time.Duration `json:"uptime"`
	// NoUptime: the panel never says since when. Its Restart then answers
	// without an error only once the server has stopped and started again.
	NoUptime bool `json:"no_uptime,omitempty"`
}

// ErrNoPower: the source has no key that may start or stop servers.
var ErrNoPower = errors.New("no key to restart servers on this source")

// Restarter is implemented by the panels that can restart a server. Both
// methods take the server as the panel gave it (its UUID is needed).
type Restarter interface {
	PowerState(ctx context.Context, srv Server) (PowerState, error)
	Restart(ctx context.Context, srv Server) error
}

// PowerChecker says whether the key given to restart servers works, without
// touching any server. ErrPowerKey: it is not an administrator's.
type PowerChecker interface {
	CheckPower(ctx context.Context) error
}

// ErrPowerKey: the key works, but only for the servers of its owner.
var ErrPowerKey = errors.New("the client key does not belong to an administrator")

// Suspender is implemented only by adapters that support actions.
type Suspender interface {
	Suspend(ctx context.Context, id string) error
	Unsuspend(ctx context.Context, id string) error
}

// ServiceReader re-reads one billing service (used to verify an action).
type ServiceReader interface {
	Service(ctx context.Context, id string) (Service, error)
}

// ServerReader re-reads one panel server (used to verify an action).
type ServerReader interface {
	Server(ctx context.Context, id string) (Server, error)
}
