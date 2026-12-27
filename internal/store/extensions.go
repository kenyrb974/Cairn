package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Extension is what the administrators decided about an installed
// extension. `cairn web` brings the running programs in line with it.
type Extension struct {
	ID       string             `json:"id" bson:"_id"`
	Packages []ExtensionPackage `json:"packages" bson:"packages"` // installed versions, newest last
	Version  string             `json:"version" bson:"version"`   // the one to run
	Enabled  bool               `json:"enabled" bson:"enabled"`

	// Granted are the approved permissions; the extension gets those its
	// manifest asks for and nothing else.
	Granted   []string  `json:"granted" bson:"granted"`
	GrantedBy string    `json:"granted_by,omitempty" bson:"granted_by,omitempty"`
	GrantedAt time.Time `json:"granted_at,omitzero" bson:"granted_at,omitempty"`

	// Previous is the version to go back to, with its permissions.
	Previous        string   `json:"previous,omitempty" bson:"previous,omitempty"`
	PreviousGranted []string `json:"previous_granted,omitempty" bson:"previous_granted,omitempty"`
	// Trial: Version was just updated and has not proved it works. If it
	// fails, Cairn goes back to Previous by itself.
	Trial bool `json:"trial,omitempty" bson:"trial,omitempty"`
	// Pending is an installed update that asks for more permissions: it
	// waits for an approval while Version keeps running.
	Pending string `json:"pending,omitempty" bson:"pending,omitempty"`
	// Channel is which published versions are offered as updates: "" for
	// the stable ones, beta or dev.
	Channel string `json:"channel,omitempty" bson:"channel,omitempty"`

	// RestoreData: before the next start, put back the data saved when
	// Version was replaced.
	RestoreData bool `json:"restore_data,omitempty" bson:"restore_data,omitempty"`

	// RevokedAt: its access was withdrawn. It cannot start until an
	// administrator enables it again.
	RevokedAt *time.Time `json:"revoked_at,omitempty" bson:"revoked_at,omitempty"`
	Restarts  int64      `json:"restarts" bson:"restarts"` // bumped to ask for a restart

	// Config holds the settings; those of type secret are sealed.
	Config map[string]string `json:"-" bson:"config,omitempty"`

	// Hooks holds, by name, the SHA-256 of the secret of each address where
	// other programs send messages.
	Hooks map[string]string `json:"-" bson:"hooks,omitempty"`

	// Rights holds, by name, the roles that have a right the extension
	// declares. Administrators always have it.
	Rights map[string][]string `json:"rights,omitempty" bson:"rights,omitempty"`

	// Auto lists the actions it may have done without a person, at most
	// AutoPerHour in an hour. The others, and those above, wait for one.
	Auto        []string `json:"auto,omitempty" bson:"auto,omitempty"`
	AutoPerHour int      `json:"auto_per_hour,omitempty" bson:"auto_per_hour,omitempty"`
	// Networks are the private ranges whose addresses it may show to the
	// customer of a server.
	Networks []string `json:"networks,omitempty" bson:"networks,omitempty"`

	Rev int64 `json:"rev" bson:"rev"` // grows at each save, see SaveExtension
}

// ExtensionPackage is one installed version.
type ExtensionPackage struct {
	Version       string    `json:"version" bson:"version"`
	ArchiveSHA256 string    `json:"archive_sha256" bson:"archive_sha256"`
	TreeSHA256    string    `json:"tree_sha256" bson:"tree_sha256"`                 // checked before each start
	SignedBy      string    `json:"signed_by,omitempty" bson:"signed_by,omitempty"` // Ed25519 public key
	Source        string    `json:"source" bson:"source"`
	InstalledAt   time.Time `json:"installed_at" bson:"installed_at"`
	InstalledBy   string    `json:"installed_by" bson:"installed_by"`
	Manifest      string    `json:"-" bson:"manifest"` // JSON, as shipped
}

// ExtensionStatus is what `cairn web` last saw of an extension.
type ExtensionStatus struct {
	ID          string    `json:"id" bson:"_id"`
	State       string    `json:"state" bson:"state"`
	Version     string    `json:"version" bson:"version"`
	Detail      string    `json:"detail,omitempty" bson:"detail,omitempty"`
	Since       time.Time `json:"since" bson:"since"`
	SeenAt      time.Time `json:"seen_at" bson:"seen_at"`
	Confinement string    `json:"confinement,omitempty" bson:"confinement,omitempty"`
	MemoryBytes int64     `json:"memory_bytes" bson:"memory_bytes"`
	CPUPercent  float64   `json:"cpu_percent" bson:"cpu_percent"`
	Failures    int       `json:"failures" bson:"failures"` // recent ones
	// TaskRuns is when each scheduled task last started.
	TaskRuns map[string]time.Time `json:"-" bson:"task_runs,omitempty"`
}

// ExtensionObjects is the last answer of an extension that brings servers
// and machines, already checked.
type ExtensionObjects struct {
	ID      string    `bson:"_id"`
	At      time.Time `bson:"at"`
	Objects string    `bson:"objects"` // JSON of protocol.Collected
}

// ErrConflict: someone else changed the record since it was read.
var ErrConflict = errors.New("changed by someone else meanwhile: try again")

// ErrQuota: the extension's storage is full.
var ErrQuota = errors.New("storage quota reached")

// ExtensionStore keeps the extensions and their isolated data. Every data
// call names the extension: one never reads another's.
type ExtensionStore interface {
	ProposalStore
	EventStore
	Extensions(ctx context.Context) ([]Extension, error)                                    // by ID
	ExtensionByID(ctx context.Context, id string) (Extension, error)                        // ErrNotFound
	SaveExtension(ctx context.Context, e Extension) (Extension, error)                      // creates when Rev is 0; ErrConflict
	DeleteExtension(ctx context.Context, id string) error                                   // with its status and data
	ExtensionStatuses(ctx context.Context) (map[string]ExtensionStatus, error)              // by ID
	SetExtensionStatus(ctx context.Context, s ExtensionStatus) error                        //
	ExtensionData(ctx context.Context, id, key string) (json.RawMessage, error)             // ErrNotFound
	SetExtensionData(ctx context.Context, id, key string, v json.RawMessage, max int) error // ErrQuota when the total passes max bytes
	DeleteExtensionData(ctx context.Context, id, key string) error                          // no error when absent
	ExtensionObjects(ctx context.Context, id string) (ExtensionObjects, error)              // ErrNotFound
	SetExtensionObjects(ctx context.Context, o ExtensionObjects) error
	// InventoryTime is LatestInventory's date, without reading it. ErrNotFound
	InventoryTime(ctx context.Context) (time.Time, error)
	ExtensionKeys(ctx context.Context, id, prefix string, limit int) ([]string, error) // sorted
}
